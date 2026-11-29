"""Pure NumPy risk-adjusted return ratios (Sharpe, Sortino, CAGR, Calmar)."""

from __future__ import annotations

import numpy as np
import numpy.typing as npt
import pandas as pd


def compute_sharpe(
    returns: npt.NDArray[np.float64],
    ann_factor: int,
    rf: float = 0.0,
) -> tuple[float | None, list[str]]:
    """Compute annualized Sharpe: (mean(r) - rf/ann) / std(r, ddof=1) * sqrt(ann)."""
    if len(returns) < 2:
        return None, ["insufficient_equity_points"]

    per_bar_rf = rf / float(ann_factor)
    excess = returns - per_bar_rf
    std = float(np.std(excess, ddof=1))
    if not np.isfinite(std) or np.isclose(std, 0.0, atol=1e-15):
        return 0.0, ["constant_equity"]

    sharpe = float(np.mean(excess) / std * np.sqrt(float(ann_factor)))
    return sharpe, []


def compute_sortino(
    returns: npt.NDArray[np.float64],
    ann_factor: int,
    rf: float = 0.0,
) -> float | None:
    """Compute annualized Sortino ratio using downside semi-deviation below rf/ann."""
    if len(returns) < 2:
        return None

    target = rf / float(ann_factor)
    diff = returns - target
    downside = np.minimum(diff, 0.0)
    downside_dev = float(np.sqrt(np.mean(downside * downside)))
    if not np.isfinite(downside_dev) or np.isclose(downside_dev, 0.0, atol=1e-15):
        return None

    return float(np.mean(diff) / downside_dev * np.sqrt(float(ann_factor)))


def compute_cagr(equity: pd.Series) -> float | None:
    """Compute Compound Annual Growth Rate: (final / initial) ** (365 / days) - 1."""
    if len(equity) < 2:
        return None
    if not isinstance(equity.index, pd.DatetimeIndex):
        return None

    initial = float(equity.iloc[0])
    final = float(equity.iloc[-1])
    if initial <= 0.0 or final <= 0.0:
        return None

    days = (equity.index[-1] - equity.index[0]).total_seconds() / 86400.0
    if days <= 0.0:
        return None

    ratio = final / initial
    try:
        val = float(ratio ** (365.0 / days) - 1.0)
    except OverflowError:
        return None
    return val if np.isfinite(val) else None


def compute_calmar(
    cagr: float | None,
    max_drawdown_pct: float | None,
) -> float | None:
    """Compute Calmar ratio: (cagr * 100) / max_drawdown_pct."""
    if cagr is None or max_drawdown_pct is None or max_drawdown_pct <= 0.0:
        return None
    return float((cagr * 100.0) / max_drawdown_pct)
