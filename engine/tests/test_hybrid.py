"""Tests for the strategy + RL hybrid decision layer."""

from __future__ import annotations

from datetime import datetime, timedelta, timezone
from decimal import Decimal

import numpy as np
import pandas as pd

from backtest.hybrid import HybridPolicy, decision_mask
from backtest.types import BacktestConfig, SizingRule
from backtest.vectorized import run
from ml.features import FEATURE_COLUMNS
from rl.decision_env import ACTION_COUNT, action_index
from sdk import BaseStrategy

IST = timezone(timedelta(hours=5, minutes=30))


class _ConstantQ:
    def __init__(self, q: np.ndarray) -> None:
        self.q = q
        self.action_count = ACTION_COUNT

    def q_values(self, state: tuple[int, ...]) -> np.ndarray:
        _ = state
        return self.q


class _HoldStrategy(BaseStrategy):
    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        df["signal"] = 0
        return df


def _features() -> dict[str, float]:
    return {column: 0.0 for column in FEATURE_COLUMNS}


def _q_with(action: int, value: float = 10.0) -> np.ndarray:
    q = np.zeros(ACTION_COUNT)
    q[action] = value
    return q


def _hybrid(q: np.ndarray, *, strategy_weight: float, rl_weight: float) -> HybridPolicy:
    return HybridPolicy(
        policy=_ConstantQ(q),  # type: ignore[arg-type]
        strategy_weight=strategy_weight,
        rl_weight=rl_weight,
    )


def test_mask_allows_hold_and_buy_when_flat() -> None:
    mask = decision_mask(has_position=False, can_buy=True)
    assert mask[action_index("hold", Decimal("0.25"), "none")]
    assert mask[action_index("buy", Decimal("1.00"), "none")]
    assert not mask[action_index("sell", Decimal("1.00"), "none")]
    position = decision_mask(has_position=True, can_buy=False)
    assert position[action_index("sell", Decimal("1.00"), "none")]
    assert not position[action_index("buy", Decimal("1.00"), "none")]


def test_rl_weight_wins_when_strategy_weight_is_zero() -> None:
    hybrid = _hybrid(
        _q_with(action_index("buy", Decimal("1.00"), "none")),
        strategy_weight=0.0,
        rl_weight=1.0,
    )
    decision = hybrid.decide(
        strategy_signal=-1,
        features=_features(),
        has_position=False,
        can_buy=True,
        qty_fraction=0.0,
        stop_distance=0.0,
        cash_fraction=1.0,
        drawdown=0.0,
        time_fraction=0.5,
        confidence=0.8,
    )
    assert decision.direction == "buy"
    assert decision.size == Decimal("1.00")


def test_strategy_weight_wins_when_rl_weight_is_zero() -> None:
    hybrid = _hybrid(
        _q_with(action_index("buy", Decimal("1.00"), "none")),
        strategy_weight=1.0,
        rl_weight=0.0,
    )
    decision = hybrid.decide(
        strategy_signal=-1,
        features=_features(),
        has_position=True,
        can_buy=False,
        qty_fraction=1.0,
        stop_distance=0.02,
        cash_fraction=0.0,
        drawdown=0.01,
        time_fraction=0.5,
        confidence=0.8,
    )
    assert decision.direction == "sell"


def test_blend_picks_highest_weight_variant() -> None:
    hybrid = _hybrid(
        _q_with(action_index("buy", Decimal("0.50"), "none")),
        strategy_weight=0.25,
        rl_weight=1.0,
    )
    decision = hybrid.decide(
        strategy_signal=0,
        features=_features(),
        has_position=False,
        can_buy=True,
        qty_fraction=0.0,
        stop_distance=0.0,
        cash_fraction=1.0,
        drawdown=0.0,
        time_fraction=0.5,
        confidence=0.8,
    )
    assert decision.signal == 1
    assert decision.size == Decimal("0.50")


def _bars(count: int = 20) -> pd.DataFrame:
    times = [
        datetime(2024, 1, 2, 9, 15, tzinfo=IST) + timedelta(minutes=5 * i)
        for i in range(count)
    ]
    closes = [100.0 + i for i in range(count)]
    return pd.DataFrame(
        {
            "bucket_time": times,
            "open": closes,
            "high": [value + 0.5 for value in closes],
            "low": [value - 0.5 for value in closes],
            "close": closes,
            "volume": [100_000] * count,
            "oi": [0] * count,
        }
    )


def test_vectorized_backtest_uses_hybrid_buy() -> None:
    df = _bars()
    for column in FEATURE_COLUMNS:
        df[column] = 0.0
    hybrid = _hybrid(
        _q_with(action_index("buy", Decimal("1.00"), "none")),
        strategy_weight=0.0,
        rl_weight=1.0,
    )
    result = run(
        df,
        _HoldStrategy(),
        BacktestConfig(
            sizing_rule=SizingRule.FIXED_CAPITAL,
            initial_capital=Decimal("10000"),
            sizing_value=Decimal("10000"),
            participation_cap_pct=Decimal("1.0"),
        ),
        hybrid_policy=hybrid,
    )
    assert result.meta["hybrid_model_version"] == ""
    assert result.meta["hybrid_counts"]["buy"] > 0
    assert result.trades
    assert result.trades[0].qty > 0


def test_vectorized_capital_is_used_by_hybrid_sizing() -> None:
    df = _bars()
    for column in FEATURE_COLUMNS:
        df[column] = 0.0
    hybrid = _hybrid(
        _q_with(action_index("buy", Decimal("1.00"), "none")),
        strategy_weight=0.0,
        rl_weight=1.0,
    )
    small = run(
        df,
        _HoldStrategy(),
        BacktestConfig(
            sizing_rule=SizingRule.FIXED_CAPITAL,
            initial_capital=Decimal("1000"),
            sizing_value=Decimal("1000"),
            participation_cap_pct=Decimal("1.0"),
        ),
        hybrid_policy=hybrid,
    )
    large = run(
        df,
        _HoldStrategy(),
        BacktestConfig(
            sizing_rule=SizingRule.FIXED_CAPITAL,
            initial_capital=Decimal("10000"),
            sizing_value=Decimal("10000"),
            participation_cap_pct=Decimal("1.0"),
        ),
        hybrid_policy=hybrid,
    )
    assert small.trades[0].qty < large.trades[0].qty
