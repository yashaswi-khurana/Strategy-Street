"""Per-strategy adaptive RL runtime with online learning.

Every strategy has the same small MLP architecture but its own weights. The
runtime blends RL probabilities with the deterministic strategy signal by
``rl_weight`` (0 = pure strategy, 1 = pure RL), applies size/stop/risk-reward
proposals under hard caps, and performs a causal policy-gradient update after
each closed trade. It never uses future data.
"""

from __future__ import annotations

import fcntl
import hashlib
import json
import os
import tempfile
import threading
from contextlib import contextmanager
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Callable, Iterator, Mapping, Protocol, cast

import numpy as np
import numpy.typing as npt
import pandas as pd

ARCHITECTURE_VERSION = "mlp-16-32-32-v1"
INPUT_DIM = 16
HIDDEN = 32
STOP_MIN = 0.0025
STOP_MAX_DEFAULT = 0.05
RR_MIN = 1.0
RR_MAX = 3.0
SIZE_SIGMA = 0.10
STOP_SIGMA = 0.01
RR_SIGMA = 0.20
MAX_UPDATE_NORM = 5.0


def _sigmoid(value: npt.NDArray[np.float64]) -> npt.NDArray[np.float64]:
    return np.asarray(
        1.0 / (1.0 + np.exp(-np.clip(value, -50.0, 50.0))),
        dtype=np.float64,
    )


def _softmax(value: npt.NDArray[np.float64]) -> npt.NDArray[np.float64]:
    shifted = np.exp(value - np.max(value))
    return np.asarray(shifted / shifted.sum(), dtype=np.float64)


def _state_hash(payload: Mapping[str, Any]) -> str:
    raw = json.dumps(payload, sort_keys=True, separators=(",", ":"))
    return hashlib.sha256(raw.encode("utf-8")).hexdigest()


@dataclass(frozen=True, slots=True)
class PolicyAction:
    direction: int  # 0 hold, 1 buy, 2 sell
    size: float
    stop: float
    rr: float
    probs: tuple[float, float, float]


@dataclass(frozen=True, slots=True)
class RuntimeDecision:
    signal: int
    size_fraction: float
    stop_distance_pct: float | None
    take_profit_pct: float | None
    strategy_signal: int
    rl_probs: tuple[float, float, float]
    combined_probs: tuple[float, float, float]
    state_hash: str
    action: PolicyAction


