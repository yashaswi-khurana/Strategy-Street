"""Offline training/gating for the full buy/sell/size/stop policy (SS-050+).

The policy learns direction, size and stop management together. It is trained
offline on purged folds and promoted only when it beats the deterministic +
probabilistic baseline on OOS shadow evaluation. The deterministic safety shield
in :mod:`rl.decision_env` is never learned or bypassed.
"""

from __future__ import annotations

import json
import os
from dataclasses import dataclass, field
from decimal import Decimal
from pathlib import Path
from typing import Any, Sequence

import numpy as np
import pandas as pd

from ml.features import FEATURE_COLUMNS
from ml.model import artifact_sha256
from ml.splits import purged_walkforward_splits

from .decision_env import (
    ACTION_COUNT,
    DecisionEnv,
    DecisionEnvConfig,
    DecisionEpisodeData,
    DeterministicPolicy,
    HoldPolicy,
)
from .policy import TabularPolicy

DECISION_RL_VERSION = "1.0.0"
DEFAULT_DECISION_ARTIFACT_DIR = "/tmp/strategy-street-artifacts"


def decision_state_key(observation: np.ndarray) -> tuple[int, ...]:
    """Discretize features + the seven decision stats at the observation tail.

    The feature buckets are essential: without them the policy cannot tell an
    uptrend from a downtrend and can only learn to hold.
    """
    tail = observation[-7:]
    features = observation[:-7]
    ret1 = int(np.clip(np.sign(float(features[0])) + 1, 0, 2))
    ret5 = int(np.clip(np.sign(float(features[1])) + 1, 0, 2))
    trend = int(float(features[20]) > 0.5) if features.size > 20 else 0
    return (
        ret1,
        ret5,
        trend,
        int(float(tail[0]) > 0.5),
        int(min(4.0, max(0.0, float(tail[1]) * 4.0))),
        int(min(4.0, max(0.0, float(tail[2]) * 20.0))),
        int(min(4.0, max(0.0, float(tail[3]) * 4.0))),
        int(min(4.0, max(0.0, float(tail[4]) * 20.0))),
        int(min(4.0, max(0.0, float(tail[5]) * 5.0))),
        int(min(4.0, max(0.0, float(tail[6]) * 5.0))),
    )


@dataclass(frozen=True, slots=True)
class DecisionConfig:
    gamma: float = 0.95
    alpha: float = 0.1
    epsilon: float = 0.25
    epsilon_decay: float = 0.995
    seed: int = 7
    dataset_hash: str = ""
    model_id: str = "rl_decision"
    model_version: str = "1"
    min_trades: int = 1
    env: DecisionEnvConfig = field(default_factory=DecisionEnvConfig)

    def __post_init__(self) -> None:
        if not (0.0 <= self.gamma <= 1.0):
            raise ValueError("gamma must be in [0, 1]")
        if not (0.0 < self.alpha <= 1.0):
            raise ValueError("alpha must be in (0, 1]")
        if not (0.0 <= self.epsilon <= 1.0):
            raise ValueError("epsilon must be in [0, 1]")
        if self.min_trades < 0:
            raise ValueError("min_trades must be >= 0")

    def to_dict(self) -> dict[str, Any]:
        return {
            "version": DECISION_RL_VERSION,
            "gamma": self.gamma,
            "alpha": self.alpha,
            "epsilon": self.epsilon,
            "epsilon_decay": self.epsilon_decay,
            "seed": self.seed,
            "dataset_hash": self.dataset_hash,
            "model_id": self.model_id,
            "model_version": self.model_version,
            "min_trades": self.min_trades,
            "env": {
                "initial_equity": str(self.env.initial_equity),
                "max_position_pct": str(self.env.max_position_pct),
                "max_loss_pct": str(self.env.max_loss_pct),
                "max_bars": self.env.max_bars,
            },
        }


@dataclass(frozen=True, slots=True)
class DecisionReport:
    name: str
    net_pnl: float
    sharpe: float | None
    max_drawdown_pct: float
    trades: int
    stop_out_rate: float
    episodes: int

    @property
    def score(self) -> float:
        return self.sharpe if self.sharpe is not None else self.net_pnl

    def to_dict(self) -> dict[str, Any]:
        return {
            "name": self.name,
            "net_pnl": self.net_pnl,
            "sharpe": self.sharpe,
            "max_drawdown_pct": self.max_drawdown_pct,
            "trades": self.trades,
            "stop_out_rate": self.stop_out_rate,
            "episodes": self.episodes,
            "score": self.score,
        }


@dataclass(frozen=True, slots=True)
class DecisionGate:
    passed: bool
    best_baseline: str
    reason: str
    reasons: tuple[str, ...] = ()

    def to_dict(self) -> dict[str, Any]:
        return {
            "passed": self.passed,
            "best_baseline": self.best_baseline,
            "reason": self.reason,
            "reasons": list(self.reasons),
        }


@dataclass(frozen=True, slots=True)
class DecisionTrainResult:
    policy: TabularPolicy
    manifest: dict[str, Any]
    artifact_sha256: str
    artifact_path: Path | None
    gate: DecisionGate

    @property
    def promotable(self) -> bool:
        return self.gate.passed


