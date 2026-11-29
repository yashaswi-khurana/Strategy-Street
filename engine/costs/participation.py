"""Deterministic volume participation caps for simulated fills."""

from __future__ import annotations

from decimal import ROUND_FLOOR, Decimal


def max_fillable(bar_volume: int, cap_pct: Decimal) -> int:
    """Return the deterministic integer maximum fillable quantity for a bar.

    Example: bar_volume=200, cap_pct=Decimal("0.10") -> 20.
    """
    if isinstance(bar_volume, bool) or not isinstance(bar_volume, int):
        raise TypeError(f"bar_volume must be int, got {type(bar_volume).__name__}")
    if bar_volume < 0:
        raise ValueError(f"bar_volume must be non-negative, got {bar_volume}")
    if not isinstance(cap_pct, Decimal):
        raise TypeError(f"cap_pct must be Decimal, got {type(cap_pct).__name__}")
    if cap_pct < 0 or cap_pct > Decimal("1"):
        raise ValueError(f"cap_pct must be in [0, 1], got {cap_pct}")

    raw = (Decimal(bar_volume) * cap_pct).to_integral_value(rounding=ROUND_FLOOR)
    return int(raw)


def apply_participation_cap(
    requested_qty: int,
    bar_volume: int,
    cap_pct: Decimal,
) -> int:
    """Cap requested order quantity by the bar's participation limit."""
    if isinstance(requested_qty, bool) or not isinstance(requested_qty, int):
        raise TypeError(
            f"requested_qty must be int, got {type(requested_qty).__name__}"
        )
    if requested_qty < 0:
        raise ValueError(f"requested_qty must be non-negative, got {requested_qty}")
    return min(requested_qty, max_fillable(bar_volume=bar_volume, cap_pct=cap_pct))
