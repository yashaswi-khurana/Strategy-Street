"""Vectorized single-stock backtest engine with next-bar execution."""

from __future__ import annotations

from collections.abc import Callable
from decimal import Decimal
from typing import Any, cast

import numpy as np
import pandas as pd

from rl.runtime import RLRuntime
from sdk import BaseStrategy, execute_strategy, validate_input_frame

from .confidence import ConfidenceContext, ConfidenceProvider
from .execution import ExecutionSimulator
from .hybrid import HybridPolicy
from .stop_policy import atr_series, atr_value
from .types import BacktestConfig, BacktestResult, SizingRule

_CANCEL_POLL_INTERVAL = 100


def _numeric_feature_matrix(df: pd.DataFrame) -> np.ndarray:
    """Precompute a numeric row matrix matching ``build_state_vector`` semantics.

    A row of a mixed-dtype frame coerces non-numeric cells (timestamps, text)
    to 0.0. Doing that conversion once per frame avoids a per-bar
    ``pd.to_numeric`` call in the RL hot loop.
    """
    matrix = np.zeros((len(df), df.shape[1]), dtype=np.float64)
    for col_idx, column in enumerate(df.columns):
        dtype = df[column].dtype
        if pd.api.types.is_numeric_dtype(dtype) or pd.api.types.is_bool_dtype(
            dtype
        ):
            values = pd.to_numeric(df[column], errors="coerce").fillna(0.0)
            matrix[:, col_idx] = values.to_numpy(dtype=np.float64)
    return matrix


def _extract_indicator_series(
    out_df: pd.DataFrame,
    timestamps: list[str],
    columns: list[str],
) -> dict[str, list[dict[str, Any]]]:
    series_map: dict[str, list[dict[str, Any]]] = {}
    for col in columns:
        if col not in out_df.columns:
            continue
        vals = out_df[col].to_numpy(dtype=np.float64)
        series_map[col] = [
            {
                "ts": timestamps[i],
                "value": float(vals[i]) if np.isfinite(vals[i]) else None,
            }
            for i in range(len(timestamps))
        ]
    return series_map


