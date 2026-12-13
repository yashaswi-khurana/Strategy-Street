"""Conversion checks for the ORB Range Breakout strategy example."""

from __future__ import annotations

import importlib.util
from pathlib import Path

import numpy as np
import pandas as pd

from sandbox import validate_source
from sdk import execute_strategy

EXAMPLE = Path(__file__).parents[1] / "examples" / "orb_range_breakout.py"


def _load_strategy():
    spec = importlib.util.spec_from_file_location("orb", EXAMPLE)
    module = importlib.util.module_from_spec(spec)
    assert spec.loader is not None
    spec.loader.exec_module(module)
    return module.UserStrategy()


def _frame() -> pd.DataFrame:
    timestamps = []
    closes = []
    for day in range(1, 4):
        start = pd.Timestamp(f"2026-01-0{day} 09:15", tz="Asia/Kolkata")
        timestamps += [start + pd.Timedelta(minutes=15 * i) for i in range(26)]
        if day == 1:
            closes += list(99.5 + 0.4 * np.arange(26))  # breaks above the OR
        elif day == 2:
            closes += list(120.0 - 0.5 * np.arange(26))  # breaks below the OR
        else:
            closes += [115.0] * 26
    close = np.array(closes)
    index = pd.DatetimeIndex(timestamps)
    return pd.DataFrame(
        {
            "bucket_time": index,
            "open": close,
            "high": close + 0.5,
            "low": close - 0.5,
            "close": close,
            "volume": 1000,
            "oi": 0,
        }
    )


def test_source_passes_sandbox_validator() -> None:
    result = validate_source(EXAMPLE.read_text(encoding="utf-8"))
    assert result.valid, [d.message for d in result.diagnostics]


def test_signals_first_breakout_per_day_and_targets() -> None:
    strategy = _load_strategy()
    out = execute_strategy(strategy, _frame())

    assert int((out["signal"] == 1).sum()) == 1  # day 1 bull breakout
    assert int((out["signal"] == -1).sum()) == 1  # day 2 bear breakout

    days = out["bucket_time"].dt.date
    day_one = days.iloc[0]
    formed_day_one = out[days == day_one].dropna(subset=["orb_high"])
    assert not formed_day_one.empty
    assert float(formed_day_one["orb_high"].iloc[0]) == out.loc[days == day_one, "high"].iloc[0]

    long_targets = out["orb_t1_long"].dropna()
    assert not long_targets.empty
    orb_high = float(out.loc[long_targets.index[0], "orb_high"])
    orb_low = float(out.loc[long_targets.index[0], "orb_low"])
    assert np.isclose(float(long_targets.iloc[0]), orb_high + (orb_high - orb_low))

    assert out["orb_range_atr"].notna().any()
    assert set(out["orb_quality"].dropna().unique()) <= {-1.0, 0.0, 1.0}
