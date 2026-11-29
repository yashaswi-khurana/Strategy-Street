"""Quantitative performance metrics engine for Strategy Street."""

from .compute import compute
from .drawdown import DrawdownStats, compute_drawdown
from .equity import (
    build_equity_curve,
    compute_exposure_pct,
    compute_returns,
    compute_turnover,
)
from .ratios import (
    compute_cagr,
    compute_calmar,
    compute_sharpe,
    compute_sortino,
)
from .trade_stats import TradeStats, compute_trade_stats
from .types import (
    METRICS_SCHEMA,
    TIMEFRAME_BARS_PER_YEAR,
    Metrics,
    Trade,
    bars_per_year_for,
    validate_metrics_schema,
)

__all__ = [
    "DrawdownStats",
    "METRICS_SCHEMA",
    "Metrics",
    "TIMEFRAME_BARS_PER_YEAR",
    "Trade",
    "TradeStats",
    "bars_per_year_for",
    "build_equity_curve",
    "compute",
    "compute_cagr",
    "compute_calmar",
    "compute_drawdown",
    "compute_exposure_pct",
    "compute_returns",
    "compute_sharpe",
    "compute_sortino",
    "compute_trade_stats",
    "compute_turnover",
    "validate_metrics_schema",
]
