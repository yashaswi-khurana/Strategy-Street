"""Risk metrics for strategy authors."""

from __future__ import annotations

import math


def stop_loss_pnl_ratio(
    entry_price: float,
    stop_loss_price: float,
    pnl: float,
    qty: float = 1.0,
) -> float:
    """Return P&L in units of the stop-loss risk (an R-multiple).

    Risk per unit is ``abs(entry_price - stop_loss_price)`` and the ratio is
    ``pnl / (risk_per_unit * qty)``. A result of ``2.0`` means the trade made
    twice what it risked before the stop. Long and short trades are handled the
    same way because the stop distance is absolute.

    Args:
        entry_price: Fill price of the position.
        stop_loss_price: Protective stop price.
        pnl: Trade profit/loss in currency units (negative for a loss).
        qty: Position size. Defaults to 1 (P&L per unit).

    Raises:
        ValueError: If an input is not finite, ``qty <= 0``, or the stop
            distance is zero.
    """
    inputs = (entry_price, stop_loss_price, pnl, qty)
    if not all(math.isfinite(float(value)) for value in inputs):
        raise ValueError("stop_loss_pnl_ratio inputs must be finite numbers")

    risk = abs(float(entry_price) - float(stop_loss_price)) * float(qty)
    if risk <= 0:
        raise ValueError(
            "stop_loss_pnl_ratio needs a non-zero stop distance and qty > 0"
        )
    return float(pnl) / risk
