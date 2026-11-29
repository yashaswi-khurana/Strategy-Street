"""Vectorized single-stock backtest engine with next-bar execution."""

from __future__ import annotations

from collections.abc import Callable
from dataclasses import dataclass
from datetime import datetime
from decimal import ROUND_FLOOR, Decimal
from typing import Any

import numpy as np
import pandas as pd

from costs import (
    Charges,
    Side,
    apply_participation_cap,
    charges_for,
    fill_price,
    money,
)
from metrics import Trade
from metrics import compute as compute_metrics
from sandbox import RULES_VERSION
from sdk import BaseStrategy, execute_strategy, validate_input_frame

from .types import BacktestConfig, BacktestResult, SizingRule

_CANCEL_POLL_INTERVAL = 10_000


@dataclass
class _OpenPosition:
    side: Side
    qty: int
    entry_bar: int
    entry_time: datetime
    entry_price: Decimal
    entry_charges: Charges


def _desired_qty(
    config: BacktestConfig,
    ref_price: Decimal,
    current_equity: Decimal,
) -> int:
    if ref_price <= 0:
        return 0
    if config.sizing_rule is SizingRule.FIXED_CAPITAL:
        budget = min(config.sizing_value, current_equity)
        if budget <= 0:
            return 0
        return int((budget / ref_price).to_integral_value(rounding=ROUND_FLOOR))
    if config.sizing_rule is SizingRule.PCT_EQUITY:
        budget = current_equity * config.sizing_value
        if budget <= 0:
            return 0
        return int((budget / ref_price).to_integral_value(rounding=ROUND_FLOOR))
    # FIXED_QTY
    return max(0, int(config.sizing_value))


