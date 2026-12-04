"""Tests for SS-047 confidence-gated position sizing and risk budget."""

from __future__ import annotations

import logging
from datetime import datetime, timedelta, timezone
from decimal import Decimal
from typing import Any

import numpy as np
import pandas as pd
import pytest

from backtest import BacktestConfig, SizingRule, event_driven, vectorized
from backtest.confidence import (
    CallableConfidenceProvider,
    ConfidenceContext,
    ModelConfidenceProvider,
    SeriesConfidenceProvider,
    StaticConfidenceProvider,
)
from costs import fixed_ticks
from sdk import BaseStrategy, Signal

IST = timezone(timedelta(hours=5, minutes=30))


def _make_df(
    opens: list[float] | None = None,
    closes: list[float] | None = None,
    volumes: list[int] | None = None,
) -> pd.DataFrame:
    opens = opens or [100.0, 100.0, 100.0, 100.0, 100.0]
    closes = closes or [101.0, 101.0, 101.0, 101.0, 101.0]
    n = len(opens)
    vols = volumes or [100_000] * n
    timestamps = [
        datetime(2024, 1, 1, 9, 15, tzinfo=IST) + timedelta(minutes=5 * i)
        for i in range(n)
    ]
    return pd.DataFrame(
        {
            "bucket_time": timestamps,
            "open": opens,
            "high": [max(o, c) + 0.5 for o, c in zip(opens, closes)],
            "low": [min(o, c) - 0.5 for o, c in zip(opens, closes)],
            "close": closes,
            "volume": vols,
            "oi": [0] * n,
        }
    )


class _ScriptedStrategy(BaseStrategy):
    def __init__(self, signals: list[int]) -> None:
        super().__init__()
        self._signals = signals

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        df["signal"] = self._signals
        return df


class _BuyOnceEvent(BaseStrategy):
    params: dict[str, Any] = {}

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        raise NotImplementedError

    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        return Signal.BUY if len(history) == 0 else Signal.HOLD


def _config(**overrides: object) -> BacktestConfig:
    base: dict[str, object] = {
        "initial_capital": Decimal("100000.00"),
        "sizing_rule": SizingRule.CONFIDENCE_SCALED,
        "sizing_value": Decimal("100000.00"),
        "participation_cap_pct": Decimal("1.0"),
        "slippage_model": fixed_ticks(0),
        "min_confidence": 0.0,
        "max_position_pct": Decimal("1.0"),
        "risk_per_trade_pct": Decimal("1.0"),
        "stop_distance_pct": Decimal("0.005"),
    }
    base.update(overrides)
    return BacktestConfig(**base)  # type: ignore[arg-type]


def _run_size(confidence: float, **overrides: object) -> int:
    result = vectorized.run(
        _make_df(),
        _ScriptedStrategy([1, 0, 0, 0, 0]),
        _config(**overrides),
        confidence_provider=StaticConfidenceProvider(confidence),
    )
    if not result.trades:
        return 0
    assert len(result.trades) == 1
    return result.trades[0].qty


def test_size_is_non_decreasing_with_confidence() -> None:
    sizes = [_run_size(confidence) for confidence in (0.4, 0.6, 0.8, 1.0)]
    assert sizes == sorted(sizes)
    assert sizes[0] < sizes[-1]


@pytest.mark.parametrize("max_position_pct", [Decimal("0.05"), Decimal("0.10")])
def test_max_position_pct_is_a_hard_cap(max_position_pct: Decimal) -> None:
    qty = _run_size(1.0, max_position_pct=max_position_pct)
    notional = Decimal(qty) * Decimal("100")
    assert notional <= Decimal("100000") * max_position_pct


def test_risk_per_trade_pct_is_a_hard_cap() -> None:
    qty = _run_size(
        1.0,
        risk_per_trade_pct=Decimal("0.01"),
        stop_distance_pct=Decimal("0.02"),
    )
    # Risk budget 1,000 / (100 * 0.02) = 500 shares.
    assert qty == 500
    assert Decimal(qty) * Decimal("100") * Decimal("0.02") <= Decimal("1000")


def test_confidence_below_min_skips_trade() -> None:
    result = vectorized.run(
        _make_df(),
        _ScriptedStrategy([1, 0, 0, 0, 0]),
        _config(min_confidence=0.5),
        confidence_provider=StaticConfidenceProvider(0.49),
    )
    assert result.trades == []
    assert "confidence_below_threshold" in result.meta["limitations"]


