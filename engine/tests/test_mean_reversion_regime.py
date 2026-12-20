"""Tests for the regime-gated mean reversion strategy."""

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

EXAMPLE = Path(__file__).parents[1] / "examples" / "mean_reversion_regime.py"


def _load_strategy(**overrides: object) -> Any:
    spec = importlib.util.spec_from_file_location("mean_reversion_regime", EXAMPLE)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module.UserStrategy(**overrides)


def _frame(freq: str = "15min", bars_per_day: int = 25) -> pd.DataFrame:
    days = pd.bdate_range("2026-01-05", periods=20)
    times = pd.date_range(
        "2026-01-05 09:15", periods=bars_per_day, freq=freq
    ).time
    stamps = pd.DatetimeIndex(
        [
            pd.Timestamp(f"{day.date()} {t.strftime('%H:%M')}")
            for day in days
            for t in times
        ]
    ).tz_localize("Asia/Kolkata")
    n = len(stamps)
    rng = np.random.default_rng(7)
    eps = rng.normal(0.0, 0.35, n)
    close = np.empty(n, dtype=float)
    close[0] = 100.0
    for i in range(1, n):
        close[i] = 100.0 + 0.2 * (close[i - 1] - 100.0) + eps[i]
    open_ = np.r_[close[0], close[:-1]]
    return pd.DataFrame(
        {
            "bucket_time": stamps,
            "open": open_,
            "high": np.maximum(open_, close) + 0.1,
            "low": np.minimum(open_, close) - 0.1,
            "close": close,
            "volume": 1000.0,
            "oi": 0,
        }
    )


def test_source_passes_sandbox_validator() -> None:
    result = validate_source(EXAMPLE.read_text(encoding="utf-8"))
    assert result.valid, [d.message for d in result.diagnostics]


def test_range_entries_and_exits_are_produced() -> None:
    out = execute_strategy(_load_strategy(), _frame())
    assert (out["regime"] == 2.0).any()
    assert (out["signal"] == 1).any()
    assert (out["signal"] == -1).any()
    # Entries must only happen in the RANGE regime.
    buys = out[out["signal"] == 1]
    assert (buys["regime"] == 2.0).all()
    assert out["stop_level"].notna().any()


def test_disabled_outside_range_regime() -> None:
    out = execute_strategy(
        _load_strategy(trend_adx=1.0, range_adx=0.0), _frame()
    )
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


def test_higher_timeframe_resampling_runs() -> None:
    df = _frame(freq="5min", bars_per_day=75)
    out = execute_strategy(_load_strategy(regime_tf="15m"), df)
    assert len(out) == len(df)
    assert out["regime"].notna().any()
    assert out["signal"].isin((-1, 0, 1)).all()


def test_both_engines_run_investment_mode() -> None:
    df = _frame()
    cfg = BacktestConfig(timeframe="15m", intraday=False, allow_short=False)
    for engine in ("default", "bar-by-bar"):
        result = run_engine(engine, df, _load_strategy(), cfg)
        assert result.status == "ok"
        assert result.meta["engine"] == engine
        assert len(result.trades) > 0
