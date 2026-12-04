"""Shadow-mode decision log, parity diff and promotion gate (SS-051).

Shadow mode runs the base strategy and ML/RL layer on the same closed bars as
paper trading but sends **no orders**. Every decision is recorded with model
version, confidence, chosen size and counterfactual PnL. The promotion gate
blocks a model until it meets documented thresholds; calibration drift raises
an alert and a retrain recommendation.
"""

from __future__ import annotations

import hashlib
import json
from dataclasses import dataclass, field
from decimal import ROUND_FLOOR, Decimal
from pathlib import Path
from typing import Any, Mapping, Sequence

import numpy as np
import pandas as pd

from costs import (
    DEFAULT_COST_CONFIG,
    CostConfig,
    Segment,
    Side,
    charges_for,
    fixed_ticks,
    money,
)
from ml.gate import deflated_sharpe_ratio

IST_TIMEZONE = "Asia/Kolkata"


@dataclass(frozen=True, slots=True)
class ShadowConfig:
    """Shadow sizing, cost and promotion configuration."""

    initial_equity: Decimal = Decimal("100000.00")
    position_pct: Decimal = Decimal("0.25")
    min_confidence: float = 0.0
    segment: Segment = Segment.EQUITY_INTRADAY
    cost_config: CostConfig = DEFAULT_COST_CONFIG
    tick_size: Decimal = Decimal("0.05")
    slippage_model: Any = field(default_factory=lambda: fixed_ticks(0))
    min_days: int = 1
    min_trades: int = 1
    max_ece: float = 0.10
    max_drawdown_pct: float = 25.0
    min_dsr: float = 0.95

    def __post_init__(self) -> None:
        if self.initial_equity <= 0:
            raise ValueError("initial_equity must be positive")
        if not (Decimal("0") < self.position_pct <= Decimal("1")):
            raise ValueError("position_pct must be in (0, 1]")
        if not (0.0 <= self.min_confidence <= 1.0):
            raise ValueError("min_confidence must be in [0, 1]")
        if self.min_days < 1 or self.min_trades < 1:
            raise ValueError("min_days and min_trades must be >= 1")


@dataclass(frozen=True, slots=True)
class ShadowDecision:
    timestamp: str
    symbol: str
    base_signal: int
    confidence: float
    chosen_size: int
    model_version: str
    counterfactual_pnl: float | None
    action: str

    def to_dict(self) -> dict[str, Any]:
        return {
            "timestamp": self.timestamp,
            "symbol": self.symbol,
            "base_signal": self.base_signal,
            "confidence": self.confidence,
            "chosen_size": self.chosen_size,
            "model_version": self.model_version,
            "counterfactual_pnl": self.counterfactual_pnl,
            "action": self.action,
        }


@dataclass(frozen=True, slots=True)
class ShadowReport:
    symbol: str
    model_version: str
    decisions: tuple[ShadowDecision, ...]
    equity: tuple[float, ...]
    net_pnl: float
    returns: tuple[float, ...]
    max_drawdown_pct: float
    trades: int
    meta: dict[str, Any]

    @property
    def days(self) -> int:
        dates = {
            decision.timestamp[:10]
            for decision in self.decisions
            if decision.action != "hold"
        }
        return len(dates)

    def to_dict(self) -> dict[str, Any]:
        return {
            "symbol": self.symbol,
            "model_version": self.model_version,
            "decisions": [decision.to_dict() for decision in self.decisions],
            "equity": list(self.equity),
            "net_pnl": self.net_pnl,
            "returns": list(self.returns),
            "max_drawdown_pct": self.max_drawdown_pct,
            "trades": self.trades,
            "days": self.days,
            "meta": dict(self.meta),
        }


