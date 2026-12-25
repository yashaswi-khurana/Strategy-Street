"""Guarded add-on ladder and risk-of-ruin report (SS-049).

Averaging down is an optional, disabled-by-default fallback. The policy is
deliberately bounded: a finite number of steps, a capped multiplier, a total
exposure cap, a time stop and a hard stop. A config that doubles without a cap
is rejected. Any add-on also requires an explicit validity check (the SS-056
probabilistic stop model); without one the ladder refuses to add.
"""

from __future__ import annotations

from dataclasses import dataclass, field
from decimal import ROUND_FLOOR, Decimal
from typing import Any, Callable, Literal, Mapping

import numpy as np

AddOnTrigger = Literal["drop_pct", "atr_multiple"]
MAX_ALLOWED_MULTIPLIER = Decimal("2.0")
MAX_ALLOWED_STEPS = 5
StopValidityCheck = Callable[[str, Mapping[str, Any]], bool]


@dataclass(frozen=True, slots=True)
class AddOnContext:
    """State used to decide whether one more ladder step is allowed."""

    symbol: str
    bar_index: int
    price: Decimal
    atr: float
    last_add_price: Decimal
    step: int
    base_qty: int
    current_qty: int
    equity: Decimal
    cash: Decimal
    total_exposure: Decimal
    extra: Mapping[str, Any] = field(default_factory=dict)


@dataclass(frozen=True, slots=True)
class AddOnDecision:
    allowed: bool
    qty: int
    reason: str
    step: int


@dataclass(frozen=True, slots=True)
class WorstCaseLoss:
    """Pre-run worst-case bound for the configured ladder."""

    max_steps: int
    total_qty: int
    total_notional: Decimal
    capped_notional: Decimal
    max_loss: Decimal
    max_loss_pct: float
    bounded: bool

    def to_dict(self) -> dict[str, Any]:
        return {
            "max_steps": self.max_steps,
            "total_qty": self.total_qty,
            "total_notional": float(self.total_notional),
            "capped_notional": float(self.capped_notional),
            "max_loss": float(self.max_loss),
            "max_loss_pct": self.max_loss_pct,
            "bounded": self.bounded,
        }


