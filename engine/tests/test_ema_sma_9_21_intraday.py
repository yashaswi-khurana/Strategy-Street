"""Tests for the researched EMA(9) + EMA(21) intraday strategy example."""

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

EXAMPLE = Path(__file__).parents[1] / "examples" / "ema_sma_9_21_intraday.py"


def _load_strategy(**overrides: object) -> Any:
    spec = importlib.util.spec_from_file_location("ema_sma_intraday", EXAMPLE)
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
    # Two-cycle swing around a rising base: both directions can qualify.
    close = 100.0 + 18.0 * np.sin(x / 45.0) + 5.0 * np.sin(x / 11.0) + 0.02 * x
    open_ = np.r_[close[0], close[:-1]]
    return pd.DataFrame(
        {
            "bucket_time": stamps,
            "open": open_,
            "high": np.maximum(open_, close) + 0.6,
            "low": np.minimum(open_, close) - 0.6,
            "close": close,
            "volume": 1000.0 + 3.0 * x,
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
    assert out["vwap"].notna().any()
    assert out["sentiment_score"].dropna().between(-6.0, 6.0).all()
    assert np.isfinite(out["atr"].dropna().to_numpy()).all()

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


def test_weak_sentiment_blocks_entries() -> None:
    out = execute_strategy(_load_strategy(min_sentiment_score=7), _frame())
    assert (out["signal"] == 0).all()


def test_both_engines_run_intraday() -> None:
    df = _frame()
    cfg = BacktestConfig(
        timeframe="15m",
        intraday=True,
        allow_short=True,
    )
    for engine in ("default", "bar-by-bar"):
        result = run_engine(engine, df, _load_strategy(), cfg)
        assert result.status == "ok"
        assert result.meta["engine"] == engine
        assert len(result.trades) > 0


def test_strategy_leaves_risk_reward_to_engine() -> None:
    strat = _load_strategy()
    assert "atr_stop" not in strat.params
    assert "atr_target" not in strat.params
    out = execute_strategy(strat, _frame())
    assert "stop_level" not in out.columns
    assert "target_level" not in out.columns
