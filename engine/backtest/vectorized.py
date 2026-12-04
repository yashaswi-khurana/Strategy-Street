"""Vectorized single-stock backtest engine with next-bar execution."""

from __future__ import annotations

from collections.abc import Callable
from decimal import Decimal
from typing import Any, cast

import numpy as np
import pandas as pd

from sdk import BaseStrategy, execute_strategy, validate_input_frame

from .confidence import ConfidenceContext, ConfidenceProvider
from .execution import ExecutionSimulator
from .stop_policy import atr_series, atr_value
from .types import BacktestConfig, BacktestResult, SizingRule

_CANCEL_POLL_INTERVAL = 10_000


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
) -> BacktestResult:
    """Run a deterministic single-stock vectorized backtest."""
    cfg = config or BacktestConfig()
    if cfg.signal_lag_bars < 0:
        raise ValueError(
            f"signal_lag_bars must be non-negative, got {cfg.signal_lag_bars}"
        )

    validate_input_frame(df)
    out_df = execute_strategy(strategy, df)

    n_bars = len(out_df)
    raw_signals = out_df["signal"].to_numpy(dtype=np.int64)
    opens = out_df["open"].to_numpy(dtype=np.float64)
    closes = out_df["close"].to_numpy(dtype=np.float64)
    highs = out_df["high"].to_numpy(dtype=np.float64)
    lows = out_df["low"].to_numpy(dtype=np.float64)
    volumes = out_df["volume"].to_numpy(dtype=np.int64)
    atr_values = atr_series(out_df) if cfg.stop_policy is not None else None
    ts_list = pd.DatetimeIndex(out_df["bucket_time"]).to_pydatetime().tolist()
    ts_iso = [t.isoformat() for t in ts_list]

    sim = ExecutionSimulator(cfg, ts_list, ts_iso)

    for i in range(n_bars):
        if cancel_check is not None and i % _CANCEL_POLL_INTERVAL == 0:
            if cancel_check():
                return sim.cancelled_result()

        raw_signal = int(raw_signals[i])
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
                    bar=cast(dict[str, Any], out_df.iloc[i].to_dict()),
                )
            )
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
                cast(dict[str, Any], out_df.iloc[i].to_dict())
                if cfg.stop_policy is not None
                else None
            ),
        )

    indicator_series: dict[str, list[dict[str, Any]]] = {}
    if include_series:
        ind_cols = list(
            dict.fromkeys([*strategy.plot_overlays, *strategy.plot_subcharts])
        )
        indicator_series = _extract_indicator_series(out_df, ts_iso, ind_cols)

    final_close = Decimal(str(closes[-1])) if n_bars > 0 else Decimal("0")
    return sim.finalize(
        final_close=final_close,
        indicator_series=indicator_series,
        include_series=include_series,
    )