@dataclass(frozen=True, slots=True)
class AddOnPolicy:
    """Bounded add-down configuration. Disabled unless explicitly enabled."""

    enabled: bool = False
    trigger: AddOnTrigger = "drop_pct"
    trigger_pct: Decimal = Decimal("0.02")
    atr_multiple: Decimal = Decimal("1.0")
    max_steps: int = 2
    size_multiplier: Decimal = Decimal("1.0")
    max_total_exposure_pct: Decimal = Decimal("0.25")
    time_stop_bars: int = 20
    hard_stop_pct: Decimal = Decimal("0.05")
    validity_check: StopValidityCheck | None = field(default=None, compare=False)

    def __post_init__(self) -> None:
        if self.trigger not in ("drop_pct", "atr_multiple"):
            raise ValueError("trigger must be drop_pct or atr_multiple")
        if not (1 <= self.max_steps <= MAX_ALLOWED_STEPS):
            raise ValueError(
                f"max_steps must be between 1 and {MAX_ALLOWED_STEPS}"
            )
        if not (Decimal("0") < self.size_multiplier < MAX_ALLOWED_MULTIPLIER):
            raise ValueError(
                "size_multiplier must be in (0, 2); unbounded doubling/martingale "
                "configurations are rejected"
            )
        if not (Decimal("0") < self.trigger_pct < Decimal("1")):
            raise ValueError("trigger_pct must be in (0, 1)")
        if self.atr_multiple <= 0:
            raise ValueError("atr_multiple must be positive")
        if not (Decimal("0") < self.max_total_exposure_pct <= Decimal("1")):
            raise ValueError("max_total_exposure_pct must be in (0, 1]")
        if self.time_stop_bars < 1:
            raise ValueError("time_stop_bars must be >= 1")
        if not (Decimal("0") < self.hard_stop_pct < Decimal("1")):
            raise ValueError("hard_stop_pct must be in (0, 1)")

    def evaluate(self, context: AddOnContext) -> AddOnDecision:
        """Return the allowed step size, or a denial reason."""
        if not self.enabled:
            return AddOnDecision(False, 0, "disabled", context.step)
        if context.step >= self.max_steps:
            return AddOnDecision(False, 0, "max_steps", context.step)
        if self.validity_check is None:
            return AddOnDecision(False, 0, "no_stop_policy", context.step)
        if not self.validity_check(context.symbol, context.extra):
            return AddOnDecision(False, 0, "stop_policy_invalid", context.step)

        if self.trigger == "drop_pct":
            trigger_price = context.last_add_price * (
                Decimal("1") - self.trigger_pct
            )
            if context.price > trigger_price:
                return AddOnDecision(False, 0, "trigger_not_met", context.step)
        else:
            trigger_price = context.last_add_price - Decimal(
                str(self.atr_multiple * Decimal(str(context.atr)))
            )
            if context.price > trigger_price:
                return AddOnDecision(False, 0, "trigger_not_met", context.step)

        qty = int(
            (
                Decimal(context.base_qty) * self.size_multiplier
            ).to_integral_value(rounding=ROUND_FLOOR)
        )
        if qty < 1:
            return AddOnDecision(False, 0, "zero_qty", context.step)

        exposure_cap = context.equity * self.max_total_exposure_pct
        remaining = exposure_cap - context.total_exposure
        if remaining <= 0:
            return AddOnDecision(False, 0, "exposure_cap", context.step)
        affordable = int(
            (remaining / context.price).to_integral_value(rounding=ROUND_FLOOR)
        )
        qty = min(qty, affordable)
        if qty < 1:
            return AddOnDecision(False, 0, "exposure_cap", context.step)
        return AddOnDecision(True, qty, "allowed", context.step)

    def worst_case_loss(
        self,
        *,
        initial_capital: Decimal,
        base_qty: int,
        entry_price: Decimal,
    ) -> WorstCaseLoss:
        """Bound the ladder's loss before a run without simulating fills."""
        if initial_capital <= 0 or base_qty < 1 or entry_price <= 0:
            raise ValueError("capital, base_qty and entry_price must be positive")
        step_qty = int(
            (
                Decimal(base_qty) * self.size_multiplier
            ).to_integral_value(rounding=ROUND_FLOOR)
        )
        total_qty = base_qty + step_qty * self.max_steps
        total_notional = entry_price * Decimal(total_qty)
        capped_notional = min(
            total_notional,
            initial_capital * self.max_total_exposure_pct,
        )
        max_loss = capped_notional * self.hard_stop_pct
        return WorstCaseLoss(
            max_steps=self.max_steps,
            total_qty=total_qty,
            total_notional=total_notional,
            capped_notional=capped_notional,
            max_loss=max_loss,
            max_loss_pct=float(max_loss / initial_capital),
            bounded=max_loss <= initial_capital,
        )


@dataclass(frozen=True, slots=True)
class RiskOfRuinReport:
    """Monte Carlo P(ruin) for a set of starting capitals."""

    win_rate: float
    avg_win_loss_ratio: float
    risk_per_trade_pct: float
    trades: int
    simulations: int
    seed: int
    ruin_threshold_pct: float
    p_ruin: dict[str, float]
    worst_case_equity: dict[str, float]
    worst_case_loss_pct: dict[str, float]
    break_even_rate: float = 0.0

    def to_dict(self) -> dict[str, Any]:
        return {
            "win_rate": self.win_rate,
            "break_even_rate": self.break_even_rate,
            "avg_win_loss_ratio": self.avg_win_loss_ratio,
            "risk_per_trade_pct": self.risk_per_trade_pct,
            "trades": self.trades,
            "simulations": self.simulations,
            "seed": self.seed,
            "ruin_threshold_pct": self.ruin_threshold_pct,
            "p_ruin": dict(sorted(self.p_ruin.items())),
            "worst_case_equity": dict(sorted(self.worst_case_equity.items())),
            "worst_case_loss_pct": dict(
                sorted(self.worst_case_loss_pct.items())
            ),
        }