def _close_position(
    pos: _OpenPosition,
    exit_bar: int,
    exit_time: datetime,
    ref_exit_price: Decimal,
    config: BacktestConfig,
) -> Trade:
    exit_side = Side.SELL if pos.side is Side.BUY else Side.BUY
    exit_px = fill_price(
        exit_side, ref_exit_price, config.tick_size, config.slippage_model
    )
    exit_charges = charges_for(
        exit_side,
        config.segment,
        exit_px * Decimal(pos.qty),
        config.cost_config,
    )
    if pos.side is Side.BUY:
        gross_pnl = money((exit_px - pos.entry_price) * Decimal(pos.qty))
    else:
        gross_pnl = money((pos.entry_price - exit_px) * Decimal(pos.qty))

    total_charges = money(pos.entry_charges.total() + exit_charges.total())
    net_pnl = money(gross_pnl - total_charges)

    return Trade(
        entry_time=pos.entry_time,
        exit_time=exit_time,
        side=pos.side.value,
        qty=pos.qty,
        entry_price=pos.entry_price,
        exit_price=exit_px,
        gross_pnl=gross_pnl,
        charges=total_charges,
        net_pnl=net_pnl,
        holding_bars=max(1, exit_bar - pos.entry_bar),
        is_win=net_pnl > 0,
    )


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
    if cfg.signal_lag_bars > 0:
        exec_signals = np.zeros(n_bars, dtype=np.int64)
        if cfg.signal_lag_bars < n_bars:
            exec_signals[cfg.signal_lag_bars :] = raw_signals[: -cfg.signal_lag_bars]
    else:
        exec_signals = raw_signals

    opens = out_df["open"].to_numpy(dtype=np.float64)
    closes = out_df["close"].to_numpy(dtype=np.float64)
    volumes = out_df["volume"].to_numpy(dtype=np.int64)
    ts_list = [pd.Timestamp(t).to_pydatetime() for t in out_df["bucket_time"]]
    ts_iso = [t.isoformat() for t in ts_list]

    limitations: list[str] = []
    if cfg.allow_short:
        limitations.append("short_margin_and_borrow_not_modeled")

    realized_equity = money(cfg.initial_capital)
    equity_vals: list[Decimal] = []
    trades: list[Trade] = []
    pos: _OpenPosition | None = None

    def _enter(side: Side, bar_idx: int, ref_open: Decimal, bar_vol: int) -> None:
        nonlocal pos
        desired = _desired_qty(cfg, ref_open, realized_equity)
        if desired <= 0:
            return
        filled = apply_participation_cap(desired, bar_vol, cfg.participation_cap_pct)
        if filled < desired and "participation_cap_clipped" not in limitations:
            limitations.append("participation_cap_clipped")
        if filled <= 0:
            return

        entry_px = fill_price(side, ref_open, cfg.tick_size, cfg.slippage_model)
        entry_ch = charges_for(
            side, cfg.segment, entry_px * Decimal(filled), cfg.cost_config
        )
        pos = _OpenPosition(
            side=side,
            qty=filled,
            entry_bar=bar_idx,
            entry_time=ts_list[bar_idx],
            entry_price=entry_px,
            entry_charges=entry_ch,
        )

    for i in range(n_bars):
        if cancel_check is not None and i % _CANCEL_POLL_INTERVAL == 0:
            if cancel_check():
                return BacktestResult(
                    status="cancelled",
                    metrics=None,
                    trades=[],
                    equity=[],
                    drawdown=[],
                    indicator_series={},
                    meta={
                        "rules_version": RULES_VERSION,
                        "cost_config_version": cfg.cost_config.version,
                        "signal_lag_bars": cfg.signal_lag_bars,
                        "timeframe": cfg.timeframe,
                        "bars": n_bars,
                        "from": ts_iso[0],
                        "to": ts_iso[-1],
                        "limitations": limitations,
                        "indicative": cfg.allow_short,
                    },
                    max_result_bytes=cfg.max_result_bytes,
                )

        sig = int(exec_signals[i])
        ref_open = Decimal(str(opens[i]))
        ref_close = Decimal(str(closes[i]))
        bar_vol = max(0, int(volumes[i]))

        if pos is None:
            if sig == 1:
                _enter(Side.BUY, i, ref_open, bar_vol)
            elif sig == -1 and cfg.allow_short:
                _enter(Side.SELL, i, ref_open, bar_vol)
        else:
            if pos.side is Side.BUY and sig == -1:
                trade = _close_position(pos, i, ts_list[i], ref_open, cfg)
                trades.append(trade)
                realized_equity = money(realized_equity + trade.net_pnl)
                pos = None
                if cfg.allow_short:
                    _enter(Side.SELL, i, ref_open, bar_vol)
            elif pos.side is Side.SELL and sig == 1:
                trade = _close_position(pos, i, ts_list[i], ref_open, cfg)
                trades.append(trade)
                realized_equity = money(realized_equity + trade.net_pnl)
                pos = None
                _enter(Side.BUY, i, ref_open, bar_vol)

        if pos is None:
            equity_vals.append(realized_equity)
        else:
            if pos.side is Side.BUY:
                unrealized = (ref_close - pos.entry_price) * Decimal(pos.qty)
            else:
                unrealized = (pos.entry_price - ref_close) * Decimal(pos.qty)
            bar_eq = money(realized_equity - pos.entry_charges.total() + unrealized)
            equity_vals.append(bar_eq)

    # Close any open position at final bar close so equity[-1] == initial + sum(net_pnl)
    if pos is not None:
        last_idx = n_bars - 1
        final_close = Decimal(str(closes[last_idx]))
        trade = _close_position(pos, last_idx, ts_list[last_idx], final_close, cfg)
        trades.append(trade)
        realized_equity = money(realized_equity + trade.net_pnl)
        equity_vals[last_idx] = realized_equity
        if "open_position_closed_at_end" not in limitations:
            limitations.append("open_position_closed_at_end")

    eq_float = np.array([float(v) for v in equity_vals], dtype=np.float64)
    eq_series = pd.Series(eq_float, index=pd.DatetimeIndex(ts_list), dtype=np.float64)

    peaks = np.maximum.accumulate(eq_float)
    with np.errstate(divide="ignore", invalid="ignore"):
        dd_float = np.where(peaks > 0.0, (peaks - eq_float) / peaks * 100.0, 0.0)
    dd_float = np.where(np.isfinite(dd_float), dd_float, 0.0)

    equity_out = [
        {"ts": ts_iso[i], "value": float(equity_vals[i])} for i in range(n_bars)
    ]
    drawdown_out = [
        {"ts": ts_iso[i], "value": round(float(dd_float[i]), 4)} for i in range(n_bars)
    ]

    ind_cols = list(dict.fromkeys([*strategy.plot_overlays, *strategy.plot_subcharts]))
    indicator_series = _extract_indicator_series(out_df, ts_iso, ind_cols)

    metrics = compute_metrics(
        trades=trades, equity=eq_series, bars_per_year=cfg.timeframe
    )

    return BacktestResult(
        status="ok",
        metrics=metrics,
        trades=trades,
        equity=equity_out,
        drawdown=drawdown_out,
        indicator_series=indicator_series,
        meta={
            "rules_version": RULES_VERSION,
            "cost_config_version": cfg.cost_config.version,
            "signal_lag_bars": cfg.signal_lag_bars,
            "timeframe": cfg.timeframe,
            "bars": n_bars,
            "from": ts_iso[0],
            "to": ts_iso[-1],
            "limitations": limitations,
            "indicative": cfg.allow_short,
        },
        max_result_bytes=cfg.max_result_bytes,
    )
