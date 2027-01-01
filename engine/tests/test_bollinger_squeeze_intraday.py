"""Tests for the Bollinger Band squeeze breakout intraday strategy example."""

from __future__ import annotations

import importlib.util
from datetime import timedelta
from pathlib import Path
from typing import Any

import numpy as np
import pandas as pd

from backtest import BacktestConfig, run_engine
from backtest.event_driven import HistoryView, ReadOnlyBar
from sandbox import validate_source
from sdk import execute_strategy

EXAMPLE = Path(__file__).parents[1] / "examples" / "bollinger_squeeze_intraday.py"
IST = "Asia/Kolkata"
SMALL_PARAMS = {
    "bb_period": 5,
    "squeeze_lookback": 10,
    "warmup_bars": 14,
}


def _load_strategy(**overrides: object) -> Any:
    spec = importlib.util.spec_from_file_location("bollinger_squeeze", EXAMPLE)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module.UserStrategy(**overrides)


def _frame(
    closes: list[float],
    highs: list[float] | None = None,
    lows: list[float] | None = None,
    day_bars: int = 25,
) -> pd.DataFrame:
    n = len(closes)
    days = pd.bdate_range("2026-01-05", periods=(n + day_bars - 1) // day_bars)
    stamps = []
    for i in range(n):
        day = days[i // day_bars]
        offset = timedelta(minutes=15 * (i % day_bars))
        stamps.append(
            pd.Timestamp(f"{day.date()} 09:15", tz=IST) + offset
        )
    close = np.asarray(closes, dtype=float)
    high = (
        close + 0.05 if highs is None else np.asarray(highs, dtype=float)
    )
    low = close - 0.05 if lows is None else np.asarray(lows, dtype=float)
    return pd.DataFrame(
        {
            "bucket_time": pd.DatetimeIndex(stamps),
            "open": close,
            "high": high,
            "low": low,
            "close": close,
            "volume": np.full(n, 1000.0),
            "oi": np.zeros(n, dtype=np.int64),
        }
    )


def _breakout_frame(days: int = 8) -> pd.DataFrame:
    """Eight 15m sessions: tight flat ranges then up/down squeeze releases."""
    stamps: list[pd.Timestamp] = []
    opens: list[float] = []
    highs: list[float] = []
    lows: list[float] = []
    closes: list[float] = []
    volumes: list[float] = []
    oi: list[int] = []
    sessions = pd.bdate_range("2026-01-05", periods=days)
    for session_idx, session in enumerate(sessions):
        direction = 1.0 if session_idx % 2 == 0 else -1.0
        start = pd.Timestamp(f"{session.date()} 09:15", tz=IST)
        for k in range(25):
            stamps.append(start + timedelta(minutes=15 * k))
            base = 100.0
            if k < 20:
                close = base
                high = base + 0.05
                low = base - 0.05
            elif k == 20:
                close = base + direction * 1.5
                high = close + 0.15
                low = close - 0.15
            elif k == 21:
                close = base + direction * 1.7
                high = close + (1.4 if direction > 0 else 0.15)
                low = close - (0.15 if direction > 0 else 1.4)
            else:
                close = base + direction * 1.7
                high = close + 0.1
                low = close - 0.1
            opens.append(closes[-1] if closes else close)
            highs.append(high)
            lows.append(low)
            closes.append(close)
            volumes.append(1000.0)
            oi.append(0)
    return pd.DataFrame(
        {
            "bucket_time": pd.DatetimeIndex(stamps),
            "open": np.asarray(opens, dtype=float),
            "high": np.asarray(highs, dtype=float),
            "low": np.asarray(lows, dtype=float),
            "close": np.asarray(closes, dtype=float),
            "volume": np.asarray(volumes, dtype=float),
            "oi": np.asarray(oi, dtype=np.int64),
        }
    )


def test_source_passes_sandbox_validator() -> None:
    result = validate_source(EXAMPLE.read_text(encoding="utf-8"))
    assert result.valid, [d.message for d in result.diagnostics]


def test_buys_on_basis_cross_up_and_band_widening_from_narrow() -> None:
    closes = [100.0] * 20 + [101.0]
    out = execute_strategy(
        _load_strategy(**SMALL_PARAMS),
        _frame(closes, highs=closes, lows=closes),
    )
    signals = out["signal"].to_numpy(dtype=np.int64)
    assert signals[:20].tolist() == [0] * 20
    assert int(signals[20]) == 1
    assert float(out["bb_width"].iloc[20]) > float(out["bb_width"].iloc[19])


def test_shorts_on_basis_cross_down_and_band_widening_from_narrow() -> None:
    closes = [100.0] * 20 + [99.0]
    out = execute_strategy(
        _load_strategy(**SMALL_PARAMS),
        _frame(closes, highs=closes, lows=closes),
    )
    signals = out["signal"].to_numpy(dtype=np.int64)
    assert signals[:20].tolist() == [0] * 20
    assert int(signals[20]) == -1


def test_no_entry_without_a_narrow_band() -> None:
    closes = [
        100.0, 102.0, 98.0, 103.0, 97.0, 104.0, 96.0, 105.0,
        95.0, 106.0, 94.0, 107.0, 93.0, 108.0, 92.0, 109.0,
        91.0, 110.0, 90.0, 111.0, 89.0,
    ]
    out = execute_strategy(_load_strategy(**SMALL_PARAMS), _frame(closes))
    assert (out["signal"] == 0).all()


def test_long_profit_books_when_high_touches_upper_band() -> None:
    closes = [100.0] * 20 + [101.0, 101.5]
    highs = [100.0] * 20 + [101.0, 102.0]
    out = execute_strategy(
        _load_strategy(**SMALL_PARAMS), _frame(closes, highs=highs)
    )
    signals = out["signal"].to_numpy(dtype=np.int64)
    assert int(signals[20]) == 1
    assert int(signals[21]) == -1
    assert float(out["high"].iloc[21]) >= float(out["bb_upper"].iloc[21])


def test_long_profit_books_when_close_returns_to_basis() -> None:
    closes = [100.0] * 20 + [101.0, 101.2, 100.0]
    out = execute_strategy(_load_strategy(**SMALL_PARAMS), _frame(closes))
    signals = out["signal"].to_numpy(dtype=np.int64)
    assert int(signals[20]) == 1
    assert int(signals[21]) == 0
    assert int(signals[22]) == -1
    assert float(out["close"].iloc[22]) <= float(out["bb_mid"].iloc[22])


def test_short_profit_books_when_low_touches_lower_band() -> None:
    closes = [100.0] * 20 + [99.0, 98.5]
    lows = [100.0] * 20 + [99.0, 97.0]
    out = execute_strategy(
        _load_strategy(**SMALL_PARAMS), _frame(closes, lows=lows)
    )
    signals = out["signal"].to_numpy(dtype=np.int64)
    assert int(signals[20]) == -1
    assert int(signals[21]) == 1
    assert float(out["low"].iloc[21]) <= float(out["bb_lower"].iloc[21])


def test_short_profit_books_when_close_returns_to_basis() -> None:
    closes = [100.0] * 20 + [99.0, 99.4, 100.0]
    out = execute_strategy(_load_strategy(**SMALL_PARAMS), _frame(closes))
    signals = out["signal"].to_numpy(dtype=np.int64)
    assert int(signals[20]) == -1
    assert int(signals[21]) == 0
    assert int(signals[22]) == 1
    assert float(out["close"].iloc[22]) >= float(out["bb_mid"].iloc[22])


def test_investment_mode_never_shorts_and_exits_flat() -> None:
    short_out = execute_strategy(
        _load_strategy(**SMALL_PARAMS, product="investment"),
        _frame([100.0] * 20 + [99.0], highs=[100.0] * 20 + [99.0],
               lows=[100.0] * 20 + [99.0]),
    )
    assert (short_out["signal"] == 0).all()

    long_out = execute_strategy(
        _load_strategy(**SMALL_PARAMS, product="investment"),
        _frame(
            [100.0] * 20 + [101.0, 101.5, 101.5],
            highs=[100.0] * 20 + [101.0, 102.0, 101.5],
        ),
    )
    signals = long_out["signal"].to_numpy(dtype=np.int64)
    assert int(signals[20]) == 1
    assert int(signals[21]) == -1
    assert int(signals[22]) == 0


def test_vectorized_and_bar_by_bar_signals_match() -> None:
    df = _breakout_frame()
    out = execute_strategy(_load_strategy(), df)
    signals = out["signal"].to_numpy(dtype=np.int64)
    assert (signals == 1).any()
    assert (signals == -1).any()
    assert np.isfinite(out["bb_width"].dropna().to_numpy()).all()
    assert (out["bb_width"].dropna() >= 0.0).all()

    event_strat = _load_strategy()
    event_strat.on_start()
    warmup = event_strat.warmup_bars
    max_window = warmup + 500
    assert (signals[:warmup] == 0).all()
    try:
        for i in range(len(df)):
            hist = HistoryView.from_dataframe(
                df.iloc[max(0, i - max_window) : i]
            )
            bar = ReadOnlyBar.from_series(df.iloc[i])
            got = int(event_strat.on_bar(bar, hist))
            assert got == int(signals[i]), f"bar {i}"
    finally:
        event_strat.on_stop()


def test_future_bars_do_not_change_earlier_signals() -> None:
    df = _breakout_frame()
    baseline = execute_strategy(_load_strategy(), df)["signal"].to_numpy(
        dtype=np.int64
    )
    mutated = df.copy()
    mutated.loc[mutated.index[100:], ["open", "high", "low", "close"]] *= 2.0
    changed = execute_strategy(_load_strategy(), mutated)["signal"].to_numpy(
        dtype=np.int64
    )
    assert np.array_equal(baseline[:100], changed[:100])


def test_both_engines_run_intraday_and_square_off_each_session() -> None:
    df = _breakout_frame()
    cfg = BacktestConfig(timeframe="15m", intraday=True, allow_short=True)
    for engine in ("default", "bar-by-bar"):
        result = run_engine(engine, df, _load_strategy(), cfg)
        assert result.status == "ok"
        assert result.meta["engine"] == engine
        assert len(result.trades) > 0
        for trade in result.trades:
            assert trade.entry_time.date() == trade.exit_time.date()
