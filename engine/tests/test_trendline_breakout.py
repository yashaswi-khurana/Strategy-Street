"""Tests for the engine-compatible trendline breakout strategy example."""

from __future__ import annotations

import importlib.util
from pathlib import Path

import numpy as np
import pandas as pd

from backtest import BacktestConfig, run_engine
from backtest.event_driven import HistoryView, ReadOnlyBar
from sandbox import validate_source
from sdk import execute_strategy

EXAMPLE = Path(__file__).parents[1] / "examples" / "trendline_breakout.py"


def _load_strategy():
    spec = importlib.util.spec_from_file_location("trendline", EXAMPLE)
    module = importlib.util.module_from_spec(spec)
    assert spec.loader is not None
    spec.loader.exec_module(module)
    return module.UserStrategy()


def _frame() -> pd.DataFrame:
    n = 240
    t = pd.date_range("2026-01-05 09:15", periods=n, freq="min", tz="Asia/Kolkata")
    # Smooth up-trend followed by a down-trend so both directions trade.
    close = np.concatenate(
        [
            np.linspace(100.0, 130.0, 120) + np.sin(np.arange(120) / 3.0) * 0.4,
            np.linspace(130.0, 100.0, 120) + np.sin(np.arange(120) / 3.0) * 0.4,
        ]
    )
    return pd.DataFrame(
        {
            "bucket_time": t,
            "open": close,
            "high": close + 0.3,
            "low": close - 0.3,
            "close": close,
            "volume": 1000,
            "oi": 0,
        }
    )


def test_source_passes_sandbox_validator() -> None:
    result = validate_source(EXAMPLE.read_text(encoding="utf-8"))
    assert result.valid, [d.message for d in result.diagnostics]


def test_vectorized_and_bar_by_bar_signals_match() -> None:
    df = _frame()
    strat = _load_strategy()
    out = execute_strategy(strat, df)

    assert (out["signal"] == 1).any()
    assert (out["signal"] == -1).any()
    assert out["trendline"].notna().any()
    assert np.isfinite(out["trend_slope_atr"].dropna().to_numpy()).all()

    event_strat = _load_strategy()
    event_strat.on_start()
    warmup = event_strat.warmup_bars
    max_window = warmup + 500
    for i in range(len(df)):
        if i < warmup:
            assert int(out["signal"].iat[i]) == 0
            continue
        hist = HistoryView.from_dataframe(
            df.iloc[max(0, i - max_window) : i]
        )
        bar = ReadOnlyBar.from_series(df.iloc[i])
        got = int(event_strat.on_bar(bar, hist))
        assert got == int(out["signal"].iat[i]), f"bar {i}"
    event_strat.on_stop()


def test_both_engines_run() -> None:
    df = _frame()
    cfg = BacktestConfig(timeframe="1m")
    for engine in ("default", "bar-by-bar"):
        result = run_engine(engine, df, _load_strategy(), cfg)
        assert result.status == "ok"
        assert result.meta["engine"] == engine
        assert len(result.trades) > 0
