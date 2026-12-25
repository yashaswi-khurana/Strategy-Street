"""Trade-level statistics (win rate, profit factor, expectancy, payoff)."""

from __future__ import annotations

from collections.abc import Sequence
from dataclasses import dataclass, field
from decimal import Decimal

from .types import Trade


@dataclass(frozen=True, slots=True)
class TradeStats:
    """Aggregated trade statistics and edge-case flags."""

    total_trades: int
    wins: int
    losses: int
    win_rate_pct: float | None
    gross_profit: Decimal | None
    gross_loss: Decimal | None
    net_pnl: Decimal | None
    profit_factor: float | None
    expectancy: Decimal | None
    avg_win: Decimal | None
    avg_loss: Decimal | None
    payoff_ratio: float | None
    avg_holding_period: float | None
    flags: list[str] = field(default_factory=list)


def compute_trade_stats(trades: Sequence[Trade]) -> TradeStats:
    """Compute trade-level statistics following the zero/no-loss edge-case policy."""
    total = len(trades)
    if total == 0:
        return TradeStats(
            total_trades=0,
            wins=0,
            losses=0,
            win_rate_pct=None,
            gross_profit=None,
            gross_loss=None,
            net_pnl=None,
            profit_factor=None,
            expectancy=None,
            avg_win=None,
            avg_loss=None,
            payoff_ratio=None,
            avg_holding_period=None,
            flags=["no_trades"],
        )

    win_trades = [t for t in trades if t.net_pnl > 0]
    loss_trades = [t for t in trades if t.net_pnl < 0]
    wins = len(win_trades)
    losses = len(loss_trades)

    net_profit = sum((t.net_pnl for t in win_trades), Decimal("0.00"))
    net_loss = sum((t.net_pnl for t in loss_trades), Decimal("0.00"))
    gross_profit = sum(
        (t.gross_pnl for t in trades if t.gross_pnl > 0), Decimal("0.00")
    )
    gross_loss = sum(
        (t.gross_pnl for t in trades if t.gross_pnl < 0), Decimal("0.00")
    )
    net_pnl = sum((t.net_pnl for t in trades), Decimal("0.00"))

    win_rate_pct = (wins / float(total)) * 100.0
    expectancy = net_pnl / Decimal(total)
    avg_holding_period = sum(t.holding_bars for t in trades) / float(total)

    avg_win = (net_profit / Decimal(wins)) if wins > 0 else None
    avg_loss = (net_loss / Decimal(losses)) if losses > 0 else None

    flags: list[str] = []
    if losses == 0:
        profit_factor: float | None = None
        payoff_ratio: float | None = None
        flags.append("no_losses")
    else:
        abs_loss = abs(net_loss)
        profit_factor = float(net_profit / abs_loss)
        if avg_win is not None and avg_loss is not None and avg_loss != 0:
            payoff_ratio = float(avg_win / abs(avg_loss))
        else:
            payoff_ratio = 0.0

    return TradeStats(
        total_trades=total,
        wins=wins,
        losses=losses,
        win_rate_pct=win_rate_pct,
        gross_profit=gross_profit,
        gross_loss=gross_loss,
        net_pnl=net_pnl,
        profit_factor=profit_factor,
        expectancy=expectancy,
        avg_win=avg_win,
        avg_loss=avg_loss,
        payoff_ratio=payoff_ratio,
        avg_holding_period=avg_holding_period,
        flags=flags,
    )
