"""Tests for the intraday VWAP crossover strategy example."""

from __future__ import annotations

import importlib.util
from datetime import timedelta
from pathlib import Path
from typing import Any

import numpy as np
import pandas as pd
import pytest

from backtest import BacktestConfig, run_engine
from backtest.event_driven import HistoryView, ReadOnlyBar
from sandbox import validate_source
from sdk import execute_strategy

EXAMPLE = Path(__file__).parents[1] / "examples" / "vwap_crossover_intraday.py"
IST = "Asia/Kolkata"


def _load_strategy(**overrides: object) -> Any:
    spec = importlib.util.spec_from_file_location("vwap_crossover", EXAMPLE)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module.UserStrategy(**overrides)


def _bars(
    days: list[tuple[str, list[tuple[float, float, float, float]]]],
    volumes: list[float] | None = None,
) -> pd.DataFrame:
    """Build 15m bars: each day is (YYYY-MM-DD, [(o,h,l,c), ...])."""
    stamps: list[pd.Timestamp] = []
    opens: list[float] = []
    highs: list[float] = []
    lows: list[float] = []
    closes: list[float] = []
    for date, rows in days:
        day_open = pd.Timestamp(f"{date} 09:15", tz=IST)
        for idx, (op, high, low, close) in enumerate(rows):
            stamps.append(day_open + timedelta(minutes=15 * idx))
            opens.append(op)
            highs.append(high)
            lows.append(low)
            closes.append(close)
    n = len(stamps)
    return pd.DataFrame(
        {
            "bucket_time": pd.DatetimeIndex(stamps),
            "open": np.array(opens, dtype=float),
            "high": np.array(highs, dtype=float),
            "low": np.array(lows, dtype=float),
            "close": np.array(closes, dtype=float),
            "volume": np.array(
                volumes if volumes is not None else [1000.0] * n, dtype=float
            ),
            "oi": np.zeros(n, dtype=np.int64),
        }
    )


def _frame() -> pd.DataFrame:
    """Two short sessions of flat bars so VWAP is a running mean of closes.

    Day 1 VWAP (cumulative mean): 100, 101, 102, 100.5, 99.2, 99.0, 99.5714, 99.75
    Day 2 VWAP (resets):          110, 111, 110,   108.75, 108.2
    """
    day_a = [100.0, 102.0, 104.0, 96.0, 94.0, 98.0, 103.0, 101.0]
    day_b = [110.0, 112.0, 108.0, 105.0, 106.0]
    return _bars(
        [
            ("2026-01-05", [(c, c, c, c) for c in day_a]),
            ("2026-01-06", [(c, c, c, c) for c in day_b]),
        ]
    )


def test_source_passes_sandbox_validator() -> None:
    result = validate_source(EXAMPLE.read_text(encoding="utf-8"))
    assert result.valid, [d.message for d in result.diagnostics]


def test_buys_above_vwap_sells_below_and_resets_each_session() -> None:
    out = execute_strategy(_load_strategy(), _frame())
    signals = out["signal"].to_numpy(dtype=np.int64)

    expected = np.zeros(len(out), dtype=np.int64)
    expected[[1, 6, 9]] = 1   # close above session VWAP
    expected[[3, 10]] = -1    # close below session VWAP
    assert np.array_equal(signals, expected), signals.tolist()


def test_vwap_is_volume_weighted_typical_price_anchored_per_session() -> None:
    df = _bars(
        [
            ("2026-01-05", [(12.0, 14.0, 8.0, 12.0), (16.0, 18.0, 12.0, 16.0)]),
            ("2026-01-06", [(20.0, 22.0, 18.0, 20.0)]),
        ],
        volumes=[100.0, 300.0, 500.0],
    )
    out = execute_strategy(_load_strategy(), df)
    tp0 = (14.0 + 8.0 + 12.0) / 3.0
    tp1 = (18.0 + 12.0 + 16.0) / 3.0
    assert out["vwap"].iloc[0] == pytest.approx(tp0)
    assert out["vwap"].iloc[1] == pytest.approx(
        (tp0 * 100.0 + tp1 * 300.0) / 400.0
    )
    # New session: the next day's VWAP does not carry yesterday's volume.
    assert out["vwap"].iloc[2] == pytest.approx((22.0 + 18.0 + 20.0) / 3.0)


def test_zero_volume_bars_hold_and_do_not_break_later_vwap() -> None:
    df = _bars(
        [
            (
                "2026-01-05",
                [
                    (100.0, 100.0, 100.0, 100.0),
                    (105.0, 105.0, 105.0, 105.0),
                    (101.0, 102.0, 100.0, 101.0),
                    (105.0, 105.0, 105.0, 105.0),
                ],
            )
        ],
        volumes=[0.0, 0.0, 100.0, 100.0],
    )
    out = execute_strategy(_load_strategy(), df)
    assert out["vwap"].iloc[:2].isna().all()
    assert (out["signal"].iloc[:3] == 0).all()
    assert out["vwap"].iloc[2] == pytest.approx(101.0)
    assert out["vwap"].iloc[3] == pytest.approx(103.0)
    assert int(out["signal"].iloc[3]) == 1


def test_vectorized_and_bar_by_bar_signals_match() -> None:
    df = _frame()
    vectorized = execute_strategy(_load_strategy(), df)["signal"].to_numpy(
        dtype=np.int64
    )
    event_strategy = _load_strategy()
    event_strategy.on_start()
    try:
        for i in range(len(df)):
            history = HistoryView.from_dataframe(df.iloc[max(0, i - 500) : i])
            bar = ReadOnlyBar.from_series(df.iloc[i])
            got = int(event_strategy.on_bar(bar, history))
            assert got == int(vectorized[i]), f"bar {i}"
    finally:
        event_strategy.on_stop()


def test_future_bars_do_not_change_earlier_signals() -> None:
    df = _frame()
    baseline = execute_strategy(_load_strategy(), df)["signal"].to_numpy(
        dtype=np.int64
    )
    mutated = df.copy()
    mutated.loc[8:, ["open", "high", "low", "close"]] *= 5.0
    changed = execute_strategy(_load_strategy(), mutated)["signal"].to_numpy(
        dtype=np.int64
    )
    assert np.array_equal(baseline[:8], changed[:8])


def test_intraday_engines_run_and_square_off_every_session() -> None:
    df = _frame()
    cfg = BacktestConfig(timeframe="15m", intraday=True, allow_short=True)
    for engine_name in ("default", "bar-by-bar"):
        result = run_engine(engine_name, df, _load_strategy(), cfg)
        assert result.status == "ok"
        assert result.meta["engine"] == engine_name
        assert len(result.trades) > 0
        for trade in result.trades:
            assert trade.entry_time.date() == trade.exit_time.date()


def test_investment_mode_never_shorts_and_keeps_state_overnight() -> None:
    df = _frame()
    out = execute_strategy(_load_strategy(product="investment"), df)
    signals = out["signal"].to_numpy(dtype=np.int64)

    expected = np.zeros(len(out), dtype=np.int64)
    expected[[1, 6]] = 1
    expected[[3, 10]] = -1
    assert np.array_equal(signals, expected), signals.tolist()