class StrategyRLPolicy:
    """Tiny MLP with a shared architecture and per-strategy parameters."""

    def __init__(
        self, weights: dict[str, npt.NDArray[np.float64]] | None = None
    ) -> None:
        if weights is None:
            rng = np.random.default_rng(7)
            weights = {
                "W1": rng.normal(0.0, 0.2, (HIDDEN, INPUT_DIM)),
                "b1": np.zeros(HIDDEN),
                "W2": rng.normal(0.0, 0.2, (HIDDEN, HIDDEN)),
                "b2": np.zeros(HIDDEN),
                "Wd": rng.normal(0.0, 0.2, (3, HIDDEN)),
                "bd": np.zeros(3),
                "Ws": rng.normal(0.0, 0.2, (1, HIDDEN)),
                "bs": np.zeros(1),
                "Wt": rng.normal(0.0, 0.2, (1, HIDDEN)),
                "bt": np.zeros(1),
                "Wr": rng.normal(0.0, 0.2, (1, HIDDEN)),
                "br": np.zeros(1),
            }
        self.weights = weights

    def _forward(self, state: npt.NDArray[np.float64]) -> tuple[
        npt.NDArray[np.float64],
        npt.NDArray[np.float64],
        npt.NDArray[np.float64],
        npt.NDArray[np.float64],
        dict[str, npt.NDArray[np.float64]],
    ]:
        w = self.weights
        h1 = np.tanh(state @ w["W1"].T + w["b1"])
        h2 = np.tanh(h1 @ w["W2"].T + w["b2"])
        probs = _softmax(h2 @ w["Wd"].T + w["bd"])
        size = float(_sigmoid(h2 @ w["Ws"].T + w["bs"])[0])
        stop = float(_sigmoid(h2 @ w["Wt"].T + w["bt"])[0])
        rr = float(_sigmoid(h2 @ w["Wr"].T + w["br"])[0])
        cache = {"h1": h1, "h2": h2, "state": state}
        return probs, np.asarray([size]), np.asarray([stop]), np.asarray([rr]), cache

    def act(
        self,
        state: npt.NDArray[np.float64],
        *,
        max_stop: float,
        explore: bool,
        rng: np.random.Generator,
    ) -> PolicyAction:
        probs, size_mu, stop_mu, rr_mu, _ = self._forward(state)
        if explore:
            direction = int(rng.choice(3, p=probs))
        else:
            direction = int(np.argmax(probs))
        size = float(
            np.clip(
                size_mu[0] + (rng.normal(0, SIZE_SIGMA) if explore else 0.0),
                0.0,
                1.0,
            )
        )
        raw_stop = float(
            np.clip(
                stop_mu[0] + (rng.normal(0, STOP_SIGMA) if explore else 0.0),
                0.0,
                1.0,
            )
        )
        stop = STOP_MIN + raw_stop * (max_stop - STOP_MIN)
        raw_rr = float(
            np.clip(
                rr_mu[0] + (rng.normal(0, RR_SIGMA) if explore else 0.0),
                0.0,
                1.0,
            )
        )
        rr = RR_MIN + raw_rr * (RR_MAX - RR_MIN)
        return PolicyAction(
            direction=direction,
            size=size,
            stop=stop,
            rr=rr,
            probs=(float(probs[0]), float(probs[1]), float(probs[2])),
        )

    def update(
        self,
        state: npt.NDArray[np.float64],
        action: PolicyAction,
        reward: float,
        baseline: float,
        *,
        learning_rate: float,
        max_stop: float,
    ) -> None:
        """Causal policy-gradient step. Reward must be realized, never future."""
        probs, size_mu, stop_mu, rr_mu, cache = self._forward(state)
        h1, h2 = cache["h1"], cache["h2"]
        advantage = float(np.clip(reward - baseline, -10.0, 10.0))

        dlogits = -probs
        dlogits[action.direction] += 1.0
        dlogits *= advantage
        dsize = (
            (action.size - size_mu[0])
            / (SIZE_SIGMA**2)
            * size_mu[0]
            * (1.0 - size_mu[0])
            * advantage
        )
        raw_stop = (action.stop - STOP_MIN) / max(max_stop - STOP_MIN, 1e-9)
        dstop_raw = (
            (raw_stop - stop_mu[0])
            / (STOP_SIGMA**2)
            * stop_mu[0]
            * (1.0 - stop_mu[0])
            * advantage
        )
        raw_rr = (action.rr - RR_MIN) / (RR_MAX - RR_MIN)
        drr_raw = (
            (raw_rr - rr_mu[0])
            / (RR_SIGMA**2)
            * rr_mu[0]
            * (1.0 - rr_mu[0])
            * advantage
        )

        w = self.weights
        dh2 = (
            w["Wd"].T @ dlogits
            + w["Ws"][0] * dsize
            + w["Wt"][0] * dstop_raw
            + w["Wr"][0] * drr_raw
        )
        grads: dict[str, npt.NDArray[np.float64]] = {
            "Wd": np.outer(dlogits, h2),
            "bd": dlogits,
            "Ws": np.outer([dsize], h2),
            "bs": np.asarray([dsize]),
            "Wt": np.outer([dstop_raw], h2),
            "bt": np.asarray([dstop_raw]),
            "Wr": np.outer([drr_raw], h2),
            "br": np.asarray([drr_raw]),
            "W2": np.outer(dh2, h1),
            "b2": dh2,
        }
        dh1 = (w["W2"].T @ dh2) * (1.0 - h1**2)
        grads["W1"] = np.outer(dh1, state)
        grads["b1"] = dh1

        norm = float(np.sqrt(sum(float(np.sum(g * g)) for g in grads.values())))
        scale = min(1.0, MAX_UPDATE_NORM / norm) if norm > 0 else 1.0
        for key, grad in grads.items():
            self.weights[key] = self.weights[key] - learning_rate * scale * grad

    def to_payload(self) -> dict[str, Any]:
        return {
            "architecture_version": ARCHITECTURE_VERSION,
            "weights": {
                key: [float(value) for value in array.reshape(-1)]
                for key, array in sorted(self.weights.items())
            },
            "shapes": {
                key: list(array.shape) for key, array in sorted(self.weights.items())
            },
        }

    @classmethod
    def from_payload(cls, payload: Mapping[str, Any]) -> StrategyRLPolicy:
        if payload.get("architecture_version") != ARCHITECTURE_VERSION:
            raise ValueError("unsupported RL architecture version")
        shapes = payload["shapes"]
        weights = {
            key: np.asarray(values, dtype=np.float64).reshape(shapes[key])
            for key, values in payload["weights"].items()
        }
        return cls(weights)


