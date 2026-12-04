"""Single-stock backtest engines (vectorized, event-driven, walk-forward)."""

from .event_driven import HistoryView, ReadOnlyBar
from .event_driven import run as run_event_driven
from .execution import ExecutionSimulator
from .param_grid import expand_param_grid, parse_grid_args, rank_results
from .portfolio import (
    PortfolioConfig,
    PortfolioResult,
    PortfolioTrade,
    run_portfolio,
    validate_portfolio_result_schema,
)
from .types import (
    BACKTEST_RESULT_SCHEMA,
    BacktestConfig,
    BacktestResult,
    BacktestStatus,
    SizingRule,
    validate_backtest_result_schema,
)
from .vectorized import run
from .walkforward import (
    WalkForwardResult,
    compute_degradation,
    compute_overfit_flag,
    run_walkforward,
    split,
)

__all__ = [
    "BACKTEST_RESULT_SCHEMA",
    "BacktestConfig",
    "BacktestResult",
    "BacktestStatus",
    "ExecutionSimulator",
    "HistoryView",
    "PortfolioConfig",
    "PortfolioResult",
    "PortfolioTrade",
    "ReadOnlyBar",
    "SizingRule",
    "WalkForwardResult",
    "compute_degradation",
    "compute_overfit_flag",
    "expand_param_grid",
    "parse_grid_args",
    "rank_results",
    "run",
    "run_event_driven",
    "run_portfolio",
    "run_walkforward",
    "split",
    "validate_backtest_result_schema",
    "validate_portfolio_result_schema",
]
