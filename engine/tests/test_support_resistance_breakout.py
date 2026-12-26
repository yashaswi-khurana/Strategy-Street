"""Tests for the previous-day support/resistance narrow-range breakout strategy."""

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

EXAMPLE = Path(__file__).parents[1] / "examples" / "support_resistance_breakout.py"
IST = "Asia/Kolkata"


def _load_strategy(**overrides: object) -> Any:
    spec = importlib.util.spec_from_file_location("sr_breakout", EXAMPLE)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module.UserStrategy(**overrides)


def _bars(
    days: list[tuple[str, list[tuple[float, float, float, float]]]],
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
    return pd.DataFrame(
        {
            "bucket_time": pd.DatetimeIndex(stamps),
            "open": np.array(opens, dtype=float),
            "high": np.array(highs, dtype=float),
            "low": np.array(lows, dtype=float),
            "close": np.array(closes, dtype=float),
            "volume": np.full(len(stamps), 1000.0),
            "oi": np.zeros(len(stamps), dtype=np.int64),
        }
    )


def _frame() -> pd.DataFrame:
    return _bars(
        [
            # Day A: prev-day levels 100.80 / 100.00 (0.8% range, narrow).
            (
                "2026-01-05",
                [(100.4, 100.8, 100.0, 100.4)] * 4,
            ),
            # Day B: first close 101.20 breaks Day A resistance -> BUY.
            (
                "2026-01-06",
                [
                    (101.0, 101.2, 101.0, 101.2),
                    (101.15, 101.2, 101.0, 101.15),
                    (101.1, 101.2, 101.0, 101.1),
                    (101.1, 101.2, 101.0, 101.1),
                ],
            ),
            # Day C: first close 100.80 breaks Day B support 101.00 -> SELL.
            (
                "2026-01-07",
                [
                    (101.05, 101.1, 100.7, 100.8),
                    (100.8, 101.1, 100.7, 100.8),
                    (100.8, 101.1, 100.7, 100.8),
                    (100.8, 101.1, 100.7, 100.8),
                ],
            ),
            # Day D: first close 101.20 breaks Day C resistance 101.10 -> BUY.
            (
                "2026-01-08",
                [
                    (100.9, 101.2, 100.85, 101.2),
                    (101.15, 101.2, 100.9, 101.15),
                    (101.1, 101.2, 100.9, 101.1),
                    (101.1, 101.2, 100.9, 101.1),
                ],
            ),
        ]
    )


def test_source_passes_sandbox_validator() -> None:
    result = validate_source(EXAMPLE.read_text(encoding="utf-8"))
    assert result.valid, [d.message for d in result.diagnostics]


def test_breakouts_use_previous_day_levels_and_narrow_range() -> None:
    out = execute_strategy(_load_strategy(), _frame())
    signals = out["signal"].to_numpy(dtype=np.int64)

    expected = np.zeros(len(out), dtype=np.int64)
    expected[4] = 1  # Day B breaks above Day A high
    expected[8] = -1  # Day C breaks below Day B low
    expected[12] = 1  # Day D breaks above Day C high
    assert np.array_equal(signals, expected), signals.tolist()

    assert out["prev_day_high"].iloc[:4].isna().all()
    assert out["prev_day_low"].iloc[:4].isna().all()
    assert out["prev_day_high"].iloc[4] == pytest.approx(100.8)
    assert out["prev_day_low"].iloc[4] == pytest.approx(100.0)
    assert out["prev_day_high"].iloc[8] == pytest.approx(101.2)
    assert out["prev_day_low"].iloc[8] == pytest.approx(101.0)
    assert out["day_range_pct"].iloc[4] == pytest.approx(0.8)


def test_wide_previous_day_range_blocks_breakout_until_parameter_raised() -> None:
    df = _bars(
        [
            (
                "2026-01-05",
                [
                    (101.0, 102.0, 100.0, 101.0),
                    (101.0, 102.0, 100.0, 101.0),
                ],
            ),
            (
                "2026-01-06",
                [
                    (102.0, 103.0, 101.5, 103.0),
                    (102.5, 103.0, 102.0, 102.5),
                ],
            ),
        ]
    )
    blocked = execute_strategy(_load_strategy(), df)
    assert (blocked["signal"] == 0).all()
    assert blocked["day_range_pct"].iloc[2] == pytest.approx(2.0)

    enabled = execute_strategy(_load_strategy(max_range_pct=3.0), df)
    assert int(enabled["signal"].iloc[2]) == 1
    assert int(enabled["signal"].iloc[3]) == 0


def test_range_threshold_is_strictly_less_than_max_range_pct() -> None:
    df = _bars(
        [
            (
                "2026-01-05",
                [
                    (100.5, 101.0, 100.0, 100.5),
                    (100.5, 101.0, 100.0, 100.5),
                ],
            ),
            (
                "2026-01-06",
                [
                    (101.0, 101.5, 100.8, 101.2),
                    (101.2, 101.5, 101.0, 101.2),
                ],
            ),
        ]
    )
    # Exactly 1.0% range is not < 1.0%.
    assert (execute_strategy(_load_strategy(), df)["signal"] == 0).all()
    assert int(
        execute_strategy(_load_strategy(max_range_pct=1.01), df)["signal"].iloc[2]
    ) == 1


def test_vectorized_and_bar_by_bar_signals_match() -> None:
    df = _frame()
    vectorized = execute_strategy(_load_strategy(), df)["signal"].to_numpy(
        dtype=np.int64
    )
    event_strategy = _load_strategy()
    event_strategy.on_start()
    try:
        for i in range(len(df)):
            history = HistoryView.from_dataframe(df.iloc[max(0, i - 2) : i])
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


def test_intraday_both_engines_allow_short_breakdown() -> None:
    df = _frame()
    cfg = BacktestConfig(
        timeframe="15m",
        intraday=True,
        allow_short=True,
    )
    for engine_name in ("default", "bar-by-bar"):
        result = run_engine(engine_name, df, _load_strategy(), cfg)
        assert result.status == "ok"
        assert result.meta["engine"] == engine_name
        assert len(result.trades) > 0
        assert any(trade.side == "SELL" for trade in result.trades)


def test_invalid_max_range_pct_rejected() -> None:
    with pytest.raises(ValueError):
        _load_strategy(max_range_pct=0)


def test_investment_mode_does_not_short_from_flat() -> None:
    df = _bars(
        [
            (
                "2026-01-05",
                [(100.4, 100.8, 100.0, 100.4)] * 4,
            ),
            (
                "2026-01-06",
                [(100.2, 100.4, 99.4, 99.5)] * 4,
            ),
        ]
    )
    intraday = execute_strategy(_load_strategy(), df)["signal"].to_numpy(
        dtype=np.int64
    )
    assert int(intraday[4]) == -1

    investment = execute_strategy(
        _load_strategy(product="investment"), df
    )["signal"].to_numpy(dtype=np.int64)
    assert int(investment[4]) == 0