class StrategyRLStore(Protocol):
    def load(self, strategy_id: str) -> dict[str, Any] | None:
        ...

    def save(self, strategy_id: str, payload: Mapping[str, Any]) -> None:
        ...


class MemoryStrategyRLStore:
    def __init__(self) -> None:
        self._data: dict[str, dict[str, Any]] = {}
        self._lock = threading.Lock()

    def load(self, strategy_id: str) -> dict[str, Any] | None:
        with self._lock:
            return self._data.get(strategy_id)

    def save(self, strategy_id: str, payload: Mapping[str, Any]) -> None:
        with self._lock:
            self._data[strategy_id] = dict(payload)

    def locked_update(
        self,
        strategy_id: str,
        updater: Callable[[dict[str, Any] | None], Mapping[str, Any]],
    ) -> dict[str, Any]:
        with self._lock:
            current = self._data.get(strategy_id)
            updated = dict(updater(current))
            self._data[strategy_id] = updated
            return updated


class FileStrategyRLStore:
    """Atomic, flock-synchronized JSON state store; one file per strategy id."""

    def __init__(self, root: Path | str | None = None) -> None:
        self.root = Path(
            root
            if root is not None
            else os.getenv("RL_STATE_DIR", "/tmp/strategy-street-artifacts/rl_state")
        ).expanduser().resolve()

    def _path(self, strategy_id: str) -> Path:
        safe = "".join(c for c in strategy_id if c.isalnum() or c in "-_")
        return self.root / f"{safe or 'unknown'}.json"

    def _lock_path(self, strategy_id: str) -> Path:
        path = self._path(strategy_id)
        return path.with_name(f"{path.name}.lock")

    @contextmanager
    def _locked(self, strategy_id: str, *, shared: bool = False) -> Iterator[None]:
        lock_path = self._lock_path(strategy_id)
        lock_path.parent.mkdir(parents=True, exist_ok=True)
        mode = fcntl.LOCK_SH if shared else fcntl.LOCK_EX
        # Reuse the lockfile without unlinking to avoid POSIX flock unlink races.
        with open(lock_path, "a+", encoding="utf-8") as lock_file:
            fcntl.flock(lock_file.fileno(), mode)
            try:
                yield
            finally:
                fcntl.flock(lock_file.fileno(), fcntl.LOCK_UN)

    def _read_unlocked(self, path: Path) -> dict[str, Any] | None:
        if not path.exists():
            return None
        try:
            payload = json.loads(path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError):
            return None
        return payload if isinstance(payload, dict) else None

    def _write_unlocked(self, path: Path, payload: Mapping[str, Any]) -> None:
        path.parent.mkdir(parents=True, exist_ok=True)
        descriptor, temporary = tempfile.mkstemp(
            dir=path.parent, prefix=f".{path.name}."
        )
        try:
            with os.fdopen(descriptor, "w", encoding="utf-8") as handle:
                json.dump(payload, handle, sort_keys=True, indent=2)
                handle.write("\n")
                handle.flush()
                os.fsync(handle.fileno())
            os.replace(temporary, path)
        finally:
            if os.path.exists(temporary):
                os.unlink(temporary)

    def load(self, strategy_id: str) -> dict[str, Any] | None:
        path = self._path(strategy_id)
        with self._locked(strategy_id, shared=True):
            return self._read_unlocked(path)

    def save(self, strategy_id: str, payload: Mapping[str, Any]) -> None:
        path = self._path(strategy_id)
        with self._locked(strategy_id, shared=False):
            self._write_unlocked(path, payload)

    def locked_update(
        self,
        strategy_id: str,
        updater: Callable[[dict[str, Any] | None], Mapping[str, Any]],
    ) -> dict[str, Any]:
        """Atomically read, transform, and write state under an exclusive flock."""
        path = self._path(strategy_id)
        with self._locked(strategy_id, shared=False):
            current = self._read_unlocked(path)
            updated = dict(updater(current))
            self._write_unlocked(path, updated)
            return updated


