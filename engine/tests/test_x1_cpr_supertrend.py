"""Conversion checks for the X-1 CPR/SuperTrend strategy example."""

from __future__ import annotations

import importlib.util
from pathlib import Path

import numpy as np
import pandas as pd

from sandbox import validate_source
from sdk import execute_strategy

EXAMPLE = Path(__file__).parents[1] / "examples" / "x1_cpr_supertrend.py"


def _load_strategy():
    spec = importlib.util.spec_from_file_location("x1_cpr", EXAMPLE)
    module = importlib.util.module_from_spec(spec)
    assert spec.loader is not None
    spec.loader.exec_module(module)
    return module.UserStrategy()


def test_source_passes_sandbox_validator() -> None:
    result = validate_source(EXAMPLE.read_text(encoding="utf-8"))
    assert result.valid, [d.message for d in result.diagnostics]


def test_emits_supertrend_cross_signals_and_causal_overlays() -> None:
    timestamps = []
    for day in range(1, 4):
        start = pd.Timestamp(f"2026-01-0{day} 09:15", tz="Asia/Kolkata")
        timestamps += [start + pd.Timedelta(minutes=15 * i) for i in range(26)]
    index = pd.DatetimeIndex(timestamps)
    close = 100 + 8 * np.sin(np.arange(len(index)) / 6.0)
    frame = pd.DataFrame(
        {
            "bucket_time": index,
            "open": close,
            "high": close + 0.6,
            "low": close - 0.6,
            "close": close,
            "volume": 1000,
            "oi": 0,
        }
    )

    strategy = _load_strategy()
    out = execute_strategy(strategy, frame)

    assert int((out["signal"] == 1).sum()) > 0
    assert int((out["signal"] == -1).sum()) > 0
    for column in strategy.plot_overlays:
        assert out[column].notna().any(), column

    first_day = index[0].date()
    second_day = index[26].date()
    day_pp = df_day_pivot(out, first_day, second_day)
    assert np.isnan(day_pp[0])  # no previous session on day one
    assert np.isfinite(day_pp[1])  # day two uses the completed first session
    assert out["dev_pp"].notna().all()  # developing CPR is causal from bar one

    # Volume profile: demand level below supply level, both inside the window.
    demand_level = float(out["sd_demand_level"].iloc[0])
    supply_level = float(out["sd_supply_level"].iloc[0])
    assert np.isfinite(demand_level) and np.isfinite(supply_level)
    assert float(out["low"].min()) <= demand_level <= supply_level
    assert supply_level <= float(out["high"].max())
    equilibrium = float(out["sd_equilibrium"].iloc[0])
    assert demand_level <= equilibrium <= supply_level


def df_day_pivot(out: pd.DataFrame, first_day, second_day) -> tuple[float, float]:
    days = out["bucket_time"].dt.date
    return (
        float(out.loc[days == first_day, "day_pp"].iloc[0]),
        float(out.loc[days == second_day, "day_pp"].iloc[0]),
    )
