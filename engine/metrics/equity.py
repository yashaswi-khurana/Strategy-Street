"""Equity curve construction, returns, exposure, and turnover helpers."""

from __future__ import annotations

from collections.abc import Sequence
from decimal import Decimal

import numpy as np
import numpy.typing as npt
import pandas as pd

from .types import Trade


def build_equity_curve(
    trades: Sequence[Trade],
    initial_capital: Decimal,
) -> pd.Series:
    """Build a realized equity curve Series indexed by trade exit_time."""
    if not trades:
        return pd.Series([float(initial_capital)], dtype=np.float64)

    running = initial_capital
    values: list[float] = []
    index: list[pd.Timestamp] = []
    for t in trades:
        running += t.net_pnl
        values.append(float(running))
        index.append(pd.Timestamp(t.exit_time))

    return pd.Series(values, index=pd.DatetimeIndex(index), dtype=np.float64)


def compute_returns(equity: pd.Series) -> npt.NDArray[np.float64]:
    """Compute finite simple percentage returns from an equity Series."""
    if len(equity) < 2:
        return np.empty(0, dtype=np.float64)
    vals = equity.to_numpy(dtype=np.float64)
    prev = vals[:-1]
    curr = vals[1:]
    with np.errstate(divide="ignore", invalid="ignore"):
        rets = np.where(prev != 0.0, (curr - prev) / prev, np.nan)
    finite = rets[np.isfinite(rets)]
    return np.asarray(finite, dtype=np.float64)


def compute_exposure_pct(
    trades: Sequence[Trade],
    total_bars: int | None,
) -> float | None:
    """Compute percentage of bars spent in an open position."""
    if total_bars is None or total_bars <= 0:
        return None
    if not trades:
        return 0.0
    held = sum(max(0, t.holding_bars) for t in trades)
    return min(100.0, (held / float(total_bars)) * 100.0)


def compute_turnover(trades: Sequence[Trade]) -> Decimal:
    """Compute total traded turnover (entry + exit notional) across all trades."""
    total = Decimal("0.00")
    for t in trades:
        qty_dec = Decimal(t.qty)
        total += (t.entry_price + t.exit_price) * qty_dec
    return total
