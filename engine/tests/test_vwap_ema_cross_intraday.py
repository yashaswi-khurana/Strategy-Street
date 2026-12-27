"""Tests for the filtered VWAP/EMA crossover intraday strategy."""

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

EXAMPLE = Path(__file__).parents[1] / "examples" / "vwap_ema_cross_intraday.py"
IST = "Asia/Kolkata"

SMALL_PARAMS: dict[str, object] = {
    "ema_period": 3,
    "rsi_period": 2,
    "atr_period": 2,
    "atr_ema_period": 2,
    "atr_max_ratio": 2.0,
    "warmup_bars": 6,
}


def _load_strategy(**overrides: object) -> Any:
    spec = importlib.util.spec_from_file_location("vwap_ema_cross", EXAMPLE)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module.UserStrategy(**{**SMALL_PARAMS, **overrides})


def _seed_closes(seed: int = 136) -> np.ndarray:
    rng = np.random.default_rng(seed)
    return 100 + np.cumsum(rng.normal(0, 0.8, 30))


def _frame(closes: np.ndarray, days: list[str] | None = None) -> pd.DataFrame:
    dates = days or ["2026-01-05"]
    stamps: list[pd.Timestamp] = []
    values: list[float] = []
    per_day = len(closes) // len(dates)
    for idx, date in enumerate(dates):
        start = pd.Timestamp(f"{date} 09:15", tz=IST)
        for k, close in enumerate(closes[idx * per_day : (idx + 1) * per_day]):
            stamps.append(start + timedelta(minutes=15 * k))
            values.append(float(close))
    arr = np.asarray(values, dtype=float)
    return pd.DataFrame(
        {
            "bucket_time": pd.DatetimeIndex(stamps),
            "open": arr,
            "high": arr + 0.5,
            "low": arr - 0.5,
            "close": arr,
            "volume": np.full(len(arr), 1000.0),
            "oi": np.zeros(len(arr), dtype=np.int64),
        }
    )


def _two_day_frame(closes: np.ndarray) -> pd.DataFrame:
    return _frame(
        np.concatenate([closes, closes]), ["2026-01-05", "2026-01-06"]
    )


def test_source_passes_sandbox_validator() -> None:
    result = validate_source(EXAMPLE.read_text(encoding="utf-8"))
    assert result.valid, [d.message for d in result.diagnostics]


def test_buys_on_vwap_ema_cross_up_and_sells_on_cross_down() -> None:
    closes = _seed_closes()
    out = execute_strategy(_load_strategy(), _frame(closes))
    signals = out["signal"].to_numpy(dtype=np.int64)

    expected = np.zeros(len(out), dtype=np.int64)
    # 18: VWAP crosses above EMA, RSI rising, ATR low -> BUY.
    # 28: VWAP crosses below EMA, RSI falling, ATR low -> SELL (flip short).
    expected[[18, 28]] = [1, -1]
    assert np.array_equal(signals, expected), signals.tolist()

    # The EMA is seeded with the mean of the first ema_period closes.
    assert out["ema"].iloc[2] == pytest.approx(closes[:3].mean())
    assert out["vwap"].iloc[17] <= out["ema"].iloc[17]
    assert out["vwap"].iloc[18] > out["ema"].iloc[18]


def test_rsi_direction_filter_blocks_crosses() -> None:
    out = execute_strategy(_load_strategy(), _frame(_seed_closes()))

    # Bar 19 crosses VWAP below EMA but RSI is rising -> no SELL.
    assert out["vwap"].iloc[18] >= out["ema"].iloc[18]
    assert out["vwap"].iloc[19] < out["ema"].iloc[19]
    assert out["rsi"].iloc[19] > out["rsi"].iloc[18]
    assert int(out["signal"].iloc[19]) == 0

    # Bar 20 crosses VWAP above EMA but RSI is falling -> no BUY.
    assert out["vwap"].iloc[19] <= out["ema"].iloc[19]
    assert out["vwap"].iloc[20] > out["ema"].iloc[20]
    assert out["rsi"].iloc[20] < out["rsi"].iloc[19]
    assert int(out["signal"].iloc[20]) == 0

    # Bar 29 crosses VWAP above EMA but RSI is falling -> no BUY.
    assert out["vwap"].iloc[28] <= out["ema"].iloc[28]
    assert out["vwap"].iloc[29] > out["ema"].iloc[29]
    assert out["rsi"].iloc[29] < out["rsi"].iloc[28]
    assert int(out["signal"].iloc[29]) == 0


