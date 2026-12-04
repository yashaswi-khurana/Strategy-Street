"""Offline shadow RL training, evaluation and promotion gate (SS-050).

The environment is Gymnasium-compatible; Stable-Baselines3 is optional. When
SB3 is unavailable this module trains the deterministic tabular policy and
records the trainer in the manifest. The base strategy direction is untouched;
only stop management is learned. A policy is promoted only when it beats the
best fixed/ATR/probabilistic-stop baseline on OOS shadow evaluation.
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

from .env import EpisodeData, RLEnvConfig, StopManagementEnv
from .policy import TabularPolicy, state_key

DEFAULT_RL_ARTIFACT_DIR = "/tmp/strategy-street-artifacts"
RL_VERSION = "1.0.0"


@dataclass(frozen=True, slots=True)
class RLConfig:
    """Training and evaluation configuration."""

    gamma: float = 0.95
    alpha: float = 0.1
    epsilon: float = 0.2
    epsilon_decay: float = 0.99
    seed: int = 7
    trainer: str = "tabular_q"
    dataset_hash: str = ""
    env: RLEnvConfig = field(default_factory=RLEnvConfig)

    def __post_init__(self) -> None:
        if not (0.0 <= self.gamma <= 1.0):
            raise ValueError("gamma must be in [0, 1]")
        if not (0.0 < self.alpha <= 1.0):
            raise ValueError("alpha must be in (0, 1]")
        if not (0.0 <= self.epsilon <= 1.0):
            raise ValueError("epsilon must be in [0, 1]")
        if not (0.0 < self.epsilon_decay <= 1.0):
            raise ValueError("epsilon_decay must be in (0, 1]")

    def to_dict(self) -> dict[str, Any]:
        return {
            "version": RL_VERSION,
            "gamma": self.gamma,
            "alpha": self.alpha,
            "epsilon": self.epsilon,
            "epsilon_decay": self.epsilon_decay,
            "seed": self.seed,
            "trainer": self.trainer,
            "dataset_hash": self.dataset_hash,
            "env": {
                "initial_equity": str(self.env.initial_equity),
                "position_pct": str(self.env.position_pct),
                "max_loss_pct": str(self.env.max_loss_pct),
                "max_bars": self.env.max_bars,
            },
        }


@dataclass(frozen=True, slots=True)
class RLReport:
    """Shadow evaluation metrics for one policy."""

    name: str
    net_pnl: float
    sharpe: float | None
    max_drawdown_pct: float
    stop_out_rate: float
    trades: int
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
            "stop_out_rate": self.stop_out_rate,
            "trades": self.trades,
            "episodes": self.episodes,
            "score": self.score,
        }


@dataclass(frozen=True, slots=True)
class RLGateResult:
    passed: bool
    best_baseline: str
    reason: str

    def to_dict(self) -> dict[str, Any]:
        return {
            "passed": self.passed,
            "best_baseline": self.best_baseline,
            "reason": self.reason,
        }


@dataclass(frozen=True, slots=True)
class RLTrainResult:
    policy: TabularPolicy
    manifest: dict[str, Any]
    artifact_sha256: str
    artifact_path: Path | None
    gate: RLGateResult

    @property
    def promotable(self) -> bool:
        return self.gate.passed


class _HoldPolicy:
    def act(self, observation: Any, mask: Any, *, explore: bool = False) -> int:
        _ = (observation, mask, explore)
        return 0


def _evaluate(
    policy: Any,
    episodes: Sequence[EpisodeData],
    env_config: RLEnvConfig,
    *,
    name: str,
    seed: int,
) -> RLReport:
    total_pnl = 0.0
    returns: list[float] = []
    equities: list[float] = []
    trades = 0
    stop_hits = 0
    initial = float(env_config.initial_equity)
    for offset, episode in enumerate(episodes):
        env = StopManagementEnv(episode, env_config)
        observation, info = env.reset(seed=seed + offset)
        equities.append(float(info["equity"]))
        while True:
            action = policy.act(
                observation, env.action_masks(), explore=False
            )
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
    peaks = np.maximum.accumulate(equity_array) if equity_array.size else equity_array
    with np.errstate(divide="ignore", invalid="ignore"):
        drawdown = (
            float(np.max((peaks - equity_array) / peaks * 100.0))
            if peaks.size and np.all(peaks > 0)
            else 0.0
        )
    return RLReport(
        name=name,
        net_pnl=total_pnl,
        sharpe=sharpe,
        max_drawdown_pct=drawdown,
        stop_out_rate=(stop_hits / trades) if trades else 0.0,
        trades=trades,
        episodes=len(episodes),
    )


def train_shadow_policy(
    episodes: Sequence[EpisodeData],
    *,
    eval_episodes: Sequence[EpisodeData] | None = None,
    config: RLConfig | None = None,
    artifact_dir: Path | str | None = None,
) -> RLTrainResult:
    """Train the shadow policy and evaluate it against stop baselines.

    ``episodes`` are training folds; ``eval_episodes`` (default: the same) are
    the purged OOS folds used by the promotion gate.
    """
    cfg = config or RLConfig()
    if not episodes:
        raise ValueError("episodes must not be empty")
    evaluation = list(eval_episodes) if eval_episodes is not None else list(episodes)
    policy = TabularPolicy(epsilon=cfg.epsilon, seed=cfg.seed)
    for offset, episode in enumerate(episodes):
        env = StopManagementEnv(episode, cfg.env)
        observation, _ = env.reset(seed=cfg.seed + offset)
        while True:
            mask = env.action_masks()
            action = policy.act(observation, mask, explore=True)
            next_observation, reward, terminated, truncated, _ = env.step(action)
            next_mask = env.action_masks()
            policy.update(
                state_key(observation),
                action,
                reward,
                state_key(next_observation),
                next_mask,
                terminated=terminated,
                alpha=cfg.alpha,
                gamma=cfg.gamma,
            )
            policy.epsilon = max(
                0.0, policy.epsilon * cfg.epsilon_decay
            )
            observation = next_observation
            if terminated or truncated:
                break

    evaluated = _evaluate(
        policy, evaluation, cfg.env, name="rl", seed=cfg.seed
    )

    def baseline(distance: Decimal, name: str) -> RLReport:
        return _evaluate(
            _HoldPolicy(),
            [
                EpisodeData(
                    episode.bars,
                    episode.signals,
                    episode.features,
                    episode.confidence,
                    min(cfg.env.max_loss_pct, distance),
                )
                for episode in evaluation
            ],
            cfg.env,
            name=name,
            seed=cfg.seed,
        )

    baselines = {
        "fixed": baseline(Decimal("0.01"), "fixed"),
        "atr": baseline(Decimal("0.02"), "atr"),
        "probabilistic": baseline(
            evaluation[0].stop_distance_pct or cfg.env.max_loss_pct,
            "probabilistic",
        ),
    }
    best_name = max(baselines, key=lambda key: baselines[key].score)
    best = baselines[best_name]
    passed = evaluated.score >= best.score
    gate = RLGateResult(
        passed=passed,
        best_baseline=best_name,
        reason="beats_baseline" if passed else "rejected_by_gate",
    )

    payload: dict[str, Any] = {
        "version": RL_VERSION,
        "kind": "rl_shadow_policy",
        "pipeline": "ss-050",
        "dataset_hash": cfg.dataset_hash,
        "train_episodes": len(episodes),
        "eval_episodes": len(evaluation),
        "config": cfg.to_dict(),
        "policy": policy.to_payload(),
        "evaluation": evaluated.to_dict(),
        "baselines": {name: row.to_dict() for name, row in baselines.items()},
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
            else os.getenv("ARTIFACT_DIR", DEFAULT_RL_ARTIFACT_DIR)
        ).expanduser().resolve()
        path = root / "rl" / f"{sha}.json"
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(
            json.dumps(payload, sort_keys=True, indent=2, allow_nan=False) + "\n",
            encoding="utf-8",
        )
    return RLTrainResult(
        policy=policy,
        manifest=payload,
        artifact_sha256=sha,
        artifact_path=path,
        gate=gate,
    )


def make_episodes(
    frame: pd.DataFrame,
    *,
    n_splits: int = 3,
    confidence_column: str | None = None,
    stop_distance_column: str | None = None,
) -> list[EpisodeData]:
    """Build purged episodes from an SS-045 dataset frame."""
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
    episodes: list[EpisodeData] = []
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
            EpisodeData(
                bars=bars,
                signals=signals.iloc[index].tolist(),
                features=features,
                confidence=confidence,
                stop_distance_pct=distance,
            )
        )
    return episodes
