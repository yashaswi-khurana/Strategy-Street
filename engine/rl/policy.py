"""Deterministic tabular policy for the shadow stop-management env (SS-050).

Stable-Baselines3/PPO is optional in this environment; the artifact records the
trainer used. The tabular fallback is deterministic, inspectable and sufficient
for shadow evaluation, while the environment is Gymnasium-compatible for a PPO
upgrade.
"""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any, Callable

import numpy as np
import numpy.typing as npt

from .env import ACTIONS


def _discretize(observation: npt.NDArray[np.float32]) -> tuple[int, ...]:
    """Bucket the six position/risk/time/confidence stats at the vector tail."""
    tail = observation[-6:]
    has_position = int(float(tail[0]) > 0.5)
    qty_bucket = int(min(3.0, max(0.0, float(tail[1]) * 4.0)))
    stop_bucket = int(min(4.0, max(0.0, float(tail[2]) * 20.0)))
    drawdown_bucket = int(min(4.0, max(0.0, float(tail[3]) * 20.0)))
    time_bucket = int(min(4.0, max(0.0, float(tail[4]) * 5.0)))
    confidence_bucket = int(min(4.0, max(0.0, float(tail[5]) * 5.0)))
    return (
        has_position,
        qty_bucket,
        stop_bucket,
        drawdown_bucket,
        time_bucket,
        confidence_bucket,
    )


@dataclass
class TabularPolicy:
    """Epsilon-greedy Q-table over discretized state buckets."""

    epsilon: float = 0.1
    seed: int = 7
    action_count: int = len(ACTIONS)
    state_fn: Callable[
        [npt.NDArray[np.float32]], tuple[int, ...]
    ] = _discretize
    q_table: dict[tuple[int, ...], npt.NDArray[np.float64]] = field(
        default_factory=dict
    )

    def __post_init__(self) -> None:
        if not (0.0 <= self.epsilon <= 1.0):
            raise ValueError("epsilon must be in [0, 1]")
        if self.action_count < 1:
            raise ValueError("action_count must be >= 1")
        self._rng = np.random.default_rng(self.seed)

    def q_values(self, state: tuple[int, ...]) -> npt.NDArray[np.float64]:
        if state not in self.q_table:
            self.q_table[state] = np.zeros(
                self.action_count, dtype=np.float64
            )
        return self.q_table[state]

    def act(
        self,
        observation: npt.NDArray[np.float32],
        mask: npt.NDArray[np.bool_],
        *,
        explore: bool = True,
    ) -> int:
        valid = np.flatnonzero(mask)
        if valid.size == 0:
            return 0
        if explore and self._rng.random() < self.epsilon:
            return int(self._rng.choice(valid))
        state = self.state_fn(observation)
        values = self.q_values(state).copy()
        values[~mask] = -np.inf
        return int(np.argmax(values))

    def update(
        self,
        state: tuple[int, ...],
        action: int,
        reward: float,
        next_state: tuple[int, ...],
        next_mask: npt.NDArray[np.bool_],
        *,
        terminated: bool,
        alpha: float,
        gamma: float,
    ) -> None:
        current = self.q_values(state)
        next_values = self.q_values(next_state).copy()
        next_values[~next_mask] = -np.inf
        target = reward
        if not terminated:
            target += gamma * float(np.max(next_values))
        current[action] += alpha * (target - current[action])

    def to_payload(self) -> dict[str, Any]:
        return {
            "kind": "tabular_q",
            "epsilon": self.epsilon,
            "seed": self.seed,
            "action_count": self.action_count,
            "actions": list(ACTIONS),
            "q_table": {
                "|".join(str(part) for part in state): [
                    float(value) for value in values
                ]
                for state, values in sorted(self.q_table.items())
            },
        }

    @classmethod
    def from_payload(cls, payload: dict[str, Any]) -> TabularPolicy:
        policy = cls(
            epsilon=float(payload["epsilon"]),
            seed=int(payload["seed"]),
            action_count=int(payload.get("action_count", len(ACTIONS))),
        )
        raw = payload.get("q_table", {})
        if isinstance(raw, dict):
            for key, values in raw.items():
                state = tuple(int(part) for part in str(key).split("|"))
                policy.q_table[state] = np.asarray(values, dtype=np.float64)
        return policy


def state_key(observation: npt.NDArray[np.float32]) -> tuple[int, ...]:
    return _discretize(observation)
