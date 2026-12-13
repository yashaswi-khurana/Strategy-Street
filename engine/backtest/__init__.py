"""Single-stock backtest engines (vectorized, event-driven, walk-forward)."""

from .addon import (
    AddOnContext,
    AddOnDecision,
    AddOnPolicy,
    RiskOfRuinReport,
    risk_of_ruin_from_trades,
    simulate_risk_of_ruin,
)
from .engines import (
    ENGINE_NAMES,
    EngineUnavailableError,
    normalize_engine,
    run_engine,
)
from .event_driven import HistoryView, ReadOnlyBar
from .event_driven import run as run_event_driven
from .execution import ExecutionSimulator
from .fno import (
    ContractMaster,
    DerivativeContract,
    MarginModel,
    affordable_lots,
    floor_quantity,
    round_to_lot,
    round_to_tick,
)
from .hybrid import HybridPolicy
from .param_grid import expand_param_grid, parse_grid_args, rank_results
from .portfolio import (
    PortfolioConfig,
    PortfolioResult,
    PortfolioTrade,
    run_portfolio,
    validate_portfolio_result_schema,
)
from .robustness import (
    bootstrap_trade_sequence,
    parameter_sensitivity,
    run_robustness,
)
from .stop_eval import StopComparison, StopComparisonRow, compare_stop_policies
from .stop_policy import ATRStop, FixedPctStop, ProbabilisticStop, StopPolicy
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
    "AddOnContext",
    "AddOnDecision",
    "AddOnPolicy",
    "BACKTEST_RESULT_SCHEMA",
    "BacktestConfig",
    "BacktestResult",
    "ATRStop",
    "BacktestStatus",
    "ContractMaster",
    "DerivativeContract",
    "ENGINE_NAMES",
    "EngineUnavailableError",
    "ExecutionSimulator",
    "FixedPctStop",
    "HistoryView",
    "HybridPolicy",
    "MarginModel",
    "PortfolioConfig",
    "PortfolioResult",
    "PortfolioTrade",
    "ProbabilisticStop",
    "ReadOnlyBar",
    "RiskOfRuinReport",
    "SizingRule",
    "StopComparison",
    "StopComparisonRow",
    "StopPolicy",
    "WalkForwardResult",
    "bootstrap_trade_sequence",
    "compute_degradation",
    "compare_stop_policies",
    "affordable_lots",
    "compute_overfit_flag",
    "floor_quantity",
    "expand_param_grid",
    "parse_grid_args",
    "parameter_sensitivity",
    "rank_results",
    "normalize_engine",
    "run",
    "run_engine",
    "run_event_driven",
    "risk_of_ruin_from_trades",
    "round_to_lot",
    "round_to_tick",
    "run_portfolio",
    "run_robustness",
    "run_walkforward",
    "simulate_risk_of_ruin",
    "split",
    "validate_backtest_result_schema",
    "validate_portfolio_result_schema",
]
