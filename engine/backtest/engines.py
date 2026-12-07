"""Backtest engine registry: default, bar-by-bar, backtrader, and zipline.

The default and bar-by-bar engines live in-tree.  The third-party engines are
optional extras so the base install stays light; selecting one without its
dependency raises :class:`EngineUnavailableError` with the install hint.
"""

from __future__ import annotations

from collections.abc import Callable, Sequence
from datetime import datetime
from decimal import Decimal
from typing import Any, Literal, cast

import numpy as np
import pandas as pd

from metrics import Trade
from metrics import compute as compute_metrics
from sandbox import RULES_VERSION

from .types import BacktestConfig, BacktestResult

EngineName = Literal["default", "bar-by-bar", "backtrader", "zipline"]

ENGINE_NAMES: tuple[str, ...] = ("default", "bar-by-bar", "backtrader", "zipline")
_ALIASES = {
    "vectorized": "default",
    "event-driven": "bar-by-bar",
    "event_driven": "bar-by-bar",
    "bar_by_bar": "bar-by-bar",
}


class EngineUnavailableError(RuntimeError):
    """Raised when the selected engine's optional dependency is missing."""


def normalize_engine(raw: str | None) -> EngineName:
    """Canonicalize an engine name; empty means the default vectorized engine."""
    key = (raw or "default").strip().lower().replace("_", "-")
    key = _ALIASES.get(key, key)
    if key not in ENGINE_NAMES:
        raise ValueError(
            f"Unknown backtest engine {raw!r}; expected one of {ENGINE_NAMES}"
        )
    return cast(EngineName, key)


def run_engine(
    engine: str | None,
    df: pd.DataFrame,
    strategy: Any,
    config: BacktestConfig | None = None,
    *,
    cancel_check: Callable[[], bool] | None = None,
    hybrid_policy: Any = None,
    rl_runtime: Any = None,
    symbol: str = "ASSET",
) -> BacktestResult:
    """Dispatch a backtest to the selected engine.

    ``hybrid_policy`` and ``rl_runtime`` are honored by the default engine only;
    the other engines run the deterministic strategy signal.
    """
    name = normalize_engine(engine)
    if name == "default":
        from .vectorized import run as run_vectorized

        return run_vectorized(
            df,
            strategy,
            config,
            cancel_check=cancel_check,
            hybrid_policy=hybrid_policy,
            rl_runtime=rl_runtime,
        )
    if name == "bar-by-bar":
        from .event_driven import run as run_event_driven

        return run_event_driven(df, strategy, config, cancel_check=cancel_check)
    if name == "backtrader":
        from .engines_backtrader import run as run_backtrader

        return run_backtrader(df, strategy, config, cancel_check=cancel_check)
    from .engines_zipline import run as run_zipline

    return run_zipline(
        df, strategy, config, cancel_check=cancel_check, symbol=symbol
    )


def strategy_signal_series(df: pd.DataFrame, strategy: Any) -> np.ndarray:
    """Return signal per bar, preferring vectorized generation with causal fallback."""
    from sdk.validator import execute_strategy

    try:
        out = execute_strategy(strategy, df)
        return out["signal"].to_numpy(dtype=np.int64)
    except NotImplementedError:  # event-driven-only strategy
        return _causal_signal_series(df, strategy)


def _causal_signal_series(df: pd.DataFrame, strategy: Any) -> np.ndarray:
    from sdk.validator import validate_input_frame

    from .event_driven import (
        _DEFAULT_HISTORY_TAIL,
        HistoryView,
        ReadOnlyBar,
        _normalize_signal,
    )

    validate_input_frame(df)
    n_bars = len(df)
    warmup = strategy.warmup_bars
    max_window = warmup + _DEFAULT_HISTORY_TAIL
    out = np.zeros(n_bars, dtype=np.int64)
    strategy.on_start()
    try:
        for i in range(warmup, n_bars):
            hist = HistoryView.from_dataframe(df.iloc[max(0, i - max_window):i])
            bar = ReadOnlyBar.from_series(df.iloc[i])
            out[i] = _normalize_signal(strategy.on_bar(bar, hist), i)
    finally:
        strategy.on_stop()
    return out


def build_result(
    *,
    engine: EngineName | str,
    trades: Sequence[Trade],
    equity_values: Sequence[Decimal | float],
    timestamps: Sequence[datetime],
    config: BacktestConfig,
    limitations: Sequence[str] = (),
    extra_meta: dict[str, Any] | None = None,
) -> BacktestResult:
    """Build a schema-compatible result from an external engine's ledger."""
    if len(equity_values) != len(timestamps):
        raise ValueError(
            "equity_values and timestamps must have equal length, got "
            f"{len(equity_values)} and {len(timestamps)}"
        )
    n_bars = len(timestamps)
    ts_iso = [t.isoformat() for t in timestamps]
    eq_float = np.array([float(v) for v in equity_values], dtype=np.float64)
    equity = pd.Series(
        eq_float,
        index=pd.DatetimeIndex(cast(Any, timestamps)),
        dtype=np.float64,
    )
    peaks = np.maximum.accumulate(eq_float) if n_bars > 0 else eq_float
    with np.errstate(divide="ignore", invalid="ignore"):
        drawdown = np.where(peaks > 0.0, (peaks - eq_float) / peaks * 100.0, 0.0)
    drawdown = np.where(np.isfinite(drawdown), drawdown, 0.0)

    return BacktestResult(
        status="ok",
        metrics=compute_metrics(
            trades=list(trades), equity=equity, bars_per_year=config.timeframe
        ),
        trades=list(trades),
        equity=[
            {"ts": ts_iso[i], "value": float(equity_values[i])}
            for i in range(n_bars)
        ],
        drawdown=[
            {"ts": ts_iso[i], "value": round(float(drawdown[i]), 4)}
            for i in range(n_bars)
        ],
        indicator_series={},
        meta={
            "engine": str(engine),
            "rules_version": RULES_VERSION,
            "cost_config_version": config.cost_config.version,
            "timeframe": config.timeframe,
            "bars": n_bars,
            "from": ts_iso[0] if ts_iso else None,
            "to": ts_iso[-1] if ts_iso else None,
            "limitations": list(limitations),
            **(extra_meta or {}),
        },
    )


def cancelled_result(engine: EngineName | str) -> BacktestResult:
    """Empty cancelled result; the worker reports cancellation separately."""
    return BacktestResult(
        status="cancelled",
        metrics=None,
        trades=[],
        equity=[],
        drawdown=[],
        indicator_series={},
        meta={"engine": str(engine)},
    )