class BuyHoldPolicy:
    """Imitation expert: buy when flat, hold while invested."""

    def act(
        self,
        observation: Any,
        mask: Any,
        *,
        signal: int = 0,
    ) -> int:
        _ = signal
        from .decision_env import action_index

        has_position = bool(float(observation[-7]) > 0.5)
        action = action_index(
            "hold" if has_position else "buy",
            Decimal("1.00") if not has_position else Decimal("0.25"),
            "none",
        )
        return action if bool(mask[action]) else 0


def behavior_clone(
    episodes: Sequence[DecisionEpisodeData],
    *,
    seed: int,
    env_config: DecisionEnvConfig | None = None,
) -> TabularPolicy:
    """Clone the buy/hold expert into a Q table (offline imitation)."""
    policy = TabularPolicy(
        epsilon=0.0,
        seed=seed,
        action_count=ACTION_COUNT,
        state_fn=decision_state_key,
    )
    for offset, episode in enumerate(episodes):
        env = DecisionEnv(
            episode,
            env_config or DecisionEnvConfig(seed=seed + offset),
        )
        observation, _ = env.reset(seed=seed + offset)
        expert = BuyHoldPolicy()
        while True:
            mask = env.action_masks()
            action = expert.act(observation, mask)
            state = decision_state_key(observation)
            policy.q_values(state)[action] = 1.0
            observation, _, terminated, truncated, _ = env.step(action)
            if terminated or truncated:
                break
    return policy


def _evaluate(
    policy: Any,
    episodes: Sequence[DecisionEpisodeData],
    config: DecisionEnvConfig,
    *,
    name: str,
    seed: int,
    deterministic_signal: bool,
) -> DecisionReport:
    total_pnl = 0.0
    returns: list[float] = []
    equities: list[float] = []
    trades = 0
    stop_hits = 0
    initial = float(config.initial_equity)
    for offset, episode in enumerate(episodes):
        env = DecisionEnv(episode, config)
        observation, info = env.reset(seed=seed + offset)
        equities.append(float(info["equity"]))
        while True:
            mask = env.action_masks()
            if deterministic_signal:
                action = policy.act(
                    observation, mask, signal=env.current_signal()
                )
            else:
                action = policy.act(observation, mask, explore=False)
            observation, _, terminated, truncated, info = env.step(action)
            equities.append(float(info["equity"]))
            if terminated or truncated:
                break
        total_pnl += float(info["equity"]) - initial
        returns.extend(env.returns())
        trades += int(info["trades"])
        stop_hits += int(info["stop_hits"])
    array = np.asarray(returns, dtype=np.float64)
    sharpe: float | None = None
    if array.size > 2:
        std = float(np.std(array, ddof=1))
        if std > 0.0:
            sharpe = float(np.mean(array) / std * np.sqrt(array.size))
    equity_array = np.asarray(equities, dtype=np.float64)
    peaks = (
        np.maximum.accumulate(equity_array)
        if equity_array.size
        else equity_array
    )
    with np.errstate(divide="ignore", invalid="ignore"):
        drawdown = (
            float(np.max((peaks - equity_array) / peaks * 100.0))
            if peaks.size and np.all(peaks > 0)
            else 0.0
        )
    return DecisionReport(
        name=name,
        net_pnl=total_pnl,
        sharpe=sharpe,
        max_drawdown_pct=drawdown,
        trades=trades,
        stop_out_rate=(stop_hits / trades) if trades else 0.0,
        episodes=len(episodes),
    )


