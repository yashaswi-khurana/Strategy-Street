"""Orchestrator combining trade stats, equity curve, drawdown, and ratios."""

from __future__ import annotations

from collections.abc import Sequence

import pandas as pd

from .drawdown import compute_drawdown
from .equity import compute_exposure_pct, compute_returns, compute_turnover
from .ratios import (
    compute_cagr,
    compute_calmar,
    compute_sharpe,
    compute_sortino,
)
from .trade_stats import compute_trade_stats
from .types import Metrics, Trade, bars_per_year_for


def _compute_daily_sharpe(equity: pd.Series, rf: float) -> float | None:
    if len(equity) < 2 or not isinstance(equity.index, pd.DatetimeIndex):
        return None
    daily_eq = equity.resample("1D").last().dropna()
    if len(daily_eq) < 3:
        return None
    daily_rets = compute_returns(daily_eq)
    sharpe, _ = compute_sharpe(daily_rets, ann_factor=252, rf=rf)
    return sharpe


def compute(
    trades: Sequence[Trade],
    equity: pd.Series,
    bars_per_year: int | str = 375 * 252,
    rf: float = 0.0,
) -> Metrics:
    """Compute the full quantitative Metrics suite from trades and equity curve."""
    ann_factor = bars_per_year_for(bars_per_year)
    tstats = compute_trade_stats(trades)

    if tstats.total_trades == 0:
        return Metrics(
            total_trades=0,
            wins=0,
            losses=0,
            win_rate_pct=None,
            gross_profit=None,
            gross_loss=None,
            net_pnl=None,
            return_pct=None,
            profit_factor=None,
            expectancy=None,
            avg_win=None,
            avg_loss=None,
            payoff_ratio=None,
            max_drawdown_pct=None,
            max_drawdown_duration_days=None,
            sharpe=None,
            daily_sharpe=None,
            sortino=None,
            calmar=None,
            cagr=None,
            avg_holding_period=None,
            exposure_pct=None,
            turnover=None,
            ann_factor=ann_factor,
            flags=["no_trades"],
        )

    flags: list[str] = list(tstats.flags)

    returns = compute_returns(equity)
    dd = compute_drawdown(equity)
    sharpe, sharpe_flags = compute_sharpe(returns, ann_factor=ann_factor, rf=rf)
    flags.extend(sharpe_flags)
    daily_sharpe = _compute_daily_sharpe(equity, rf=rf)
    sortino = compute_sortino(returns, ann_factor=ann_factor, rf=rf)
    cagr = compute_cagr(equity)
    calmar = compute_calmar(cagr, dd.max_drawdown_pct)

    return_pct: float | None = None
    if len(equity) >= 1 and float(equity.iloc[0]) > 0.0:
        initial = float(equity.iloc[0])
        final = float(equity.iloc[-1])
        return_pct = ((final - initial) / initial) * 100.0

    exposure_pct = compute_exposure_pct(trades, total_bars=len(equity))
    turnover = compute_turnover(trades)

    dedup_flags = list(dict.fromkeys(flags))
    return Metrics(
        total_trades=tstats.total_trades,
        wins=tstats.wins,
        losses=tstats.losses,
        win_rate_pct=tstats.win_rate_pct,
        gross_profit=tstats.gross_profit,
        gross_loss=tstats.gross_loss,
        net_pnl=tstats.net_pnl,
        return_pct=return_pct,
        profit_factor=tstats.profit_factor,
        expectancy=tstats.expectancy,
        avg_win=tstats.avg_win,
        avg_loss=tstats.avg_loss,
        payoff_ratio=tstats.payoff_ratio,
        max_drawdown_pct=dd.max_drawdown_pct,
        max_drawdown_duration_days=dd.max_drawdown_duration_days,
        sharpe=sharpe,
        daily_sharpe=daily_sharpe,
        sortino=sortino,
        calmar=calmar,
        cagr=cagr,
        avg_holding_period=tstats.avg_holding_period,
        exposure_pct=exposure_pct,
        turnover=turnover,
        ann_factor=ann_factor,
        flags=dedup_flags,
    )
