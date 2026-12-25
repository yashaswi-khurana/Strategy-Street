"""OOS comparison harness for fixed, ATR and probabilistic stops (SS-056).

The probabilistic stop is promoted only if it beats the best baseline on
risk-adjusted OOS performance (Sharpe, or net PnL only when neither side has a
Sharpe). Otherwise the report rejects it, matching the issue's "beats or is
rejected" rule.
"""

from __future__ import annotations

from dataclasses import dataclass, replace
from typing import Any, Mapping

import pandas as pd

from sdk import BaseStrategy

from . import vectorized
from .stop_policy import StopPolicy
from .types import BacktestConfig
from .walkforward import _with_warmup_context, split


@dataclass(frozen=True, slots=True)
class StopComparisonRow:
    """Metrics for one stop policy on the OOS window."""

    name: str
    net_pnl: float
    sharpe: float | None
    max_drawdown_pct: float | None
    stop_out_rate: float
    trades: int

    @property
    def score(self) -> float | None:
        return self.sharpe

    def to_dict(self) -> dict[str, Any]:
        return {
            "name": self.name,
            "net_pnl": self.net_pnl,
            "sharpe": self.sharpe,
            "max_drawdown_pct": self.max_drawdown_pct,
            "stop_out_rate": self.stop_out_rate,
            "trades": self.trades,
            "score": self.score,
        }


@dataclass(frozen=True, slots=True)
class StopComparison:
    """OOS comparison result and the promotion decision."""

    rows: tuple[StopComparisonRow, ...]
    best_baseline: str
    probabilistic_accepted: bool
    reason: str

    def to_dict(self) -> dict[str, Any]:
        return {
            "rows": [row.to_dict() for row in self.rows],
            "best_baseline": self.best_baseline,
            "probabilistic_accepted": self.probabilistic_accepted,
            "reason": self.reason,
        }


def compare_stop_policies(
    df: pd.DataFrame,
    strategy: BaseStrategy,
    policies: Mapping[str, StopPolicy],
    *,
    is_pct: float = 0.7,
    config: BacktestConfig | None = None,
) -> StopComparison:
    """Run each policy on the OOS split and decide whether to accept the model."""
    if not policies:
        raise ValueError("policies must not be empty")
    _, oos = split(df, is_pct=is_pct, folds=1)[0]
    rows: list[StopComparisonRow] = []
    for name, policy in policies.items():
        run_config = replace(config or BacktestConfig(), stop_policy=policy)
        oos_input, warmup_rows = _with_warmup_context(df, oos, strategy)
        result = vectorized.run(
            oos_input, strategy, run_config, warmup_rows=warmup_rows
        )
        if result.metrics is None:
            net_pnl = 0.0
            sharpe = None
            drawdown = None
            trades = 0
        else:
            net_pnl = (
                float(result.metrics.net_pnl)
                if result.metrics.net_pnl is not None
                else 0.0
            )
            sharpe = result.metrics.sharpe
            drawdown = result.metrics.max_drawdown_pct
            trades = result.metrics.total_trades
        stop_rate = float(result.meta.get("stop_out_rate", 0.0))
        rows.append(
            StopComparisonRow(
                name=name,
                net_pnl=net_pnl,
                sharpe=sharpe,
                max_drawdown_pct=drawdown,
                stop_out_rate=stop_rate,
                trades=trades,
            )
        )

    baselines = [row for row in rows if row.name != "probabilistic"]
    probabilistic = next(
        (row for row in rows if row.name == "probabilistic"), None
    )
    if not baselines:
        return StopComparison(
            rows=tuple(rows),
            best_baseline="",
            probabilistic_accepted=False,
            reason="no_baseline",
        )
    if probabilistic is None:
        comparable = [row for row in baselines if row.sharpe is not None]
        best = max(
            comparable or baselines,
            key=lambda row: row.sharpe
            if row.sharpe is not None
            else row.net_pnl,
        )
        return StopComparison(
            rows=tuple(rows),
            best_baseline=best.name,
            probabilistic_accepted=False,
            reason="no_probabilistic_policy",
        )
    if probabilistic.trades == 0:
        comparable = [row for row in baselines if row.sharpe is not None]
        best = max(comparable or baselines, key=lambda row: row.score or 0.0)
        return StopComparison(
            rows=tuple(rows),
            best_baseline=best.name,
            probabilistic_accepted=False,
            reason="rejected_by_gate",
        )

    # Compare like with like: only use Sharpe when both sides have it.
    comparable = [row for row in baselines if row.sharpe is not None]
    if probabilistic.sharpe is not None and comparable:
        best = max(comparable, key=lambda row: row.sharpe or 0.0)
        accepted = probabilistic.sharpe >= (best.sharpe or 0.0)
        return StopComparison(
            rows=tuple(rows),
            best_baseline=best.name,
            probabilistic_accepted=accepted,
            reason="beats_baseline" if accepted else "rejected_by_gate",
        )
    if probabilistic.sharpe is not None and not comparable:
        best = max(baselines, key=lambda row: row.net_pnl)
        accepted = probabilistic.net_pnl >= best.net_pnl
        return StopComparison(
            rows=tuple(rows),
            best_baseline=best.name,
            probabilistic_accepted=accepted,
            reason="beats_baseline" if accepted else "rejected_by_gate",
        )
    if all(row.sharpe is None for row in [*baselines, probabilistic]):
        best = max(baselines, key=lambda row: row.net_pnl)
        accepted = probabilistic.net_pnl >= best.net_pnl
        return StopComparison(
            rows=tuple(rows),
            best_baseline=best.name,
            probabilistic_accepted=accepted,
            reason="beats_baseline" if accepted else "rejected_by_gate",
        )
    best = max(
        comparable or baselines,
        key=lambda row: row.sharpe if row.sharpe is not None else float("-inf"),
    )
    return StopComparison(
        rows=tuple(rows),
        best_baseline=best.name,
        probabilistic_accepted=False,
        reason="incomparable_metrics",
    )