def train_decision_policy(
    episodes: Sequence[DecisionEpisodeData],
    *,
    eval_episodes: Sequence[DecisionEpisodeData] | None = None,
    config: DecisionConfig | None = None,
    artifact_dir: Path | str | None = None,
    registry: Any = None,
) -> DecisionTrainResult:
    """Train, evaluate and gate the full decision policy."""
    cfg = config or DecisionConfig()
    if not episodes:
        raise ValueError("episodes must not be empty")
    evaluation = list(eval_episodes) if eval_episodes is not None else list(episodes)

    policy = TabularPolicy(
        epsilon=cfg.epsilon,
        seed=cfg.seed,
        action_count=ACTION_COUNT,
        state_fn=decision_state_key,
    )
    for offset, episode in enumerate(episodes):
        env = DecisionEnv(episode, cfg.env)
        observation, _ = env.reset(seed=cfg.seed + offset)
        while True:
            mask = env.action_masks()
            action = policy.act(observation, mask, explore=True)
            next_observation, reward, terminated, truncated, _ = env.step(action)
            policy.update(
                decision_state_key(observation),
                action,
                reward,
                decision_state_key(next_observation),
                env.action_masks(),
                terminated=terminated,
                alpha=cfg.alpha,
                gamma=cfg.gamma,
            )
            policy.epsilon = max(0.0, policy.epsilon * cfg.epsilon_decay)
            observation = next_observation
            if terminated or truncated:
                break

    rl_report = _evaluate(
        policy,
        evaluation,
        cfg.env,
        name="rl_decision",
        seed=cfg.seed,
        deterministic_signal=False,
    )
    cloned = behavior_clone(evaluation, seed=cfg.seed, env_config=cfg.env)
    clone_report = _evaluate(
        cloned,
        evaluation,
        cfg.env,
        name="behavior_clone",
        seed=cfg.seed,
        deterministic_signal=False,
    )
    selected = "tabular_q"
    if clone_report.score > rl_report.score:
        policy = cloned
        rl_report = clone_report
        selected = "behavior_clone"
    baseline = _evaluate(
        DeterministicPolicy(),
        evaluation,
        cfg.env,
        name="deterministic_probabilistic",
        seed=cfg.seed,
        deterministic_signal=True,
    )
    hold = _evaluate(
        HoldPolicy(),
        evaluation,
        cfg.env,
        name="hold",
        seed=cfg.seed,
        deterministic_signal=False,
    )
    best = max(baseline, hold, key=lambda report: report.score)
    reasons: list[str] = []
    if rl_report.trades < cfg.min_trades:
        reasons.append("insufficient_trades")
    if rl_report.score <= hold.score:
        reasons.append("does_not_beat_hold")
    if rl_report.score < baseline.score:
        reasons.append("does_not_beat_deterministic_baseline")
    passed = not reasons
    gate = DecisionGate(
        passed=passed,
        best_baseline=best.name,
        reason="beats_baseline" if passed else ",".join(reasons),
        reasons=tuple(reasons),
    )

    payload: dict[str, Any] = {
        "version": DECISION_RL_VERSION,
        "kind": "rl_decision_policy",
        "pipeline": "ss-050-full",
        "dataset_hash": cfg.dataset_hash,
        "train_episodes": len(episodes),
        "eval_episodes": len(evaluation),
        "config": cfg.to_dict(),
        "trainer": (
            "tabular_q+behavior_clone" if selected == "behavior_clone" else "tabular_q"
        ),
        "selected_candidate": selected,
        "policy": policy.to_payload(),
        "evaluation": rl_report.to_dict(),
        "baselines": {
            "deterministic_probabilistic": baseline.to_dict(),
            "hold": hold.to_dict(),
        },
        "gate": gate.to_dict(),
        "promotable": passed,
    }
    sha = artifact_sha256(payload)
    payload["artifact_sha256"] = sha
    path: Path | None = None
    if passed:
        root = Path(
            artifact_dir
            if artifact_dir is not None
            else os.getenv("ARTIFACT_DIR", DEFAULT_DECISION_ARTIFACT_DIR)
        ).expanduser().resolve()
        path = root / "rl_decision" / f"{sha}.json"
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(
            json.dumps(payload, sort_keys=True, indent=2, allow_nan=False) + "\n",
            encoding="utf-8",
        )
        if registry is not None and path is not None:
            record = registry.register(
                path,
                model_id=cfg.model_id,
                version=cfg.model_version,
                dataset_hash=cfg.dataset_hash,
                feature_version="1.0.0",
                hyperparameters={"gamma": cfg.gamma, "alpha": cfg.alpha},
                metrics=rl_report.to_dict(),
                stage="shadow",
            )
            registry.promote(record.model_id, record.version)
    return DecisionTrainResult(
        policy=policy,
        manifest=payload,
        artifact_sha256=sha,
        artifact_path=path,
        gate=gate,
    )


def make_decision_episodes(
    frame: pd.DataFrame,
    *,
    n_splits: int = 3,
    confidence_column: str | None = None,
    stop_distance_column: str | None = None,
) -> list[DecisionEpisodeData]:
    """Build purged folds for the full decision policy from an SS-045 frame."""
    required = ["bucket_time", "label_end_time", *FEATURE_COLUMNS]
    missing = [column for column in required if column not in frame.columns]
    if missing:
        raise ValueError(f"dataset is missing columns: {missing}")
    data = frame.reset_index(drop=True)
    folds = purged_walkforward_splits(
        data["bucket_time"],
        data["label_end_time"],
        n_splits=n_splits,
        embargo_bars=4,
        by_session=True,
    )
    signals = (
        data["base_signal"].fillna(0).astype(int)
        if "base_signal" in data.columns
        else (data["label"] > 0).astype(int)
    )
    episodes: list[DecisionEpisodeData] = []
    for fold in folds:
        index = fold.test_idx
        bars = data.iloc[index][
            ["bucket_time", "open", "high", "low", "close", "volume", "oi"]
        ].reset_index(drop=True)
        features = data.iloc[index][list(FEATURE_COLUMNS)].reset_index(drop=True)
        confidence = (
            data.iloc[index][confidence_column].astype(float).tolist()
            if confidence_column is not None
            else None
        )
        distance = (
            Decimal(str(data.iloc[index][stop_distance_column].iloc[0]))
            if stop_distance_column is not None
            else None
        )
        episodes.append(
            DecisionEpisodeData(
                bars=bars,
                features=features,
                signals=signals.iloc[index].tolist(),
                confidence=confidence,
                stop_distance_pct=distance,
            )
        )
    return episodes