@dataclass(slots=True)
class RLRuntime:
    """Per-strategy online RL runtime used by backtest/paper."""

    strategy_id: str
    store: StrategyRLStore
    rl_weight: float = 0.0
    learning: bool = True
    learning_rate: float = 0.02
    max_stop: float = STOP_MAX_DEFAULT
    seed: int = 7
    policy: StrategyRLPolicy = field(default_factory=StrategyRLPolicy)
    baseline: float = 0.0
    updates: int = 0
    last_reward: float = 0.0
    state_hash: str = ""
    _pending: tuple[npt.NDArray[np.float64], PolicyAction, str] | None = None
    _rng: np.random.Generator = field(default_factory=lambda: np.random.default_rng(7))
    _base_weights: dict[str, npt.NDArray[np.float64]] = field(
        default_factory=dict, init=False, repr=False
    )
    _base_updates: int = field(default=0, init=False, repr=False)
    _base_baseline: float = field(default=0.0, init=False, repr=False)

    def __post_init__(self) -> None:
        if not (0.0 <= self.rl_weight <= 1.0):
            raise ValueError("rl_weight must be in [0, 1]")
        self._rng = np.random.default_rng(self.seed)
        self._load()

    def _snapshot_base(self) -> None:
        self._base_weights = {
            key: value.copy() for key, value in self.policy.weights.items()
        }
        self._base_updates = self.updates
        self._base_baseline = self.baseline

    def _load(self) -> None:
        payload = self.store.load(self.strategy_id)
        if not payload:
            self.state_hash = self._hash()
            self._snapshot_base()
            return
        try:
            self.policy = StrategyRLPolicy.from_payload(payload["policy"])
            self.baseline = float(payload.get("baseline", 0.0))
            self.updates = int(payload.get("updates", 0))
            self.last_reward = float(payload.get("last_reward", 0.0))
            self.state_hash = str(payload.get("state_hash", self._hash()))
        except (KeyError, TypeError, ValueError):
            # Corrupt state must not break a run; fall back to fresh weights.
            self.policy = StrategyRLPolicy()
            self.state_hash = self._hash()
        self._snapshot_base()

    def _hash(self) -> str:
        return _state_hash(
            {"policy": self.policy.to_payload(), "updates": self.updates}
        )

    def _build_merged_payload(
        self, current: Mapping[str, Any] | None
    ) -> dict[str, Any]:
        delta_updates = self.updates - self._base_updates
        delta_baseline = self.baseline - self._base_baseline

        merged_policy = self.policy
        merged_updates = self.updates
        merged_baseline = self.baseline
        merged_last_reward = self.last_reward

        if current:
            try:
                disk_policy = StrategyRLPolicy.from_payload(current["policy"])
                disk_updates = int(current.get("updates", 0))
                disk_baseline = float(current.get("baseline", 0.0))
                disk_last_reward = float(current.get("last_reward", 0.0))
            except (KeyError, TypeError, ValueError):
                disk_policy = None
            if disk_policy is not None:
                if delta_updates > 0 and self._base_weights:
                    merged_weights = {
                        key: disk_policy.weights[key]
                        + (self.policy.weights[key] - self._base_weights[key])
                        for key in disk_policy.weights
                    }
                    merged_policy = StrategyRLPolicy(merged_weights)
                    merged_updates = disk_updates + delta_updates
                    merged_baseline = disk_baseline + delta_baseline
                    merged_last_reward = self.last_reward
                else:
                    merged_policy = disk_policy
                    merged_updates = disk_updates
                    merged_baseline = disk_baseline
                    merged_last_reward = disk_last_reward

        state_hash = _state_hash(
            {"policy": merged_policy.to_payload(), "updates": merged_updates}
        )
        return {
            "strategy_id": self.strategy_id,
            "policy": merged_policy.to_payload(),
            "baseline": merged_baseline,
            "updates": merged_updates,
            "last_reward": merged_last_reward,
            "state_hash": state_hash,
            "updated_at": "runtime",
        }

    def save(self) -> None:
        if hasattr(self.store, "locked_update"):
            saved = cast(Any, self.store).locked_update(
                self.strategy_id, self._build_merged_payload
            )
        else:
            saved = self._build_merged_payload(self.store.load(self.strategy_id))
            self.store.save(self.strategy_id, saved)
        self.policy = StrategyRLPolicy.from_payload(saved["policy"])
        self.baseline = float(saved["baseline"])
        self.updates = int(saved["updates"])
        self.last_reward = float(saved["last_reward"])
        self.state_hash = str(saved["state_hash"])
        self._snapshot_base()

    def decide(
        self,
        *,
        features: Mapping[str, Any] | pd.Series | np.ndarray,
        strategy_signal: int,
        has_position: bool,
        qty_fraction: float,
        stop_distance: float,
        cash_fraction: float,
        drawdown: float,
        time_fraction: float,
        confidence: float,
        last_reward: float,
    ) -> RuntimeDecision:
        vector = build_state_vector(
            features,
            has_position=has_position,
            qty_fraction=qty_fraction,
            stop_distance=stop_distance,
            cash_fraction=cash_fraction,
            drawdown=drawdown,
            time_fraction=time_fraction,
            confidence=confidence,
            last_reward=last_reward,
        )
        action = self.policy.act(
            vector,
            max_stop=self.max_stop,
            explore=self.learning and self.rl_weight > 0,
            rng=self._rng,
        )
        strategy_probs = np.zeros(3)
        target = 1 if strategy_signal > 0 else 2 if strategy_signal < 0 else 0
        strategy_probs[target] = 1.0
        combined = self.rl_weight * np.asarray(action.probs) + (
            1.0 - self.rl_weight
        ) * strategy_probs
        direction = int(np.argmax(combined))
        signal = 1 if direction == 1 else -1 if direction == 2 else 0

        if self.rl_weight <= 0.0:
            size = 1.0
            stop_pct: float | None = None
            take_profit: float | None = None
        else:
            size = (1.0 - self.rl_weight) * 1.0 + self.rl_weight * action.size
            stop_pct = action.stop if signal != 0 else None
            take_profit = action.rr * action.stop if signal != 0 else None

        if not has_position and signal != 0:
            self._pending = (vector, action, self.state_hash)
        return RuntimeDecision(
            signal=signal,
            size_fraction=float(max(0.0, min(1.0, size))),
            stop_distance_pct=stop_pct,
            take_profit_pct=take_profit,
            strategy_signal=strategy_signal,
            rl_probs=action.probs,
            combined_probs=cast(
                tuple[float, float, float],
                tuple(float(value) for value in combined),
            ),
            state_hash=self.state_hash,
            action=action,
        )

    def on_trade_closed(self, net_return: float, *, persist: bool = True) -> None:
        """Update from a realized trade return; call only after the exit bar.

        ``persist=False`` defers the (fsync-backed) state write so a long
        backtest saves once at the end instead of once per closed trade.
        """
        if not self.learning or self._pending is None:
            return
        vector, action, previous_hash = self._pending
        reward = float(np.clip(net_return, -0.5, 0.5))
        self.policy.update(
            vector,
            action,
            reward,
            self.baseline,
            learning_rate=self.learning_rate,
            max_stop=self.max_stop,
        )
        self.baseline = 0.95 * self.baseline + 0.05 * reward
        self.last_reward = reward
        self.updates += 1
        self._pending = None
        if persist:
            self.state_hash = self._hash()
            self.save()
        _ = previous_hash