def run_shadow(
    bars: pd.DataFrame,
    signals: Sequence[int],
    *,
    symbol: str,
    confidence: Sequence[float] | None = None,
    model_version: str = "",
    config: ShadowConfig | None = None,
    order_sink: Any = None,
) -> ShadowReport:
    """Run a no-order shadow pass and record every decision.

    ``order_sink`` exists only so callers can prove shadow mode never invokes
    it; passing a sink is not required and it is never called.
    """
    cfg = config or ShadowConfig()
    _ = order_sink
    if len(bars) != len(signals):
        raise ValueError("bars and signals must align")
    if confidence is not None and len(confidence) != len(bars):
        raise ValueError("confidence must align with bars")
    data = bars.reset_index(drop=True)
    cash = money(cfg.initial_equity)
    position_qty = 0
    entry_price = Decimal("0")
    entry_charges = Decimal("0")
    entry_time = ""
    decisions: list[ShadowDecision] = []
    equity_values: list[float] = []
    returns: list[float] = []
    trades = 0

    for index in range(len(data)):
        row = data.iloc[index]
        timestamp = pd.Timestamp(row["bucket_time"]).isoformat()
        signal = int(signals[index])
        score = 1.0 if confidence is None else float(confidence[index])
        close = Decimal(str(row["close"]))
        open_price = Decimal(str(row["open"]))

        action = "hold"
        chosen_size = 0
        counterfactual: float | None = None

        if signal == 1 and position_qty == 0 and score >= cfg.min_confidence:
            qty = int(
                (
                    cash * cfg.position_pct * Decimal(str(score)) / open_price
                ).to_integral_value(rounding=ROUND_FLOOR)
            )
            if qty > 0:
                entry_price = open_price
                entry_charges = charges_for(
                    Side.BUY,
                    cfg.segment,
                    entry_price * Decimal(qty),
                    cfg.cost_config,
                ).total()
                cash = money(cash - entry_price * Decimal(qty) - entry_charges)
                position_qty = qty
                entry_time = timestamp
                action = "enter"
                chosen_size = qty
        elif signal == -1 and position_qty > 0:
            exit_charges = charges_for(
                Side.SELL,
                cfg.segment,
                open_price * Decimal(position_qty),
                cfg.cost_config,
            ).total()
            gross = (open_price - entry_price) * Decimal(position_qty)
            net = money(gross - entry_charges - exit_charges)
            cash = money(cash + open_price * Decimal(position_qty) - exit_charges)
            chosen_size = position_qty
            counterfactual = float(net)
            returns.append(counterfactual)
            decisions.append(
                ShadowDecision(
                    timestamp=timestamp,
                    symbol=symbol,
                    base_signal=signal,
                    confidence=score,
                    chosen_size=chosen_size,
                    model_version=model_version,
                    counterfactual_pnl=counterfactual,
                    action="exit",
                )
            )
            position_qty = 0
            trades += 1
            action = "exit"
        elif position_qty > 0:
            action = "hold"

        if action != "exit":
            decisions.append(
                ShadowDecision(
                    timestamp=timestamp,
                    symbol=symbol,
                    base_signal=signal,
                    confidence=score,
                    chosen_size=chosen_size,
                    model_version=model_version,
                    counterfactual_pnl=counterfactual,
                    action=action,
                )
            )

        equity = cash + close * Decimal(position_qty)
        equity_values.append(float(equity))

    if position_qty > 0:
        last = data.iloc[-1]
        close = Decimal(str(last["close"]))
        exit_charges = charges_for(
            Side.SELL,
            cfg.segment,
            close * Decimal(position_qty),
            cfg.cost_config,
        ).total()
        gross = (close - entry_price) * Decimal(position_qty)
        net = money(gross - entry_charges - exit_charges)
        cash = money(cash + close * Decimal(position_qty) - exit_charges)
        decisions.append(
            ShadowDecision(
                timestamp=pd.Timestamp(last["bucket_time"]).isoformat(),
                symbol=symbol,
                base_signal=0,
                confidence=1.0,
                chosen_size=position_qty,
                model_version=model_version,
                counterfactual_pnl=float(net),
                action="exit",
            )
        )
        returns.append(float(net))
        trades += 1
        if equity_values:
            equity_values[-1] = float(cash)

    equity_array = np.asarray(equity_values, dtype=np.float64)
    peaks = (
        np.maximum.accumulate(equity_array)
        if equity_array.size
        else equity_array
    )
    with np.errstate(divide="ignore", invalid="ignore"):
        drawdown = (
            float(np.max((peaks - equity_array) / peaks * 100.0))
            if peaks.size and np.all(peaks > 0)
            else 0.0
        )
    meta = {
        "orders_sent": 0,
        "entry_time": entry_time,
        "trades": trades,
        "bars": len(data),
        "mode": "shadow",
    }
    return ShadowReport(
        symbol=symbol,
        model_version=model_version,
        decisions=tuple(decisions),
        equity=tuple(equity_values),
        net_pnl=float(cash - cfg.initial_equity),
        returns=tuple(returns),
        max_drawdown_pct=drawdown,
        trades=trades,
        meta=meta,
    )


@dataclass(frozen=True, slots=True)
class DiffReport:
    matched: int
    backtest_only: int
    paper_only: int
    shadow_only: int
    first_divergence: str | None
    matched_pct: float

    def to_dict(self) -> dict[str, Any]:
        return {
            "matched": self.matched,
            "backtest_only": self.backtest_only,
            "paper_only": self.paper_only,
            "shadow_only": self.shadow_only,
            "first_divergence": self.first_divergence,
            "matched_pct": self.matched_pct,
        }


def _trade_key(trade: Mapping[str, Any]) -> tuple[str, str, str]:
    return (
        str(trade.get("timestamp") or trade.get("entry_time") or ""),
        str(trade.get("symbol", "")),
        str(trade.get("side", "")),
    )


