"""Tests for SS-017 Quantitative Metrics Engine (10 golden scenarios + properties)."""

from __future__ import annotations

import json
import math
from datetime import datetime, timedelta, timezone
from decimal import Decimal

import numpy as np
import pandas as pd
import pytest

from metrics import (
    TIMEFRAME_BARS_PER_YEAR,
    Trade,
    bars_per_year_for,
    compute,
    compute_sharpe,
    compute_sortino,
    validate_metrics_schema,
)

IST = timezone(timedelta(hours=5, minutes=30))


def _make_trade(
    idx: int,
    net_pnl: str,
    *,
    day_offset: int | None = None,
    holding_bars: int = 5,
    qty: int = 10,
) -> Trade:
    d = idx if day_offset is None else day_offset
    entry_dt = datetime(2024, 1, 1, 9, 15, tzinfo=IST) + timedelta(days=d)
    exit_dt = entry_dt + timedelta(minutes=holding_bars)
    net = Decimal(net_pnl)
    return Trade(
        entry_time=entry_dt,
        exit_time=exit_dt,
        side="BUY",
        qty=qty,
        entry_price=Decimal("100.00"),
        exit_price=Decimal("101.00"),
        gross_pnl=net + Decimal("1.00"),
        charges=Decimal("1.00"),
        net_pnl=net,
        holding_bars=holding_bars,
        is_win=net > 0,
    )


def _eq(vals: list[float], start_day: int = 0) -> pd.Series:
    idx = pd.DatetimeIndex(
        [
            datetime(2024, 1, 1, 15, 30, tzinfo=IST) + timedelta(days=start_day + i)
            for i in range(len(vals))
        ]
    )
    return pd.Series(vals, index=idx, dtype=np.float64)


def test_fixture_01_spec_motivating_9_wins_1_big_loss() -> None:
    trades = [_make_trade(i, "10.00") for i in range(9)] + [_make_trade(9, "-500.00")]
    eq = _eq([100000.0 + 10 * i for i in range(10)] + [99590.0])
    m = compute(trades, eq, bars_per_year="1d", rf=0.0)
    d = m.to_dict()
    validate_metrics_schema(d)

    assert m.total_trades == 10
    assert m.wins == 9
    assert m.losses == 1
    assert d["win_rate_pct"] == 90.0
    assert d["net_pnl"] == -410.0
    assert d["profit_factor"] == 0.18
    assert d["expectancy"] == -41.0
    assert m.expectancy is not None and m.expectancy < 0


def test_fixture_02_zero_trades_returns_none_ratios_and_flag() -> None:
    eq = _eq([100000.0, 100000.0])
    m = compute([], eq, bars_per_year="1m")
    d = m.to_dict()
    validate_metrics_schema(d)

    assert m.total_trades == 0
    assert m.flags == ["no_trades"]
    assert m.ann_factor == 375 * 252
    for key in (
        "win_rate_pct",
        "profit_factor",
        "sharpe",
        "sortino",
        "calmar",
        "cagr",
        "max_drawdown_pct",
    ):
        assert d[key] is None


def test_fixture_03_zero_losses_returns_null_pf_and_flag() -> None:
    trades = [_make_trade(i, "50.00") for i in range(4)]
    eq = _eq([100000.0, 100050.0, 100100.0, 100150.0, 100200.0])
    m = compute(trades, eq, bars_per_year="1d")
    d = m.to_dict()
    validate_metrics_schema(d)

    assert m.profit_factor is None
    assert d["profit_factor"] is None
    assert "no_losses" in m.flags


def test_fixture_04_monotonically_rising_equity_zero_drawdown() -> None:
    trades = [_make_trade(i, "100.00") for i in range(5)]
    eq = _eq([1000.0, 1100.0, 1210.0, 1331.0, 1464.1])
    m = compute(trades, eq, bars_per_year="1d")
    d = m.to_dict()
    validate_metrics_schema(d)

    assert d["max_drawdown_pct"] == 0.0
    assert d["max_drawdown_duration_days"] == 0
    raw_json = json.dumps(d, allow_nan=False)
    assert "NaN" not in raw_json and "Infinity" not in raw_json


def test_fixture_05_constant_equity_sharpe_zero_with_flag() -> None:
    trades = [_make_trade(0, "0.00")]
    eq = _eq([100000.0, 100000.0, 100000.0, 100000.0])
    m = compute(trades, eq, bars_per_year="1d")
    d = m.to_dict()
    validate_metrics_schema(d)

    assert d["sharpe"] == 0.0
    assert "constant_equity" in m.flags


def test_fixture_06_insufficient_equity_points_sharpe_none() -> None:
    trades = [_make_trade(0, "25.00")]
    eq = _eq([100000.0, 100025.0])  # only 1 return point (< 2)
    m = compute(trades, eq, bars_per_year="1d")
    d = m.to_dict()
    validate_metrics_schema(d)

    assert d["sharpe"] is None
    assert "insufficient_equity_points" in m.flags


