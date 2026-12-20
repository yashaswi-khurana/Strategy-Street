"""Tests for the filtered Zippo Ecloud 8/13 strategy."""

from __future__ import annotations

import importlib.util
from pathlib import Path
from typing import Any

import numpy as np
import pandas as pd

from backtest import BacktestConfig, run_engine
from backtest.event_driven import HistoryView, ReadOnlyBar
from sandbox import validate_source
from sdk import execute_strategy

EXAMPLE = Path(__file__).parents[1] / "examples" / "zippo_ecloud_filtered.py"


def _load_strategy(**overrides: object) -> Any:
    spec = importlib.util.spec_from_file_location("zippo_filtered", EXAMPLE)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module.UserStrategy(**overrides)


def _frame() -> pd.DataFrame:
    days = pd.bdate_range("2026-01-05", periods=20)
    times = pd.date_range("2026-01-05 09:15", periods=25, freq="15min").time
    stamps = pd.DatetimeIndex(
        [
            pd.Timestamp(f"{day.date()} {t.strftime('%H:%M')}")
            for day in days
            for t in times
        ]
    ).tz_localize("Asia/Kolkata")
    n = len(stamps)
    x = np.arange(n, dtype=float)
    base = np.where(x < 250.0, 100.0 + 0.12 * x, 130.0 - 0.12 * (x - 250.0))
    close = base + 3.0 * np.sin(x / 6.0) + 1.5 * np.sin(x / 2.7)
    open_ = np.r_[close[0], close[:-1]]
    volume = np.where(np.arange(n) % 2 == 0, 3000.0, 500.0)
    return pd.DataFrame(
        {
            "bucket_time": stamps,
            "open": open_,
            "high": np.maximum(open_, close) + 0.4,
            "low": np.minimum(open_, close) - 0.4,
            "close": close,
            "volume": volume,
            "oi": 0,
        }
    )


def test_source_passes_sandbox_validator() -> None:
    result = validate_source(EXAMPLE.read_text(encoding="utf-8"))
    assert result.valid, [d.message for d in result.diagnostics]


def test_filtered_signals_and_sentiment_score() -> None:
    out = execute_strategy(_load_strategy(), _frame())
    assert (out["signal"] == 1).any()
    assert (out["signal"] == -1).any()
    assert out["sentiment_score"].dropna().between(-6.0, 6.0).all()
    buys = out[out["signal"] == 1]
    sells = out[out["signal"] == -1]
    assert (buys["sentiment_score"] >= 4.0).all()
    assert (sells["sentiment_score"] <= -4.0).all()
    assert out["stop_level"].notna().any()


def test_high_sentiment_threshold_blocks_entries() -> None:
    out = execute_strategy(_load_strategy(min_sentiment_score=7), _frame())
    assert (out["signal"] == 0).all()


def test_vectorized_and_bar_by_bar_signals_match() -> None:
    df = _frame()
    out = execute_strategy(_load_strategy(), df)

    event_strat = _load_strategy()
    event_strat.on_start()
    warmup = event_strat.warmup_bars
    max_window = warmup + 500
    vectorized = out["signal"].to_numpy(dtype=np.int64)
    for i in range(len(df)):
        if i < warmup:
            assert int(vectorized[i]) == 0
            continue
        hist = HistoryView.from_dataframe(df.iloc[max(0, i - max_window) : i])
        bar = ReadOnlyBar.from_series(df.iloc[i])
        got = int(event_strat.on_bar(bar, hist))
        assert got == int(vectorized[i]), f"bar {i}"
    event_strat.on_stop()


def test_both_engines_run() -> None:
    df = _frame()
    for config in (
        BacktestConfig(timeframe="15m", intraday=False, allow_short=False),
        BacktestConfig(timeframe="15m", intraday=True, allow_short=True),
    ):
        for engine in ("default", "bar-by-bar"):
            result = run_engine(engine, df, _load_strategy(), config)
            assert result.status == "ok"
            assert result.meta["engine"] == engine
            assert len(result.trades) > 0