def diff_runs(
    backtest: Sequence[Mapping[str, Any]],
    paper: Sequence[Mapping[str, Any]],
    shadow: Sequence[Mapping[str, Any]],
    *,
    qty_tolerance: float = 0.0,
) -> DiffReport:
    """Trade-by-trade diff; reports the first divergence and match percentage."""
    def index(
        trades: Sequence[Mapping[str, Any]],
    ) -> dict[tuple[str, str, str], Mapping[str, Any]]:
        return {_trade_key(trade): trade for trade in trades}

    back = index(backtest)
    pap = index(paper)
    sha = index(shadow)
    keys = sorted(set(back) | set(pap) | set(sha))
    matched = 0
    first: str | None = None
    for key in keys:
        b = back.get(key)
        p = pap.get(key)
        s = sha.get(key)
        if b is None or p is None or s is None:
            if first is None:
                first = f"missing trade at {key}"
            continue
        b_qty = float(b.get("qty", 0))
        p_qty = float(p.get("qty", 0))
        s_qty = float(s.get("qty", 0))
        if (
            abs(b_qty - p_qty) > qty_tolerance
            or abs(b_qty - s_qty) > qty_tolerance
        ):
            if first is None:
                first = (
                    f"qty divergence at {key}: backtest={b_qty} "
                    f"paper={p_qty} shadow={s_qty}"
                )
            continue
        matched += 1
    total = max(1, len(keys))
    return DiffReport(
        matched=matched,
        backtest_only=len(set(back) - set(pap) - set(sha)),
        paper_only=len(set(pap) - set(back) - set(sha)),
        shadow_only=len(set(sha) - set(back) - set(pap)),
        first_divergence=first,
        matched_pct=matched / total * 100.0,
    )


@dataclass(frozen=True, slots=True)
class PromotionResult:
    passed: bool
    reasons: tuple[str, ...]
    dsr: float
    ece: float | None

    def to_dict(self) -> dict[str, Any]:
        return {
            "passed": self.passed,
            "reasons": list(self.reasons),
            "dsr": self.dsr,
            "ece": self.ece,
        }


def evaluate_promotion(
    report: ShadowReport,
    *,
    ece: float | None = None,
    config: ShadowConfig | None = None,
) -> PromotionResult:
    """Block a model until days/trades/calibration/drawdown/DSR all pass."""
    cfg = config or ShadowConfig()
    reasons: list[str] = []
    if report.days < cfg.min_days:
        reasons.append("insufficient_days")
    if report.trades < cfg.min_trades:
        reasons.append("insufficient_trades")
    if ece is not None and ece > cfg.max_ece:
        reasons.append("calibration_ece_above_threshold")
    if report.max_drawdown_pct > cfg.max_drawdown_pct:
        reasons.append("drawdown_above_threshold")
    dsr = (
        deflated_sharpe_ratio(report.returns, n_trials=1)
        if report.returns
        else 0.0
    )
    if dsr < cfg.min_dsr:
        reasons.append("deflated_sharpe_below_threshold")
    return PromotionResult(
        passed=not reasons,
        reasons=tuple(reasons),
        dsr=dsr,
        ece=ece,
    )


@dataclass(frozen=True, slots=True)
class DriftAlert:
    drifted: bool
    delta: float
    threshold: float
    message: str
    retrain_recommended: bool

    def to_dict(self) -> dict[str, Any]:
        return {
            "drifted": self.drifted,
            "delta": self.delta,
            "threshold": self.threshold,
            "message": self.message,
            "retrain_recommended": self.retrain_recommended,
        }


def check_calibration_drift(
    reference_ece: float,
    current_ece: float,
    *,
    threshold: float = 0.05,
) -> DriftAlert:
    delta = abs(float(current_ece) - float(reference_ece))
    drifted = delta > threshold
    return DriftAlert(
        drifted=drifted,
        delta=delta,
        threshold=threshold,
        message=(
            "calibration drift detected; retrain recommended"
            if drifted
            else "calibration within threshold"
        ),
        retrain_recommended=drifted,
    )


@dataclass(frozen=True, slots=True)
class FeedbackDataset:
    payload: bytes
    sha256: str
    rows: int

    def to_file(self, path: Path | str) -> Path:
        target = Path(path)
        target.write_bytes(self.payload)
        return target


def export_feedback_dataset(
    decisions: Sequence[ShadowDecision],
) -> FeedbackDataset:
    """Export deterministic JSONL with a content hash for reproducibility."""
    lines = [
        json.dumps(decision.to_dict(), sort_keys=True, separators=(",", ":"))
        for decision in decisions
    ]
    payload = ("\n".join(lines) + ("\n" if lines else "")).encode("utf-8")
    return FeedbackDataset(
        payload=payload,
        sha256=hashlib.sha256(payload).hexdigest(),
        rows=len(lines),
    )