def build_state_vector(
    features: Mapping[str, Any] | pd.Series | np.ndarray,
    *,
    has_position: bool,
    qty_fraction: float,
    stop_distance: float,
    cash_fraction: float,
    drawdown: float,
    time_fraction: float,
    confidence: float,
    last_reward: float,
) -> npt.NDArray[np.float64]:
    if isinstance(features, np.ndarray):
        values = np.asarray(features, dtype=np.float64).reshape(-1)
    elif isinstance(features, pd.Series):
        values = np.asarray(
            pd.to_numeric(features, errors="coerce").fillna(0.0),
            dtype=np.float64,
        )
    else:
        numeric = [
            float(value)
            for value in features.values()
            if isinstance(value, (int, float, np.integer, np.floating))
        ]
        values = np.asarray(numeric, dtype=np.float64)
    values = np.nan_to_num(values, nan=0.0, posinf=0.0, neginf=0.0)[:8]
    if values.size < 8:
        values = np.pad(values, (0, 8 - values.size))
    stats = np.asarray(
        [
            float(has_position),
            float(qty_fraction),
            float(stop_distance),
            float(cash_fraction),
            float(drawdown),
            float(time_fraction),
            float(confidence),
            float(last_reward),
        ],
        dtype=np.float64,
    )
    return np.concatenate([values, stats])
