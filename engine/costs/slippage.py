"""Composable, tick-aware slippage models in Decimal."""

from __future__ import annotations

from dataclasses import dataclass
from decimal import ROUND_HALF_UP, Decimal

from .india import Side


class SlippageModel:
    """Base class for composable deterministic slippage models."""

    def delta(self, ref_price: Decimal, tick_size: Decimal) -> Decimal:
        """Return non-negative adverse price adjustment before tick rounding."""
        raise NotImplementedError

    def __add__(self, other: SlippageModel) -> CompositeSlippage:
        parts: list[SlippageModel] = []
        for item in (self, other):
            if isinstance(item, CompositeSlippage):
                parts.extend(item.models)
            else:
                parts.append(item)
        return CompositeSlippage(tuple(parts))


@dataclass(frozen=True, slots=True)
class CompositeSlippage(SlippageModel):
    """Additive composition of multiple slippage models."""

    models: tuple[SlippageModel, ...]

    def delta(self, ref_price: Decimal, tick_size: Decimal) -> Decimal:
        total = Decimal("0")
        for m in self.models:
            total += m.delta(ref_price, tick_size)
        return total


@dataclass(frozen=True, slots=True)
class FixedTicksSlippage(SlippageModel):
    """Fixed number of ticks of adverse slippage."""

    ticks: int

    def __post_init__(self) -> None:
        if isinstance(self.ticks, bool) or not isinstance(self.ticks, int):
            raise TypeError("ticks must be int")
        if self.ticks < 0:
            raise ValueError(f"ticks must be non-negative, got {self.ticks}")

    def delta(self, ref_price: Decimal, tick_size: Decimal) -> Decimal:
        return Decimal(self.ticks) * tick_size


@dataclass(frozen=True, slots=True)
class PercentSlippage(SlippageModel):
    """Percentage-of-price adverse slippage (e.g. Decimal('0.0005') for 5 bps)."""

    rate: Decimal

    def __post_init__(self) -> None:
        if not isinstance(self.rate, Decimal):
            raise TypeError("rate must be Decimal")
        if self.rate < 0:
            raise ValueError(f"rate must be non-negative, got {self.rate}")

    def delta(self, ref_price: Decimal, tick_size: Decimal) -> Decimal:
        return ref_price * self.rate


@dataclass(frozen=True, slots=True)
class VolumeParticipationSlippage(SlippageModel):
    """Participation-linked slippage model carrying cap_pct and linear impact."""

    cap_pct: Decimal
    impact_pct: Decimal = Decimal("0")

    def __post_init__(self) -> None:
        if not isinstance(self.cap_pct, Decimal) or not isinstance(
            self.impact_pct, Decimal
        ):
            raise TypeError("cap_pct and impact_pct must be Decimal")
        if self.cap_pct < 0 or self.cap_pct > Decimal("1"):
            raise ValueError(f"cap_pct must be in [0, 1], got {self.cap_pct}")
        if self.impact_pct < 0:
            raise ValueError(f"impact_pct must be non-negative, got {self.impact_pct}")

    def delta(self, ref_price: Decimal, tick_size: Decimal) -> Decimal:
        return ref_price * self.impact_pct


def fixed_ticks(n: int) -> FixedTicksSlippage:
    """Construct a fixed-ticks slippage model."""
    return FixedTicksSlippage(ticks=n)


def percent(p: Decimal) -> PercentSlippage:
    """Construct a percentage slippage model."""
    return PercentSlippage(rate=p)


def volume_participation(
    cap_pct: Decimal, impact_pct: Decimal = Decimal("0")
) -> VolumeParticipationSlippage:
    """Construct a volume-participation slippage model."""
    return VolumeParticipationSlippage(cap_pct=cap_pct, impact_pct=impact_pct)


def round_to_tick(price: Decimal, tick_size: Decimal) -> Decimal:
    """Round a Decimal price to the nearest valid tick increment."""
    if not isinstance(price, Decimal) or not isinstance(tick_size, Decimal):
        raise TypeError("price and tick_size must be Decimal")
    if tick_size <= 0:
        raise ValueError(f"tick_size must be positive, got {tick_size}")
    ticks = (price / tick_size).quantize(Decimal("1"), rounding=ROUND_HALF_UP)
    return (ticks * tick_size).quantize(tick_size)


def _round_adverse(
    price: Decimal, tick_size: Decimal, side: Side
) -> Decimal:
    """Round to a tick in the adverse direction (BUY up, SELL down)."""
    ticks = price / tick_size
    if side is Side.BUY:
        ticks = ticks.to_integral_value(rounding="ROUND_CEILING")
    else:
        ticks = ticks.to_integral_value(rounding="ROUND_FLOOR")
    return (ticks * tick_size).quantize(tick_size)


def fill_price(
    side: Side | str,
    ref_price: Decimal,
    tick_size: Decimal,
    model: SlippageModel,
) -> Decimal:
    """Compute tick-aligned adverse fill price (BUY pays up, SELL receives less)."""
    if not isinstance(ref_price, Decimal) or not isinstance(tick_size, Decimal):
        raise TypeError("ref_price and tick_size must be Decimal")
    if ref_price <= 0:
        raise ValueError(f"ref_price must be positive, got {ref_price}")
    if tick_size <= 0:
        raise ValueError(f"tick_size must be positive, got {tick_size}")

    resolved_side = Side(side)
    adj = model.delta(ref_price=ref_price, tick_size=tick_size)
    if adj < 0:
        raise ValueError(f"Slippage delta must be non-negative, got {adj}")

    raw_price = ref_price + adj if resolved_side is Side.BUY else ref_price - adj
    if raw_price <= 0:
        raise ValueError(f"Adverse fill price became non-positive: {raw_price}")
    return _round_adverse(raw_price, tick_size, resolved_side)
