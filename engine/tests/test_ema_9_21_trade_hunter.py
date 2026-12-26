"""Tests for the 9/21 EMA Trade Hunter pullback strategy."""

from __future__ import annotations

import importlib.util
from pathlib import Path
from typing import Any

import numpy as np
import pandas as pd
import pytest

from backtest import BacktestConfig, run_engine
from backtest.event_driven import HistoryView, ReadOnlyBar
from sandbox import validate_source
from sdk import execute_strategy

EXAMPLE = Path(__file__).parents[1] / "examples" / "ema_9_21_trade_hunter.py"


def _load_strategy(**overrides: object) -> Any:
    spec = importlib.util.spec_from_file_location("ema_9_21_trade_hunter", EXAMPLE)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module.UserStrategy(**overrides)


def _frame(prior_peak: float = 94.2) -> pd.DataFrame:
    """Six 15m sessions; day 6 (bars 125-149) holds one engineered long setup.

    Prior sessions drift up to ``prior_peak`` then ease back. Day 6 sweeps a
    confirmed sell-side liquidity pivot at bar 16, crosses 9/21 EMA upward at
    bar 18, locks the pullback line at bar 19, retests the 9 EMA on bars
    20-21, then breaks out on strong volume at bar 22.
    """
    days, per = 6, 25
    n = days * per
    d0 = 5 * per
    dts = pd.bdate_range("2026-01-05", periods=days)
    times = pd.date_range("2026-01-05 09:15", periods=per, freq="15min").time
    stamps = pd.DatetimeIndex(
        [
            pd.Timestamp(f"{day.date()} {t.strftime('%H:%M')}")
            for day in dts
            for t in times
        ]
    ).tz_localize("Asia/Kolkata")
    x = np.arange(n, dtype=float)
    close = np.empty(n)
    close[:110] = np.linspace(84, prior_peak, 110) + 0.3 * np.sin(x[:110] / 5.0)
    close[110:125] = np.linspace(prior_peak, 93.8, 15) + 0.2 * np.sin(
        x[110:125] / 3.0
    )
    open_ = np.r_[close[0], close[:-1]]
    high = np.maximum(open_, close) + 0.35
    low = np.minimum(open_, close) - 0.35
    volume = np.full(n, 1000.0)

    closes = (
        np.array(
            [
                97.6, 97.2, 97.0, 97.3, 97.5, 97.7, 97.1, 96.6, 96.1, 95.7,
                95.0, 95.6, 96.0, 96.4, 96.6, 96.8, 97.0, 98.0, 98.9, 98.4,
                98.9, 98.75, 98.8, 99.15, 99.3,
            ],
            dtype=float,
        )
        - 3.6
    )
    opens = np.r_[closes[0] - 0.1, closes[:-1]]
    h6 = np.maximum(opens, closes) + 0.3
    l6 = np.minimum(opens, closes) - 0.3
    l6[10] = float(closes[10]) - 1.4
    h6[16] = max(opens[16], closes[16]) + 0.2
    l6[16] = l6[10] - 0.45
    closes[17] = closes[18] - 0.9
    opens[17] = closes[17] - 0.6
    h6[17] = max(opens[17], closes[17]) + 0.15
    l6[17] = min(opens[17], closes[17]) - 0.25
    opens[18] = closes[17] + 0.05
    h6[18] = closes[18] + 0.05
    l6[18] = opens[18]
    opens[19] = closes[18] - 0.1
    h6[19] = closes[18]
    l6[19] = closes[19] - 0.25
    for k in (20, 21):
        h6[k] = max(opens[k], closes[k]) + 0.05
    l6[20] = 94.65
    l6[21] = 94.6
    opens[22] = closes[21] - 0.05
    closes[22] = closes[21] + 0.38
    h6[22] = closes[22] + 0.1
    l6[22] = opens[22]
    opens[23] = closes[22] - 0.05
    closes[23] = closes[22] + 0.15
    h6[23] = closes[23] + 0.08
    l6[23] = opens[23]
    opens[24] = closes[23] - 0.05
    closes[24] = closes[23] + 0.2
    h6[24] = closes[24] + 0.08
    l6[24] = opens[24]
    volume[d0 + 22] = 4500.0
    volume[d0 + 16] = 2600.0

    o = open_.copy()
    h = high.copy()
    lo = low.copy()
    c = close.copy()
    o[d0 : d0 + per] = opens
    h[d0 : d0 + per] = h6
    lo[d0 : d0 + per] = l6
    c[d0 : d0 + per] = closes
    h = np.maximum(h, np.maximum(o, c))
    lo = np.minimum(lo, np.minimum(o, c))
    return pd.DataFrame(
        {
            "bucket_time": stamps,
            "open": o,
            "high": h,
            "low": lo,
            "close": c,
            "volume": volume,
            "oi": 0,
        }
    )


def test_source_passes_sandbox_validator() -> None:
    result = validate_source(EXAMPLE.read_text(encoding="utf-8"))
    assert result.valid, [d.message for d in result.diagnostics]


def test_default_setup_fires_with_all_intraday_gates() -> None:
    out = execute_strategy(_load_strategy(), _frame())
    triggers = np.where(out["signal"].to_numpy() == 1)[0]
    assert triggers.tolist() == [147]
    assert out["range_active"].isin((0.0, 1.0)).all()
    assert out["pb_level"].notna().any()
    assert np.isfinite(out["vwap"].dropna().to_numpy()).all()
    assert "stop_level" not in out.columns
    assert "target_level" not in out.columns


def test_prior_liquidity_blocks_entry_into_red_zone() -> None:
    out = execute_strategy(_load_strategy(), _frame(prior_peak=95.2))
    assert (out["signal"] == 0).all()


@pytest.mark.parametrize(
    "overrides",
    [
        {"min_volume_ratio": 100.0},
        {"min_body_ratio": 0.99},
        {"max_wick_ratio": 0.0},
        {"max_extension_atr": 0.1},
        {"origin_lookback": 1},
        {"pullback_ema_tol_atr": -1.0},
    ],
)
def test_quality_gates_block_entries(overrides: dict[str, object]) -> None:
    out = execute_strategy(_load_strategy(**overrides), _frame())
    assert (out["signal"] == 0).all()


def test_higher_timeframe_order_block_path_validates() -> None:
    out = execute_strategy(_load_strategy(ob_tf="1h"), _frame())
    assert out["signal"].isin((-1, 0, 1)).all()
    assert out["pb_level"].notna().any()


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
