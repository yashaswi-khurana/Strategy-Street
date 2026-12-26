"""Types, configuration, and JSON schema for vectorized backtest results."""

from __future__ import annotations

import json
from dataclasses import dataclass, field
from decimal import Decimal
from enum import Enum
from typing import Any, Literal

import jsonschema

from costs import DEFAULT_COST_CONFIG, CostConfig, Segment, SlippageModel, fixed_ticks
from metrics import Metrics, Trade

from .stop_policy import StopPolicy

BacktestStatus = Literal["ok", "cancelled"]

DEFAULT_MAX_RESULT_BYTES: int = 20 * 1024 * 1024  # 20 MB


class SizingRule(str, Enum):
    """Position sizing mode for simulated entries."""

    FIXED_CAPITAL = "fixed_capital"
    PCT_EQUITY = "pct_equity"
    FIXED_QTY = "fixed_qty"
    CONFIDENCE_SCALED = "confidence_scaled"


@dataclass(frozen=True, slots=True)
class BacktestConfig:
    """Configuration for a single-stock vectorized backtest run."""

    timeframe: str = "5m"
    initial_capital: Decimal = Decimal("100000.00")
    sizing_rule: SizingRule = SizingRule.FIXED_CAPITAL
    sizing_value: Decimal = Decimal("100000.00")
    segment: Segment = Segment.EQUITY_DELIVERY
    cost_config: CostConfig = DEFAULT_COST_CONFIG
    slippage_model: SlippageModel = field(default_factory=lambda: fixed_ticks(0))
    tick_size: Decimal = Decimal("0.05")
    participation_cap_pct: Decimal = Decimal("0.10")
    allow_short: bool = False
    # Intraday: every open position is squared off on the last bar of its IST
    # trading day, and new entries are not opened on that bar.
    intraday: bool = False
    signal_lag_bars: int = 1
    # SS-047 confidence-gated sizing. These fields are ignored unless
    # sizing_rule is CONFIDENCE_SCALED.
    min_confidence: float = 0.0
    max_position_pct: Decimal = Decimal("1.0")
    risk_per_trade_pct: Decimal = Decimal("1.0")
    stop_distance_pct: Decimal = Decimal("0.005")
    confidence_curve: Literal["linear", "step"] = "linear"
    stop_policy: StopPolicy | None = None
    # Engine-owned take-profit multiple applied to the stop distance (reward/risk).
    risk_reward_ratio: Decimal | None = None
    max_result_bytes: int = DEFAULT_MAX_RESULT_BYTES

    def __post_init__(self) -> None:
        if self.signal_lag_bars < 1:
            raise ValueError(
                f"signal_lag_bars must be >= 1, got {self.signal_lag_bars}"
            )
        if self.intraday and self.segment is Segment.EQUITY_DELIVERY:
            object.__setattr__(self, "segment", Segment.EQUITY_INTRADAY)
        if not 0.0 <= self.min_confidence <= 1.0:
            raise ValueError("min_confidence must be in [0, 1]")
        if not (Decimal("0") < self.max_position_pct <= Decimal("1")):
            raise ValueError("max_position_pct must be in (0, 1]")
        if not (Decimal("0") < self.risk_per_trade_pct <= Decimal("1")):
            raise ValueError("risk_per_trade_pct must be in (0, 1]")
        if not (Decimal("0") < self.stop_distance_pct <= Decimal("1")):
            raise ValueError("stop_distance_pct must be in (0, 1]")
        if self.confidence_curve not in ("linear", "step"):
            raise ValueError("confidence_curve must be linear or step")
        if self.risk_reward_ratio is not None and self.risk_reward_ratio <= 0:
            raise ValueError("risk_reward_ratio must be positive")


def _trade_to_dict(t: Trade) -> dict[str, Any]:
    return {
        "entry_time": t.entry_time.isoformat(),
        "exit_time": t.exit_time.isoformat(),
        "side": t.side,
        "qty": t.qty,
        "entry_price": float(t.entry_price),
        "exit_price": float(t.exit_price),
        "gross_pnl": float(t.gross_pnl),
        "charges": float(t.charges),
        "net_pnl": float(t.net_pnl),
        "holding_bars": t.holding_bars,
        "is_win": t.is_win,
    }


@dataclass(frozen=True, slots=True)
class BacktestResult:
    """Structured output of a single-stock vectorized backtest."""

    status: BacktestStatus
    metrics: Metrics | None
    trades: list[Trade]
    equity: list[dict[str, Any]]
    drawdown: list[dict[str, Any]]
    indicator_series: dict[str, list[dict[str, Any]]]
    meta: dict[str, Any]
    max_result_bytes: int = DEFAULT_MAX_RESULT_BYTES

    def to_dict(self) -> dict[str, Any]:
        """Serialize BacktestResult to a JSON-safe dictionary."""
        return {
            "status": self.status,
            "metrics": self.metrics.to_dict() if self.metrics is not None else None,
            "trades": [_trade_to_dict(t) for t in self.trades],
            "equity": list(self.equity),
            "drawdown": list(self.drawdown),
            "indicator_series": dict(self.indicator_series),
            "meta": dict(self.meta),
        }

    def to_json(self, indent: int | None = None) -> str:
        """Serialize to JSON string while enforcing max_result_bytes."""
        raw = json.dumps(self.to_dict(), indent=indent, allow_nan=False)
        size = len(raw.encode("utf-8"))
        if size > self.max_result_bytes:
            raise ValueError(
                f"BacktestResult JSON size ({size} bytes) exceeds limit "
                f"({self.max_result_bytes} bytes)"
            )
        return raw


_TS_VALUE_ITEM: dict[str, Any] = {
    "type": "object",
    "required": ["ts", "value"],
    "additionalProperties": False,
    "properties": {
        "ts": {"type": "string"},
        "value": {"type": ["number", "null"]},
    },
}

BACKTEST_RESULT_SCHEMA: dict[str, Any] = {
    "$schema": "https://json-schema.org/draft/2020-12/schema",
    "type": "object",
    "required": [
        "status",
        "metrics",
        "trades",
        "equity",
        "drawdown",
        "indicator_series",
        "meta",
    ],
    "additionalProperties": False,
    "properties": {
        "status": {"type": "string", "enum": ["ok", "cancelled"]},
        "metrics": {"type": ["object", "null"]},
        "trades": {"type": "array", "items": {"type": "object"}},
        "equity": {"type": "array", "items": _TS_VALUE_ITEM},
        "drawdown": {"type": "array", "items": _TS_VALUE_ITEM},
        "indicator_series": {
            "type": "object",
            "additionalProperties": {"type": "array", "items": _TS_VALUE_ITEM},
        },
        "meta": {"type": "object"},
    },
}


def validate_backtest_result_schema(payload: dict[str, Any]) -> None:
    """Validate serialized BacktestResult against BACKTEST_RESULT_SCHEMA."""
    jsonschema.validate(instance=payload, schema=BACKTEST_RESULT_SCHEMA)
