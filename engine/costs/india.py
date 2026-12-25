"""Indian statutory brokerage, STT, exchange, SEBI, stamp duty, and GST engine."""

from __future__ import annotations

from dataclasses import dataclass, field
from datetime import date, datetime
from decimal import ROUND_HALF_UP, Decimal
from enum import Enum
from pathlib import Path
from typing import Any

import yaml

_PAISE = Decimal("0.01")
_ONE_CRORE = Decimal("10000000")
_DEFAULT_CONFIG_PATH = Path(__file__).with_name("config.yaml")


class Side(str, Enum):
    """Order execution side."""

    BUY = "BUY"
    SELL = "SELL"


class Segment(str, Enum):
    """Supported NSE segments (equity and F&O)."""

    EQUITY_INTRADAY = "equity_intraday"
    EQUITY_DELIVERY = "equity_delivery"
    FNO_FUTURES_INTRADAY = "fno_futures_intraday"
    FNO_OPTIONS_INTRADAY = "fno_options_intraday"


def money(value: Decimal) -> Decimal:
    """Round a Decimal monetary value to paise (0.01 INR) using ROUND_HALF_UP."""
    return value.quantize(_PAISE, rounding=ROUND_HALF_UP)


@dataclass(frozen=True, slots=True)
class SegmentRates:
    """Statutory and brokerage rate schedule for a single market segment."""

    brokerage_pct: Decimal
    brokerage_cap: Decimal
    stt_buy_pct: Decimal
    stt_sell_pct: Decimal
    exchange_txn_pct: Decimal
    sebi_per_crore: Decimal
    stamp_buy_pct: Decimal
    stamp_sell_pct: Decimal
    gst_pct: Decimal


@dataclass(frozen=True, slots=True)
class CostConfig:
    """Versioned, effective-dated Indian statutory cost configuration."""

    version: str
    effective_from: date
    currency: str
    segments: dict[Segment, SegmentRates]

    def for_segment(self, segment: Segment | str) -> SegmentRates:
        seg = Segment(segment)
        if seg not in self.segments:
            raise ValueError(f"Segment {seg.value!r} not configured in CostConfig")
        return self.segments[seg]


def _to_non_neg_decimal(raw: Any, field_name: str) -> Decimal:
    val = Decimal(str(raw))
    if val < 0:
        raise ValueError(f"Rate '{field_name}' must be non-negative, got {val}")
    return val


def load_cost_config(path: Path | str | None = None) -> CostConfig:
    """Load and validate a YAML CostConfig file."""
    cfg_path = Path(path) if path is not None else _DEFAULT_CONFIG_PATH
    data = yaml.safe_load(cfg_path.read_text(encoding="utf-8"))
    if not isinstance(data, dict):
        raise ValueError(f"Invalid cost config format in {cfg_path}")

    version = str(data["version"])
    effective_from = date.fromisoformat(str(data["effective_from"]))
    currency = str(data.get("currency", "INR"))

    raw_segments = data.get("segments")
    if not isinstance(raw_segments, dict) or not raw_segments:
        raise ValueError("CostConfig must define at least one segment")

    segments: dict[Segment, SegmentRates] = {}
    for seg_key, seg_val in raw_segments.items():
        seg = Segment(seg_key)
        segments[seg] = SegmentRates(
            brokerage_pct=_to_non_neg_decimal(
                seg_val["brokerage_pct"], "brokerage_pct"
            ),
            brokerage_cap=_to_non_neg_decimal(
                seg_val["brokerage_cap"], "brokerage_cap"
            ),
            stt_buy_pct=_to_non_neg_decimal(seg_val["stt_buy_pct"], "stt_buy_pct"),
            stt_sell_pct=_to_non_neg_decimal(seg_val["stt_sell_pct"], "stt_sell_pct"),
            exchange_txn_pct=_to_non_neg_decimal(
                seg_val["exchange_txn_pct"], "exchange_txn_pct"
            ),
            sebi_per_crore=_to_non_neg_decimal(
                seg_val["sebi_per_crore"], "sebi_per_crore"
            ),
            stamp_buy_pct=_to_non_neg_decimal(
                seg_val["stamp_buy_pct"], "stamp_buy_pct"
            ),
            stamp_sell_pct=_to_non_neg_decimal(
                seg_val["stamp_sell_pct"], "stamp_sell_pct"
            ),
            gst_pct=_to_non_neg_decimal(seg_val["gst_pct"], "gst_pct"),
        )

    return CostConfig(
        version=version,
        effective_from=effective_from,
        currency=currency,
        segments=segments,
    )


DEFAULT_COST_CONFIG: CostConfig = load_cost_config()


@dataclass(frozen=True, slots=True)
class Charges:
    """Itemized statutory charges for a single executed order."""

    brokerage: Decimal
    stt: Decimal
    exchange: Decimal
    sebi: Decimal
    stamp: Decimal
    gst: Decimal
    rates_used: dict[str, Decimal] = field(default_factory=dict, compare=False)

    def total(self) -> Decimal:
        """Return total charges rounded to paise."""
        return money(
            self.brokerage
            + self.stt
            + self.exchange
            + self.sebi
            + self.stamp
            + self.gst
        )