def test_step_curve_is_all_or_nothing() -> None:
    low = _run_size(0.6, confidence_curve="step", min_confidence=0.5)
    high = _run_size(0.9, confidence_curve="step", min_confidence=0.5)
    assert low == high == 1000


def test_full_confidence_matches_legacy_fixed_capital() -> None:
    df = _make_df()
    strategy = _ScriptedStrategy([1, 0, -1, 0, 0])
    legacy = vectorized.run(
        df,
        strategy,
        BacktestConfig(
            sizing_rule=SizingRule.FIXED_CAPITAL,
            sizing_value=Decimal("100000.00"),
            participation_cap_pct=Decimal("1.0"),
            slippage_model=fixed_ticks(0),
        ),
    )
    scaled = vectorized.run(
        df,
        strategy,
        _config(),
        confidence_provider=StaticConfidenceProvider(1.0),
    )
    assert scaled.trades == legacy.trades
    assert scaled.equity == legacy.equity


def test_missing_provider_degrades_to_base_sizing(
    caplog: pytest.LogCaptureFixture,
) -> None:
    df = _make_df()
    strategy = _ScriptedStrategy([1, 0, -1, 0, 0])
    legacy = vectorized.run(
        df,
        strategy,
        BacktestConfig(
            sizing_rule=SizingRule.FIXED_CAPITAL,
            sizing_value=Decimal("100000.00"),
            participation_cap_pct=Decimal("1.0"),
            slippage_model=fixed_ticks(0),
        ),
    )
    with caplog.at_level(logging.WARNING):
        degraded = vectorized.run(df, strategy, _config())
    assert degraded.trades == legacy.trades
    assert "confidence_provider_missing" in degraded.meta["limitations"]
    assert any("without a confidence provider" in r.message for r in caplog.records)


def test_out_of_range_confidence_degrades() -> None:
    result = vectorized.run(
        _make_df(),
        _ScriptedStrategy([1, 0, 0, 0, 0]),
        _config(),
        confidence_provider=CallableConfidenceProvider(lambda _: 1.5),
    )
    assert len(result.trades) == 1
    assert "confidence_invalid" in result.meta["limitations"]


def test_event_driven_matches_vectorized_sizing() -> None:
    df = _make_df()
    cfg = _config()
    vec = vectorized.run(
        df,
        _ScriptedStrategy([1, 0, 0, 0, 0]),
        cfg,
        confidence_provider=StaticConfidenceProvider(0.5),
    )
    evt = event_driven.run(
        df,
        _BuyOnceEvent(),
        cfg,
        warmup_bars=0,
        history_window=len(df),
        confidence_provider=StaticConfidenceProvider(0.5),
    )
    assert vec.trades[0].qty == evt.trades[0].qty == 500


def test_model_and_series_providers_integrate() -> None:
    class _FakeModel:
        def predict_confidence(self, context: Any) -> np.ndarray:
            return np.asarray([0.75])

    df = _make_df()
    model_provider = ModelConfidenceProvider(
        model=_FakeModel(),
        feature_fn=lambda context: {"close": float(context.bar["close"])},
    )
    result = vectorized.run(
        df,
        _ScriptedStrategy([1, 0, 0, 0, 0]),
        _config(),
        confidence_provider=model_provider,
    )
    assert result.trades[0].qty == 750

    series = pd.Series(
        [0.25, 0.5], index=[df["bucket_time"].iloc[0], df["bucket_time"].iloc[1]]
    )
    series_provider = SeriesConfidenceProvider(series)
    context = ConfidenceContext(
        bar_index=0,
        timestamp=df["bucket_time"].iloc[0].to_pydatetime(),
        bar={},
    )
    assert series_provider.confidence(context) == 0.25


def test_property_size_never_exceeds_cash_or_position_cap() -> None:
    for confidence in np.linspace(0.0, 1.0, 11):
        for max_position in (Decimal("0.05"), Decimal("0.25"), Decimal("1.0")):
            qty = _run_size(
                float(confidence), max_position_pct=max_position
            )
            notional = Decimal(qty) * Decimal("100")
            assert notional <= Decimal("100000")
            assert notional <= Decimal("100000") * max_position
