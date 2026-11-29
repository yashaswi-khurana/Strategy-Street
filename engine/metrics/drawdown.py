"""Drawdown depth and calendar-day duration calculations."""

from __future__ import annotations

from dataclasses import dataclass

import numpy as np
import pandas as pd


@dataclass(frozen=True, slots=True)
class DrawdownStats:
    """Maximum percentage drawdown and longest peak-to-recovery duration."""

    max_drawdown_pct: float
    max_drawdown_duration_days: int


def compute_drawdown(equity: pd.Series) -> DrawdownStats:
    """Compute max drawdown (%) and peak-to-recovery duration (calendar days)."""
    if len(equity) < 2:
        return DrawdownStats(max_drawdown_pct=0.0, max_drawdown_duration_days=0)

    vals = equity.to_numpy(dtype=np.float64)
    peaks = np.maximum.accumulate(vals)
    with np.errstate(divide="ignore", invalid="ignore"):
        dd_pct = np.where(peaks > 0.0, (peaks - vals) / peaks * 100.0, 0.0)
    dd_pct = np.where(np.isfinite(dd_pct), dd_pct, 0.0)
    max_dd = max(0.0, float(np.max(dd_pct)))

    if max_dd == 0.0 or not isinstance(equity.index, pd.DatetimeIndex):
        return DrawdownStats(max_drawdown_pct=max_dd, max_drawdown_duration_days=0)

    max_days = 0
    in_dd = False
    peak_ts = equity.index[0]
    for i, ts in enumerate(equity.index):
        if vals[i] >= peaks[i]:
            if in_dd:
                days = int((ts - peak_ts).total_seconds() // 86400)
                if days > max_days:
                    max_days = days
                in_dd = False
            peak_ts = ts
        else:
            in_dd = True

    if in_dd:
        days = int((equity.index[-1] - peak_ts).total_seconds() // 86400)
        if days > max_days:
            max_days = days

    return DrawdownStats(
        max_drawdown_pct=max_dd,
        max_drawdown_duration_days=max(0, max_days),
    )