def test_fixture_07_sharpe_matches_hand_computed_to_1e9() -> None:
    # Returns: [0.01, -0.01, 0.02, 0.00], ann=252, rf=0.0
    rets = np.array([0.01, -0.01, 0.02, 0.00], dtype=np.float64)
    mean_r = float(np.mean(rets))  # 0.005
    std_r = float(np.std(rets, ddof=1))
    expected_sharpe = (mean_r / std_r) * math.sqrt(252.0)

    sharpe, flags = compute_sharpe(rets, ann_factor=252, rf=0.0)
    assert flags == []
    assert sharpe is not None
    assert abs(sharpe - expected_sharpe) < 1e-9

    # Also test through compute()
    eq_vals = [100.0]
    for r in rets:
        eq_vals.append(eq_vals[-1] * (1.0 + r))
    trades = [_make_trade(i, "10.00") for i in range(4)]
    m = compute(trades, _eq(eq_vals), bars_per_year=252, rf=0.0)
    assert m.sharpe is not None
    assert abs(m.sharpe - expected_sharpe) < 1e-9


def test_fixture_08_drawdown_duration_calendar_days() -> None:
    trades = [_make_trade(0, "-100.00"), _make_trade(10, "200.00")]
    # Peak on day 0 (1000), drops on day 2 (800), recovers on day 10 (1100)
    idx = pd.DatetimeIndex(
        [
            datetime(2024, 1, 1, 15, 30, tzinfo=IST),
            datetime(2024, 1, 3, 15, 30, tzinfo=IST),
            datetime(2024, 1, 11, 15, 30, tzinfo=IST),
        ]
    )
    eq = pd.Series([1000.0, 800.0, 1100.0], index=idx, dtype=np.float64)
    m = compute(trades, eq, bars_per_year="1d")
    validate_metrics_schema(m.to_dict())

    assert m.max_drawdown_pct == pytest.approx(20.0, abs=1e-6)
    assert m.max_drawdown_duration_days == 10


def test_fixture_09_all_losses_zero_profit_factor() -> None:
    trades = [_make_trade(i, "-25.00") for i in range(3)]
    eq = _eq([1000.0, 975.0, 950.0, 925.0])
    m = compute(trades, eq, bars_per_year="1d")
    d = m.to_dict()
    validate_metrics_schema(d)

    assert m.wins == 0
    assert m.losses == 3
    assert d["win_rate_pct"] == 0.0
    assert d["profit_factor"] == 0.0


def test_fixture_10_timeframe_annualisation_metadata() -> None:
    assert bars_per_year_for("1s") == 22500 * 252
    assert bars_per_year_for("1m") == 375 * 252
    assert bars_per_year_for("3m") == 31500
    assert bars_per_year_for("10m") == 38 * 252
    assert bars_per_year_for("30m") == 13 * 252
    assert bars_per_year_for("3h") == 3 * 252
    assert bars_per_year_for("1d") == 252
    assert bars_per_year_for("15d") == 24
    assert bars_per_year_for("1mo") == 12
    assert bars_per_year_for("6mo") == 2
    assert bars_per_year_for("1y") == 1
    assert set(TIMEFRAME_BARS_PER_YEAR) == {
        "1s",
        "1m",
        "3m",
        "5m",
        "10m",
        "15m",
        "30m",
        "1h",
        "3h",
        "1d",
        "15d",
        "1mo",
        "6mo",
        "1y",
    }
    assert TIMEFRAME_BARS_PER_YEAR["1m"] == 94500

    trades = [_make_trade(0, "10.00"), _make_trade(1, "-5.00")]
    eq = _eq([1000.0, 1010.0, 1005.0])
    m = compute(trades, eq, bars_per_year="1m")
    assert m.ann_factor == 375 * 252
    assert m.to_dict()["ann_factor"] == 375 * 252


def test_cross_validate_sharpe_and_sortino_independent() -> None:
    rng = np.random.default_rng(123)
    rets = rng.normal(loc=0.0005, scale=0.01, size=252).astype(np.float64)
    ann = 252
    rf = 0.05

    # Independent reference implementation
    mar = rf / ann
    excess = [float(r) - mar for r in rets]
    mean_ex = sum(excess) / len(excess)
    var_ex = sum((x - mean_ex) ** 2 for x in excess) / (len(excess) - 1)
    ref_sharpe = (mean_ex / math.sqrt(var_ex)) * math.sqrt(ann)

    downside_sq = [min(0.0, x) ** 2 for x in excess]
    ref_downside = math.sqrt(sum(downside_sq) / len(excess))
    ref_sortino = (mean_ex / ref_downside) * math.sqrt(ann)

    got_sharpe, _ = compute_sharpe(rets, ann_factor=ann, rf=rf)
    got_sortino = compute_sortino(rets, ann_factor=ann, rf=rf)

    assert got_sharpe is not None and abs(got_sharpe - ref_sharpe) < 1e-6
    assert got_sortino is not None and abs(got_sortino - ref_sortino) < 1e-6


def test_property_bounds_and_no_nans() -> None:
    rng = np.random.default_rng(7)
    for trial in range(10):
        pnls = rng.normal(loc=5.0, scale=40.0, size=12)
        trades = [_make_trade(i, f"{p:.2f}") for i, p in enumerate(pnls)]
        eq_vals = [100000.0]
        for t in trades:
            eq_vals.append(eq_vals[-1] + float(t.net_pnl))
        m = compute(trades, _eq(eq_vals), bars_per_year="1d")
        d = m.to_dict()
        validate_metrics_schema(d)
        assert d["max_drawdown_pct"] is not None and d["max_drawdown_pct"] >= 0.0
        assert d["win_rate_pct"] is not None and 0.0 <= d["win_rate_pct"] <= 100.0
        if d["profit_factor"] is not None:
            assert d["profit_factor"] >= 0.0
        json.dumps(d, allow_nan=False)