def simulate_risk_of_ruin(
    *,
    win_rate: float,
    avg_win: Decimal,
    avg_loss: Decimal,
    capitals: tuple[int, ...] = (1_000, 10_000, 100_000),
    risk_per_trade_pct: float = 0.01,
    trades: int = 500,
    simulations: int = 5_000,
    ruin_threshold_pct: float = 0.5,
    seed: int = 42,
    break_even_rate: float = 0.0,
) -> RiskOfRuinReport:
    """Estimate ruin probability with a fixed fractional risk model.

    Each trade risks ``risk_per_trade_pct`` of current equity. Wins pay
    ``risk * avg_win/avg_loss``; losses lose ``risk``. ``break_even_rate`` is
    the probability of a flat trade (multiplier 1.0). Ruin means equity falls
    to ``(1 - ruin_threshold_pct)`` of the starting capital.
    """
    if not (0.0 <= win_rate <= 1.0):
        raise ValueError("win_rate must be in [0, 1]")
    if not (0.0 <= break_even_rate <= 1.0):
        raise ValueError("break_even_rate must be in [0, 1]")
    if win_rate + break_even_rate > 1.0 + 1e-12:
        raise ValueError("win_rate + break_even_rate must be <= 1")
    if avg_win <= 0 or avg_loss <= 0:
        raise ValueError("avg_win and avg_loss must be positive")
    if not (0.0 < risk_per_trade_pct < 1.0):
        raise ValueError("risk_per_trade_pct must be in (0, 1)")
    if trades < 1 or simulations < 1:
        raise ValueError("trades and simulations must be >= 1")
    if not (0.0 < ruin_threshold_pct <= 1.0):
        raise ValueError("ruin_threshold_pct must be in (0, 1]")
    if not capitals:
        raise ValueError("capitals must not be empty")

    ratio = float(avg_win / avg_loss)
    rng = np.random.default_rng(seed)
    # Draw once per simulation/trade; the same path scales to every capital.
    draws = rng.random((simulations, trades))
    win_multiplier = 1.0 + risk_per_trade_pct * ratio
    loss_multiplier = 1.0 - risk_per_trade_pct
    if break_even_rate <= 0.0:
        multipliers = np.where(
            draws < win_rate, win_multiplier, loss_multiplier
        )
    else:
        break_even_cutoff = win_rate + break_even_rate
        multipliers = np.where(
            draws < win_rate,
            win_multiplier,
            np.where(draws < break_even_cutoff, 1.0, loss_multiplier),
        )
    paths = np.cumprod(multipliers, axis=1)

    p_ruin: dict[str, float] = {}
    worst_equity: dict[str, float] = {}
    worst_loss_pct: dict[str, float] = {}
    for capital in capitals:
        equity = float(capital) * paths
        minimum = equity.min(axis=1)
        ruined = minimum <= float(capital) * (1.0 - ruin_threshold_pct)
        p_ruin[str(capital)] = float(np.mean(ruined))
        worst = float(minimum.min())
        worst_equity[str(capital)] = worst
        worst_loss_pct[str(capital)] = (float(capital) - worst) / float(capital)

    return RiskOfRuinReport(
        win_rate=float(win_rate),
        avg_win_loss_ratio=ratio,
        risk_per_trade_pct=float(risk_per_trade_pct),
        trades=int(trades),
        simulations=int(simulations),
        seed=int(seed),
        ruin_threshold_pct=float(ruin_threshold_pct),
        p_ruin=p_ruin,
        worst_case_equity=worst_equity,
        worst_case_loss_pct=worst_loss_pct,
        break_even_rate=float(break_even_rate),
    )


def risk_of_ruin_from_trades(
    *,
    net_pnls: list[Decimal],
    capitals: tuple[int, ...] = (1_000, 10_000, 100_000),
    risk_per_trade_pct: float = 0.01,
    trades: int = 500,
    simulations: int = 5_000,
    seed: int = 42,
) -> RiskOfRuinReport:
    """Derive win rate, break-even rate and average win/loss from trades."""
    wins = [value for value in net_pnls if value > 0]
    losses = [value for value in net_pnls if value < 0]
    break_even = [value for value in net_pnls if value == 0]
    if not wins or not losses:
        raise ValueError("need at least one winning and one losing trade")
    total = len(net_pnls)
    win_rate = len(wins) / total
    break_even_rate = len(break_even) / total
    avg_win = sum(wins, Decimal("0")) / Decimal(len(wins))
    avg_loss = abs(sum(losses, Decimal("0"))) / Decimal(len(losses))
    return simulate_risk_of_ruin(
        win_rate=win_rate,
        avg_win=avg_win,
        avg_loss=avg_loss,
        capitals=capitals,
        risk_per_trade_pct=risk_per_trade_pct,
        trades=trades,
        simulations=simulations,
        seed=seed,
        break_even_rate=break_even_rate,
    )