def run(
    df: pd.DataFrame,
    strategy: BaseStrategy,
    config: BacktestConfig | None = None,
    cancel_check: Callable[[], bool] | None = None,
    *,
    include_series: bool = True,
    confidence_provider: ConfidenceProvider | None = None,
    hybrid_policy: HybridPolicy | None = None,
    rl_runtime: RLRuntime | None = None,
    warmup_rows: int = 0,
) -> BacktestResult:
    """Run a deterministic single-stock vectorized backtest.

    ``warmup_rows`` supplies leading rows to the strategy for indicator
    warm-up; execution and result timestamps cover only the remaining rows.
    """
    cfg = config or BacktestConfig()
    if cfg.signal_lag_bars < 1:
        raise ValueError(
            f"signal_lag_bars must be >= 1, got {cfg.signal_lag_bars}"
        )

    validate_input_frame(df)
    if warmup_rows < 0 or warmup_rows >= len(df):
        raise ValueError(
            f"warmup_rows must be in [0, bar count), got {warmup_rows}"
        )
    out_df = execute_strategy(strategy, df)
    exec_df = df.iloc[warmup_rows:].reset_index(drop=True)
    out_exec = out_df.iloc[warmup_rows:].reset_index(drop=True)

    n_bars = len(exec_df)
    raw_signals = out_exec["signal"].to_numpy(dtype=np.int64)
    opens = exec_df["open"].to_numpy(dtype=np.float64)
    closes = exec_df["close"].to_numpy(dtype=np.float64)
    highs = exec_df["high"].to_numpy(dtype=np.float64)
    lows = exec_df["low"].to_numpy(dtype=np.float64)
    volumes = exec_df["volume"].to_numpy(dtype=np.int64)
    atr_values = atr_series(df) if cfg.stop_policy is not None else None
    if atr_values is not None:
        atr_values = atr_values.iloc[warmup_rows:].reset_index(drop=True)
    ts_list = pd.DatetimeIndex(exec_df["bucket_time"]).to_pydatetime().tolist()
    ts_iso = [t.isoformat() for t in ts_list]

    sim = ExecutionSimulator(cfg, ts_list, ts_iso)
    hybrid_counts = {"buy": 0, "hold": 0, "sell": 0}
    # Per the blend rule, rl_weight=0 means "RL ignored entirely". Skip the
    # runtime so a zero-weight backtest costs the same as a plain strategy run,
    # even when learning was left enabled.
    active_runtime = (
        rl_runtime
        if rl_runtime is not None and rl_runtime.rl_weight > 0.0
        else None
    )
    rl_features = (
        _numeric_feature_matrix(out_exec) if active_runtime is not None else None
    )

    for i in range(n_bars):
        trades_before = len(sim.trades)
        if cancel_check is not None and i % _CANCEL_POLL_INTERVAL == 0:
            if cancel_check():
                return sim.cancelled_result()

        raw_signal = int(raw_signals[i])
        size_fraction = 1.0
        confidence: float | None = None
        if (
            cfg.sizing_rule is SizingRule.CONFIDENCE_SCALED
            and confidence_provider is not None
            and raw_signal != 0
        ):
            confidence = confidence_provider.confidence(
                ConfidenceContext(
                    bar_index=i,
                    timestamp=ts_list[i],
                    bar=cast(dict[str, Any], out_exec.iloc[i].to_dict()),
                )
            )
        stop_distance_pct: float | None = None
        take_profit_pct: float | None = None
        if active_runtime is not None and rl_features is not None:
            snapshot = sim.position_snapshot()
            runtime_decision = active_runtime.decide(
                features=rl_features[i],
                strategy_signal=raw_signal,
                has_position=bool(snapshot["has_position"]),
                qty_fraction=float(snapshot["qty_fraction"]),
                stop_distance=float(snapshot["stop_distance"]),
                cash_fraction=float(snapshot["cash_fraction"]),
                drawdown=float(snapshot["drawdown"]),
                time_fraction=i / max(1, n_bars - 1),
                confidence=float(confidence) if confidence is not None else 1.0,
                last_reward=active_runtime.last_reward,
            )
            raw_signal = runtime_decision.signal
            size_fraction = runtime_decision.size_fraction
            stop_distance_pct = runtime_decision.stop_distance_pct
            take_profit_pct = runtime_decision.take_profit_pct
            hybrid_counts[
                "buy"
                if raw_signal > 0
                else "sell"
                if raw_signal < 0
                else "hold"
            ] += 1

        if hybrid_policy is not None:
            snapshot = sim.position_snapshot()
            decision = hybrid_policy.decide(
                strategy_signal=raw_signal,
                features=out_exec.iloc[i],
                has_position=bool(snapshot["has_position"]),
                can_buy=not bool(snapshot["has_position"]),
                qty_fraction=float(snapshot["qty_fraction"]),
                stop_distance=float(snapshot["stop_distance"]),
                cash_fraction=float(snapshot["cash_fraction"]),
                drawdown=float(snapshot["drawdown"]),
                time_fraction=i / max(1, n_bars - 1),
                confidence=float(confidence) if confidence is not None else 1.0,
            )
            raw_signal = decision.signal
            size_fraction = float(decision.size)
            hybrid_counts[decision.direction] += 1

        sim.on_bar(
            bar_idx=i,
            raw_signal=raw_signal,
            ref_open=float(opens[i]),
            ref_close=float(closes[i]),
            bar_vol=int(volumes[i]),
            confidence=confidence,
            low=float(lows[i]),
            high=float(highs[i]),
            atr=(
                atr_value(atr_values, i)
                if atr_values is not None
                else None
            ),
            stop_context=(
                cast(dict[str, Any], out_exec.iloc[i].to_dict())
                if cfg.stop_policy is not None
                else None
            ),
            size_fraction=size_fraction,
            stop_distance_pct=stop_distance_pct,
            take_profit_pct=take_profit_pct,
        )
        if active_runtime is not None and len(sim.trades) > trades_before:
            trade = sim.trades[-1]
            net_return = float(trade.net_pnl) / max(1.0, float(cfg.initial_capital))
            # Persist once at the end of the run rather than fsync per trade.
            active_runtime.on_trade_closed(net_return, persist=False)

    indicator_series: dict[str, list[dict[str, Any]]] = {}
    if include_series:
        ind_cols = list(
            dict.fromkeys([*strategy.plot_overlays, *strategy.plot_subcharts])
        )
        indicator_series = _extract_indicator_series(out_exec, ts_iso, ind_cols)

    final_close = Decimal(str(closes[-1])) if n_bars > 0 else Decimal("0")
    result = sim.finalize(
        final_close=final_close,
        indicator_series=indicator_series,
        include_series=include_series,
    )
    if hybrid_policy is not None:
        result.meta["hybrid_model_version"] = hybrid_policy.model_version
        result.meta["hybrid_counts"] = dict(hybrid_counts)
        result.meta["hybrid_weights"] = {
            "strategy": hybrid_policy.strategy_weight,
            "rl": hybrid_policy.rl_weight,
        }
    if rl_runtime is not None:
        rl_runtime.save()
        result.meta["rl_runtime"] = {
            "strategy_id": rl_runtime.strategy_id,
            "rl_weight": rl_runtime.rl_weight,
            "learning": rl_runtime.learning,
            "updates": rl_runtime.updates,
            "state_hash": rl_runtime.state_hash,
            "last_reward": rl_runtime.last_reward,
        }
        result.meta["rl_counts"] = dict(hybrid_counts)
    result.meta["engine"] = "default"
    return result
