"""Tests for SS-048 capital-aware multi-stock portfolio backtesting."""

from __future__ import annotations

from datetime import datetime, timedelta, timezone
from decimal import Decimal

import pandas as pd

from backtest.portfolio import (
    PortfolioConfig,
    run_portfolio,
    validate_portfolio_result_schema,
)

IST = timezone(timedelta(hours=5, minutes=30))


def _bars(
    times: list[datetime],
    *,
    price: float = 100.0,
    step: float = 0.0,
) -> pd.DataFrame:
    closes = [price + step * i for i in range(len(times))]
    return pd.DataFrame(
        {
            "bucket_time": times,
            "open": closes,
            "high": [value + 1.0 for value in closes],
            "low": [value - 1.0 for value in closes],
            "close": closes,
            "volume": [100_000] * len(times),
            "oi": [0] * len(times),
        }
    )


def _intraday_times(count: int = 10) -> list[datetime]:
    start = datetime(2024, 1, 2, 9, 15, tzinfo=IST)
    return [start + timedelta(minutes=5 * i) for i in range(count)]


def _config(**overrides: object) -> PortfolioConfig:
    base: dict[str, object] = {
        "mode": "intraday",
        "initial_capital": Decimal("10000.00"),
        "max_positions": 5,
        "allocation": "equal",
        "max_exposure_pct": Decimal("1.0"),
        "mis_leverage": Decimal("1.0"),
    }
    base.update(overrides)
    return PortfolioConfig(**base)  # type: ignore[arg-type]


def _buy_hold(signals: list[int], times: list[datetime]) -> pd.Series:
    return pd.Series(signals, index=pd.DatetimeIndex(times))


def test_cash_never_negative_and_exposure_capped() -> None:
    times = _intraday_times(8)
    symbols = [f"SYM{i}" for i in range(5)]
    bars = {symbol: _bars(times, price=100.0) for symbol in symbols}
    signals = {
        symbol: _buy_hold([1, 0, 0, 0, -1, 0, 0, 0], times)
        for symbol in symbols
    }
    result = run_portfolio(
        bars,
        signals,
        config=_config(max_positions=5, max_exposure_pct=Decimal("0.8")),
    )
    validate_portfolio_result_schema(result.to_dict())

    for row in result.cash:
        assert row["value"] >= 0.0
    for row in result.exposure:
        assert row["value"] <= 10_000.0 * 0.8 + 1e-6
    assert len(result.attribution) == 5
    attribution_total = sum(
        item["net_pnl"] for item in result.to_dict()["attribution"].values()
    )
    assert result.metrics.net_pnl is not None
    assert abs(attribution_total - float(result.metrics.net_pnl)) < 0.02


def test_max_positions_limits_entries_and_records_skips() -> None:
    times = _intraday_times(6)
    symbols = [f"SYM{i:02d}" for i in range(10)]
    bars = {symbol: _bars(times) for symbol in symbols}
    signals = {
        symbol: _buy_hold([1, 0, 0, -1, 0, 0], times)
        for symbol in symbols
    }
    result = run_portfolio(bars, signals, config=_config(max_positions=3))

    entries = [trade for trade in result.trades if trade.reason == "signal_exit"]
    assert len(entries) == 3
    assert "max_positions_skipped:7" in result.meta["limitations"]


def test_intraday_squares_off_at_session_close() -> None:
    times = [
        datetime(2024, 1, 2, 9, 15, tzinfo=IST),
        datetime(2024, 1, 2, 15, 25, tzinfo=IST),
        datetime(2024, 1, 2, 15, 29, tzinfo=IST),
    ]
    bars = {"TCS": _bars(times)}
    signals = {"TCS": _buy_hold([1, 0, 0], times)}
    result = run_portfolio(bars, signals, config=_config())

    assert len(result.trades) == 1
    trade = result.trades[0]
    assert trade.reason == "session_close"
    assert trade.exit_time == times[-1]
    assert result.cash[-1]["value"] == result.equity[-1]["value"]


def test_long_term_holds_across_weekend() -> None:
    friday = [
        datetime(2024, 1, 5, 9, 15, tzinfo=IST),
        datetime(2024, 1, 5, 15, 29, tzinfo=IST),
    ]
    monday = [
        datetime(2024, 1, 8, 9, 15, tzinfo=IST),
        datetime(2024, 1, 8, 15, 29, tzinfo=IST),
    ]
    times = friday + monday
    bars = {"INFY": _bars(times, step=0.5)}
    signals = {"INFY": _buy_hold([1, 0, 0, 0], times)}
    result = run_portfolio(
        bars,
        signals,
        config=_config(mode="long_term", holding_period_bars=None),
    )

    assert len(result.trades) == 1
    trade = result.trades[0]
    assert trade.entry_time.date() == friday[-1].date()
    assert trade.exit_time.date() == monday[-1].date()
    assert trade.reason == "end_of_test"
    assert trade.entry_time.date() < trade.exit_time.date()


def test_allocation_policies_differ_deterministically() -> None:
    times = _intraday_times(4)
    bars = {
        "AAA": _bars(times),
        "BBB": _bars(times, step=0.2),
    }
    signals = {symbol: _buy_hold([1, 0, 0, 0], times) for symbol in bars}
    confidence = {
        "AAA": pd.Series([0.9, 0.9, 0.9, 0.9], index=pd.DatetimeIndex(times)),
        "BBB": pd.Series([0.1, 0.1, 0.1, 0.1], index=pd.DatetimeIndex(times)),
    }
    result = run_portfolio(
        bars,
        signals,
        confidence=confidence,
        config=_config(allocation="confidence", max_positions=2),
    )
    qty = {trade.symbol: trade.qty for trade in result.trades}
    assert qty["AAA"] > qty["BBB"]
    assert qty["AAA"] + qty["BBB"] <= 100


def test_unaffordable_orders_are_rejected() -> None:
    times = _intraday_times(4)
    bars = {"COSTLY": _bars(times, price=50_000.0)}
    signals = {"COSTLY": _buy_hold([1, 0, 0, 0], times)}
    result = run_portfolio(bars, signals, config=_config())

    assert result.trades == []
    assert "unaffordable_orders:1" in result.meta["limitations"]
    assert all(row["value"] >= 0.0 for row in result.cash)


def test_same_inputs_produce_identical_result() -> None:
    times = _intraday_times(8)
    symbols = ["AAA", "BBB", "CCC"]
    bars = {symbol: _bars(times, step=0.1) for symbol in symbols}
    pattern = [1, 0, -1, 0, 1, 0, -1, 0]
    signals = {symbol: _buy_hold(pattern, times) for symbol in symbols}
    first = run_portfolio(bars, signals, config=_config(max_positions=3))
    second = run_portfolio(bars, signals, config=_config(max_positions=3))
    assert first.to_json() == second.to_json()


def test_schema_rejects_missing_keys() -> None:
    import pytest

    with pytest.raises(Exception):
        validate_portfolio_result_schema({"status": "ok"})
