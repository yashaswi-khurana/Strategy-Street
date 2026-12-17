"""Core types, timeframe annualisation, and JSON schema for engine.metrics."""

from __future__ import annotations

import math
from dataclasses import dataclass, field
from datetime import datetime
from decimal import ROUND_HALF_UP, Decimal
from typing import Any

import jsonschema

_PAISE = Decimal("0.01")

# Bars per year for every candle timeframe the API can serve. Intraday values
# use 375 trading minutes x 252 sessions; macro values are calendar periods.
TIMEFRAME_BARS_PER_YEAR: dict[str, int] = {
    "1s": 22500 * 252,
    "1m": 375 * 252,
    "3m": 375 * 252 // 3,
    "5m": 75 * 252,
    "10m": 375 * 252 // 10,
    "15m": 25 * 252,
    "30m": 375 * 252 // 30,
    "1h": 7 * 252,
    "3h": 375 * 252 // 180,
    "1d": 252,
    "15d": 365 // 15,
    "1mo": 12,
    "6mo": 2,
    "1y": 1,
}


def bars_per_year_for(timeframe_or_bars: int | str) -> int:
    """Resolve annualisation factor from a timeframe string or positive integer."""
    if isinstance(timeframe_or_bars, int) and not isinstance(timeframe_or_bars, bool):
        if timeframe_or_bars <= 0:
            raise ValueError(f"bars_per_year must be positive, got {timeframe_or_bars}")
        return timeframe_or_bars
    if isinstance(timeframe_or_bars, str):
        key = timeframe_or_bars.strip().lower()
        if key not in TIMEFRAME_BARS_PER_YEAR:
            raise ValueError(f"Unsupported timeframe for annualisation: {key!r}")
        return TIMEFRAME_BARS_PER_YEAR[key]
    raise TypeError(
        f"Expected int or timeframe str, got {type(timeframe_or_bars).__name__}"
    )


def _money_to_json(val: Decimal | None) -> float | None:
    if val is None:
        return None
    rounded = val.quantize(_PAISE, rounding=ROUND_HALF_UP)
    out = float(rounded)
    return out if math.isfinite(out) else None


def _ratio_to_json(val: float | None, decimals: int = 4) -> float | None:
    if val is None or not math.isfinite(val):
        return None
    return round(float(val), decimals)


@dataclass(frozen=True, slots=True)
class Trade:
    """Normalized executed round-trip trade record."""

    entry_time: datetime
    exit_time: datetime
    side: str
    qty: int
    entry_price: Decimal
    exit_price: Decimal
    gross_pnl: Decimal
    charges: Decimal
    net_pnl: Decimal
    holding_bars: int
    is_win: bool


@dataclass(frozen=True, slots=True)
class Metrics:
    """Comprehensive quantitative performance metrics for a backtest run."""

    total_trades: int
    wins: int
    losses: int
    win_rate_pct: float | None
    gross_profit: Decimal | None
    gross_loss: Decimal | None
    net_pnl: Decimal | None
    return_pct: float | None
    profit_factor: float | None
    expectancy: Decimal | None
    avg_win: Decimal | None
    avg_loss: Decimal | None
    payoff_ratio: float | None
    max_drawdown_pct: float | None
    max_drawdown_duration_days: int | None
    sharpe: float | None
    daily_sharpe: float | None
    sortino: float | None
    calmar: float | None
    cagr: float | None
    avg_holding_period: float | None
    exposure_pct: float | None
    turnover: Decimal | None
    ann_factor: int
    flags: list[str] = field(default_factory=list)

    def to_dict(self) -> dict[str, Any]:
        """Serialize metrics to JSON-safe dict (paise money, 4-dp ratios)."""
        return {
            "total_trades": self.total_trades,
            "wins": self.wins,
            "losses": self.losses,
            "win_rate_pct": _ratio_to_json(self.win_rate_pct),
            "gross_profit": _money_to_json(self.gross_profit),
            "gross_loss": _money_to_json(self.gross_loss),
            "net_pnl": _money_to_json(self.net_pnl),
            "return_pct": _ratio_to_json(self.return_pct),
            "profit_factor": _ratio_to_json(self.profit_factor),
            "expectancy": _money_to_json(self.expectancy),
            "avg_win": _money_to_json(self.avg_win),
            "avg_loss": _money_to_json(self.avg_loss),
            "payoff_ratio": _ratio_to_json(self.payoff_ratio),
            "max_drawdown_pct": _ratio_to_json(self.max_drawdown_pct),
            "max_drawdown_duration_days": self.max_drawdown_duration_days,
            "sharpe": _ratio_to_json(self.sharpe),
            "daily_sharpe": _ratio_to_json(self.daily_sharpe),
            "sortino": _ratio_to_json(self.sortino),
            "calmar": _ratio_to_json(self.calmar),
            "cagr": _ratio_to_json(self.cagr),
            "avg_holding_period": _ratio_to_json(self.avg_holding_period),
            "exposure_pct": _ratio_to_json(self.exposure_pct),
            "turnover": _money_to_json(self.turnover),
            "ann_factor": self.ann_factor,
            "flags": list(self.flags),
        }


METRICS_SCHEMA: dict[str, Any] = {
    "$schema": "https://json-schema.org/draft/2020-12/schema",
    "type": "object",
    "required": [
        "total_trades",
        "wins",
        "losses",
        "win_rate_pct",
        "gross_profit",
        "gross_loss",
        "net_pnl",
        "return_pct",
        "profit_factor",
        "expectancy",
        "avg_win",
        "avg_loss",
        "payoff_ratio",
        "max_drawdown_pct",
        "max_drawdown_duration_days",
        "sharpe",
        "daily_sharpe",
        "sortino",
        "calmar",
        "cagr",
        "avg_holding_period",
        "exposure_pct",
        "turnover",
        "ann_factor",
        "flags",
    ],
    "additionalProperties": False,
    "properties": {
        "total_trades": {"type": "integer", "minimum": 0},
        "wins": {"type": "integer", "minimum": 0},
        "losses": {"type": "integer", "minimum": 0},
        "win_rate_pct": {"type": ["number", "null"]},
        "gross_profit": {"type": ["number", "null"]},
        "gross_loss": {"type": ["number", "null"]},
        "net_pnl": {"type": ["number", "null"]},
        "return_pct": {"type": ["number", "null"]},
        "profit_factor": {"type": ["number", "null"]},
        "expectancy": {"type": ["number", "null"]},
        "avg_win": {"type": ["number", "null"]},
        "avg_loss": {"type": ["number", "null"]},
        "payoff_ratio": {"type": ["number", "null"]},
        "max_drawdown_pct": {"type": ["number", "null"], "minimum": 0},
        "max_drawdown_duration_days": {"type": ["integer", "null"], "minimum": 0},
        "sharpe": {"type": ["number", "null"]},
        "daily_sharpe": {"type": ["number", "null"]},
        "sortino": {"type": ["number", "null"]},
        "calmar": {"type": ["number", "null"]},
        "cagr": {"type": ["number", "null"]},
        "avg_holding_period": {"type": ["number", "null"]},
        "exposure_pct": {"type": ["number", "null"]},
        "turnover": {"type": ["number", "null"]},
        "ann_factor": {"type": "integer", "minimum": 1},
        "flags": {"type": "array", "items": {"type": "string"}},
    },
}


def validate_metrics_schema(payload: dict[str, Any]) -> None:
    """Validate serialized Metrics dict against METRICS_SCHEMA."""
    jsonschema.validate(instance=payload, schema=METRICS_SCHEMA)