def test_atr_filter_blocks_high_volatility_crosses() -> None:
    closes = _seed_closes()
    out = execute_strategy(
        _load_strategy(atr_max_ratio=0.96), _frame(closes)
    )
    signals = out["signal"].to_numpy(dtype=np.int64)

    # Bar 28's cross is filtered out: ATR above 0.96 x ATR EMA.
    assert out["atr"].iloc[28] > out["atr_ema"].iloc[28] * 0.96
    expected = np.zeros(len(out), dtype=np.int64)
    expected[18] = 1
    assert np.array_equal(signals, expected), signals.tolist()

    blocked = execute_strategy(
        _load_strategy(atr_max_ratio=0.5), _frame(closes)
    )
    assert (blocked["signal"] == 0).all()


def test_investment_mode_never_shorts_from_flat() -> None:
    closes = _seed_closes(2388)
    intraday = execute_strategy(_load_strategy(), _frame(closes))
    signals = intraday["signal"].to_numpy(dtype=np.int64)
    expected = np.zeros(len(signals), dtype=np.int64)
    expected[[8, 29]] = [-1, 1]
    assert np.array_equal(signals, expected), signals.tolist()

    investment = execute_strategy(
        _load_strategy(product="investment"), _frame(closes)
    )
    inv = investment["signal"].to_numpy(dtype=np.int64)
    expected_inv = np.zeros(len(inv), dtype=np.int64)
    expected_inv[29] = 1
    assert np.array_equal(inv, expected_inv), inv.tolist()


def test_investment_mode_keeps_position_across_days() -> None:
    closes = _seed_closes()[:19]
    df = _two_day_frame(closes)

    investment = execute_strategy(_load_strategy(product="investment"), df)
    inv = investment["signal"].to_numpy(dtype=np.int64)
    expected_inv = np.zeros(len(inv), dtype=np.int64)
    # Day 1 ends long; no reset -> day 2's up-cross does not buy again.
    expected_inv[18] = 1
    assert np.array_equal(inv, expected_inv), inv.tolist()

    intraday = execute_strategy(_load_strategy(), df)
    intr = intraday["signal"].to_numpy(dtype=np.int64)
    expected_intr = np.zeros(len(intr), dtype=np.int64)
    expected_intr[[18, 37]] = [1, 1]
    assert np.array_equal(intr, expected_intr), intr.tolist()


def test_daily_state_reset_and_day_boundary_crosses() -> None:
    out = execute_strategy(_load_strategy(), _two_day_frame(_seed_closes()))
    signals = out["signal"].to_numpy(dtype=np.int64)

    expected = np.zeros(len(out), dtype=np.int64)
    expected[[18, 28, 48, 58]] = [1, -1, 1, -1]
    assert np.array_equal(signals, expected), signals.tolist()
    # The first bar of day 2 is not a cross against day 1's VWAP.
    assert int(signals[30]) == 0


def test_vectorized_and_bar_by_bar_signals_match() -> None:
    df = _two_day_frame(_seed_closes())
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
    df = _frame(_seed_closes())
    baseline = execute_strategy(_load_strategy(), df)["signal"].to_numpy(
        dtype=np.int64
    )
    mutated = df.copy()
    mutated.loc[15:, ["open", "high", "low", "close"]] *= 1.5
    changed = execute_strategy(_load_strategy(), mutated)["signal"].to_numpy(
        dtype=np.int64
    )
    assert np.array_equal(baseline[:15], changed[:15])


def test_intraday_engines_run_and_square_off_every_session() -> None:
    df = _two_day_frame(_seed_closes())
    cfg = BacktestConfig(timeframe="15m", intraday=True, allow_short=True)
    for engine_name in ("default", "bar-by-bar"):
        result = run_engine(engine_name, df, _load_strategy(), cfg)
        assert result.status == "ok"
        assert result.meta["engine"] == engine_name
        assert len(result.trades) > 0
        for trade in result.trades:
            assert trade.entry_time.date() == trade.exit_time.date()


def test_invalid_atr_ratio_rejected() -> None:
    with pytest.raises(ValueError):
        _load_strategy(atr_max_ratio=0)
