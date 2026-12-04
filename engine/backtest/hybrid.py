"""Hybrid strategy + RL decision layer for backtests.

The base strategy still emits ``{-1, 0, 1}``. The RL policy supplies a weight
for every action variant (direction × size × stop). The two distributions are
combined and the highest-weight variant wins; its direction and size are passed
to the execution simulator. This is an inference-time blend, not training.
"""

from __future__ import annotations

from dataclasses import dataclass
from decimal import Decimal
from typing import Any, Mapping

import numpy as np
import pandas as pd

from ml.features import FEATURE_COLUMNS
from rl.decision_env import ACTION_COUNT, DIRECTIONS, decode_action
from rl.decision_train import decision_state_key
from rl.policy import TabularPolicy


@dataclass(frozen=True, slots=True)
class HybridDecision:
    signal: int
    action: int
    direction: str
    size: Decimal
    stop_mode: str
    strategy_signal: int
    rl_weight: float
    winner_weight: float


def decision_mask(*, has_position: bool, can_buy: bool) -> np.ndarray:
    """Action mask mirroring the decision env for inference."""
    mask = np.zeros(ACTION_COUNT, dtype=np.bool_)
    for size_index in range(3):
        mask[size_index * 3] = True  # hold + none
        if has_position:
            mask[size_index * 3 + 1] = True
            mask[size_index * 3 + 2] = True
    if can_buy:
        for size_index in range(3):
            mask[9 + size_index * 3] = True  # buy + none
    if has_position:
        for size_index in range(3):
            mask[18 + size_index * 3] = True  # sell + none
    return mask


def _softmax(values: np.ndarray, mask: np.ndarray) -> np.ndarray:
    valid = values[mask]
    if valid.size == 0:
        return np.zeros_like(values, dtype=np.float64)
    shifted = np.exp(valid - np.max(valid))
    out = np.zeros_like(values, dtype=np.float64)
    out[mask] = shifted / shifted.sum()
    return out


@dataclass(slots=True)
class HybridPolicy:
    """Blend a strategy direction with an RL policy's action weights."""

    policy: TabularPolicy
    strategy_weight: float = 1.0
    rl_weight: float = 0.5
    model_version: str = ""

    def __post_init__(self) -> None:
        if self.strategy_weight < 0 or self.rl_weight < 0:
            raise ValueError("weights must be non-negative")
        if self.strategy_weight + self.rl_weight <= 0:
            raise ValueError("at least one weight must be positive")

    def decide(
        self,
        *,
        strategy_signal: int,
        features: Mapping[str, Any] | pd.Series,
        has_position: bool,
        can_buy: bool,
        qty_fraction: float,
        stop_distance: float,
        cash_fraction: float,
        drawdown: float,
        time_fraction: float,
        confidence: float,
    ) -> HybridDecision:
        feature_values = _feature_values(features)
        observation = np.concatenate(
            [
                feature_values,
                np.asarray(
                    [
                        float(has_position),
                        qty_fraction,
                        stop_distance,
                        cash_fraction,
                        drawdown,
                        time_fraction,
                        confidence,
                    ],
                    dtype=np.float32,
                ),
            ]
        ).astype(np.float32)
        mask = decision_mask(has_position=has_position, can_buy=can_buy)
        state = decision_state_key(observation)
        q_values = self.policy.q_values(state)
        rl = _softmax(q_values, mask)

        strategy = np.zeros(ACTION_COUNT, dtype=np.float64)
        target = {1: "buy", -1: "sell", 0: "hold"}[strategy_signal]
        for action in range(ACTION_COUNT):
            if DIRECTIONS[action // 9] == target:
                strategy[action] = 1.0
        strategy /= strategy.sum()

        combined = (
            self.strategy_weight * strategy + self.rl_weight * rl
        )
        combined[~mask] = -np.inf
        winner = int(np.argmax(combined))
        direction, size, stop_mode = decode_action(winner)
        signal = {"buy": 1, "sell": -1, "hold": 0}[direction]
        return HybridDecision(
            signal=signal,
            action=winner,
            direction=direction,
            size=size,
            stop_mode=stop_mode,
            strategy_signal=strategy_signal,
            rl_weight=float(rl[winner]),
            winner_weight=float(combined[winner]),
        )


def _feature_values(features: Mapping[str, Any] | pd.Series) -> np.ndarray:
    values: np.ndarray
    if isinstance(features, pd.Series):
        if all(column in features.index for column in FEATURE_COLUMNS):
            values = np.asarray(
                features[list(FEATURE_COLUMNS)].to_numpy(dtype=np.float64),
                dtype=np.float64,
            )
        else:
            numeric = pd.to_numeric(features, errors="coerce").dropna()
            values = np.asarray(numeric, dtype=np.float64)
    else:
        if all(column in features for column in FEATURE_COLUMNS):
            values = np.asarray(
                [float(features[column]) for column in FEATURE_COLUMNS],
                dtype=np.float64,
            )
        else:
            numeric_map = {
                key: float(value)
                for key, value in features.items()
                if isinstance(value, (int, float, np.integer, np.floating))
            }
            values = np.asarray(list(numeric_map.values()), dtype=np.float64)
    values = np.nan_to_num(values, nan=0.0, posinf=0.0, neginf=0.0)
    if values.size < 8:
        values = np.pad(values, (0, 8 - values.size))
    return values[:8].astype(np.float32)