def schedule_is_effective(
    cfg: CostConfig, trade_date: date | datetime
) -> bool:
    """Return True when the schedule's effective_from covers ``trade_date``."""
    day = trade_date.date() if isinstance(trade_date, datetime) else trade_date
    return day >= cfg.effective_from


def charges_for(
    side: Side | str,
    segment: Segment | str,
    turnover: Decimal,
    cfg: CostConfig | None = None,
    trade_date: date | datetime | None = None,
) -> Charges:
    """Compute itemized Indian statutory charges for a given order turnover."""
    if not isinstance(turnover, Decimal):
        raise TypeError(f"turnover must be Decimal, got {type(turnover).__name__}")
    if turnover < 0:
        raise ValueError(f"turnover must be non-negative, got {turnover}")

    resolved_side = Side(side)
    active_cfg = cfg if cfg is not None else DEFAULT_COST_CONFIG
    if trade_date is not None and not schedule_is_effective(
        active_cfg, trade_date
    ):
        day = (
            trade_date.date()
            if isinstance(trade_date, datetime)
            else trade_date
        )
        raise ValueError(
            f"Cost schedule {active_cfg.version!r} is effective from "
            f"{active_cfg.effective_from.isoformat()}, not {day.isoformat()}"
        )
    rates = active_cfg.for_segment(segment)

    raw_brokerage = turnover * rates.brokerage_pct
    brokerage = money(min(raw_brokerage, rates.brokerage_cap))

    stt_rate = rates.stt_buy_pct if resolved_side is Side.BUY else rates.stt_sell_pct
    stt = money(turnover * stt_rate)

    exchange = money(turnover * rates.exchange_txn_pct)

    sebi_rate = rates.sebi_per_crore / _ONE_CRORE
    sebi = money(turnover * sebi_rate)

    stamp_rate = (
        rates.stamp_buy_pct if resolved_side is Side.BUY else rates.stamp_sell_pct
    )
    stamp = money(turnover * stamp_rate)

    gst_base = brokerage + exchange + sebi
    gst = money(gst_base * rates.gst_pct)

    return Charges(
        brokerage=brokerage,
        stt=stt,
        exchange=exchange,
        sebi=sebi,
        stamp=stamp,
        gst=gst,
        rates_used={
            "brokerage_pct": rates.brokerage_pct,
            "brokerage_cap": rates.brokerage_cap,
            "stt_pct": stt_rate,
            "exchange_txn_pct": rates.exchange_txn_pct,
            "sebi_per_crore": rates.sebi_per_crore,
            "stamp_pct": stamp_rate,
            "gst_pct": rates.gst_pct,
        },
    )


def calculate(
    side: Side | str,
    segment: Segment | str,
    order_value: Decimal | None = None,
    qty: int | Decimal | None = None,
    price: Decimal | None = None,
    cfg: CostConfig | None = None,
    trade_date: date | datetime | None = None,
) -> Charges:
    """Calculate charges from either explicit order_value or (qty, price)."""
    if order_value is not None:
        turnover = order_value
    elif qty is not None and price is not None:
        if not isinstance(price, Decimal):
            raise TypeError(f"price must be Decimal, got {type(price).__name__}")
        qty_dec = qty if isinstance(qty, Decimal) else Decimal(qty)
        if qty_dec < 0:
            raise ValueError(f"qty must be non-negative, got {qty_dec}")
        turnover = qty_dec * price
    else:
        raise ValueError("Provide either order_value or both qty and price")

    return charges_for(
        side=side,
        segment=segment,
        turnover=turnover,
        cfg=cfg,
        trade_date=trade_date,
    )


@dataclass(frozen=True, slots=True)
class NetPnl:
    """Round-trip PnL breakdown after entry and exit statutory charges."""

    gross: Decimal
    charges: Decimal
    net: Decimal
    entry_charges: Charges
    exit_charges: Charges


def round_trip_pnl(
    entry: Decimal,
    exit: Decimal,
    qty: int | Decimal,
    segment: Segment | str = Segment.EQUITY_INTRADAY,
    cfg: CostConfig | None = None,
    trade_date: date | datetime | None = None,
) -> NetPnl:
    """Compute gross PnL, total round-trip charges, and net PnL in Decimal."""
    if not isinstance(entry, Decimal) or not isinstance(exit, Decimal):
        raise TypeError("entry and exit prices must be Decimal")
    qty_dec = qty if isinstance(qty, Decimal) else Decimal(qty)
    if qty_dec <= 0:
        raise ValueError(f"qty must be positive, got {qty_dec}")

    entry_turnover = entry * qty_dec
    exit_turnover = exit * qty_dec

    entry_charges = charges_for(
        Side.BUY, segment, entry_turnover, cfg=cfg, trade_date=trade_date
    )
    exit_charges = charges_for(
        Side.SELL, segment, exit_turnover, cfg=cfg, trade_date=trade_date
    )

    gross = money((exit - entry) * qty_dec)
    total_charges = money(entry_charges.total() + exit_charges.total())
    net = money(gross - total_charges)

    return NetPnl(
        gross=gross,
        charges=total_charges,
        net=net,
        entry_charges=entry_charges,
        exit_charges=exit_charges,
    )
