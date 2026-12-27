"""Shared bar-by-bar execution simulator for vectorized and event-driven backtests."""

from __future__ import annotations

import logging
from collections import deque
from dataclasses import dataclass
from datetime import datetime
from decimal import ROUND_FLOOR, Decimal
from typing import Any, Mapping
from zoneinfo import ZoneInfo

import numpy as np
import pandas as pd

from costs import (
    Side,
    apply_participation_cap,
    charges_for,
    fill_price,
    money,
    schedule_is_effective,
)
from metrics import Metrics, Trade
from metrics import compute as compute_metrics
from sandbox import RULES_VERSION

from .types import BacktestConfig, BacktestResult, SizingRule

logger = logging.getLogger(__name__)

_IST = ZoneInfo("Asia/Kolkata")


def _session_end_flags(timestamps: list[datetime]) -> list[bool]:
    """Mark the last bar of each IST trading day (final bar always ends one)."""
    flags = [False] * len(timestamps)
    for i, ts in enumerate(timestamps):
        if i == len(timestamps) - 1:
            flags[i] = True
        elif ts.tzinfo is not None:
            flags[i] = (
                ts.astimezone(_IST).date()
                != timestamps[i + 1].astimezone(_IST).date()
            )
        else:
            flags[i] = ts.date() != timestamps[i + 1].date()
    return flags


@dataclass
class _OpenPosition:
    side: Side
    qty: int
    entry_bar: int
    entry_time: datetime
    entry_price: Decimal
    entry_charges: Decimal
    stop_price: Decimal | None = None
    take_profit_price: Decimal | None = None


def _desired_qty(
    config: BacktestConfig,
    ref_price: Decimal,
    current_equity: Decimal,
    confidence: float | None = None,
    size_fraction: float = 1.0,
) -> int:
    if ref_price <= 0:
        return 0
    if config.sizing_rule is SizingRule.FIXED_CAPITAL:
        budget = min(config.sizing_value, current_equity)
        if budget <= 0:
            return 0
        return int(
            (budget * Decimal(str(size_fraction)) / ref_price).to_integral_value(
                rounding=ROUND_FLOOR
            )
        )
    if config.sizing_rule is SizingRule.PCT_EQUITY:
        budget = current_equity * config.sizing_value
        if budget <= 0:
            return 0
        return int(
            (budget * Decimal(str(size_fraction)) / ref_price).to_integral_value(
                rounding=ROUND_FLOOR
            )
        )
    if config.sizing_rule is SizingRule.FIXED_QTY:
        scaled = Decimal(str(config.sizing_value)) * Decimal(str(size_fraction))
        return max(
            0,
            int(scaled.to_integral_value(rounding=ROUND_FLOOR)),
        )

    # CONFIDENCE_SCALED. The base budget matches FIXED_CAPITAL, so confidence
    # 1.0 (and a non-binding risk cap) reproduces legacy sizing exactly.
    score = 1.0 if confidence is None else float(confidence)
    if score < config.min_confidence:
        return 0
    base_budget = min(config.sizing_value, current_equity)
    if config.confidence_curve == "linear":
        scaled_budget = base_budget * Decimal(str(score))
    else:
        scaled_budget = base_budget
    position_cap = current_equity * config.max_position_pct
    budget = min(scaled_budget, position_cap, current_equity)
    if budget <= 0:
        return 0

    qty = int((budget / ref_price).to_integral_value(rounding=ROUND_FLOOR))
    risk_budget = current_equity * config.risk_per_trade_pct
    risk_qty = int(
        (
            risk_budget / (ref_price * config.stop_distance_pct)
        ).to_integral_value(rounding=ROUND_FLOOR)
    )
    return max(0, min(qty, risk_qty))


def _trade_event(reason: str, trade: Trade) -> dict[str, Any]:
    """One simulated fill as surfaced by the signal inspector."""
    return {
        "type": "exit",
        "reason": reason,
        "side": trade.side,
        "qty": trade.qty,
        "price": float(trade.exit_price),
        "charges": float(trade.charges),
        "charges_scope": "round_trip",
        "gross_pnl": float(trade.gross_pnl),
        "net_pnl": float(trade.net_pnl),
        "holding_bars": trade.holding_bars,
    }


def _entry_event(pos: _OpenPosition) -> dict[str, Any]:
    """One simulated entry fill (includes the protective levels it armed)."""
    return {
        "type": "entry",
        "reason": "signal",
        "side": pos.side.value,
        "qty": pos.qty,
        "price": float(pos.entry_price),
        "charges": float(pos.entry_charges),
        "charges_scope": "entry",
        "stop_price": float(pos.stop_price) if pos.stop_price is not None else None,
        "take_profit_price": (
            float(pos.take_profit_price) if pos.take_profit_price is not None else None
        ),
    }


def _build_trade(
    pos: _OpenPosition,
    qty: int,
    entry_charge_share: Decimal,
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
        exit_px * Decimal(qty),
        config.cost_config,
    )
    if pos.side is Side.BUY:
        gross_pnl = money((exit_px - pos.entry_price) * Decimal(qty))
    else:
        gross_pnl = money((pos.entry_price - exit_px) * Decimal(qty))

    total_charges = money(entry_charge_share + exit_charges.total())
    net_pnl = money(gross_pnl - total_charges)

    return Trade(
        entry_time=pos.entry_time,
        exit_time=exit_time,
        side=pos.side.value,
        qty=qty,
        entry_price=pos.entry_price,
        exit_price=exit_px,
        gross_pnl=gross_pnl,
        charges=total_charges,
        net_pnl=net_pnl,
        holding_bars=max(1, exit_bar - pos.entry_bar),
        is_win=net_pnl > 0,
    )


class ExecutionSimulator:
    """Deterministic single-position next-bar-open execution simulator.

    Shared by both the vectorized (SS-018) and point-in-time event-driven (SS-019)
    engines so fill, slippage, participation cap, statutory charges, and equity
    accounting cannot drift.
    """

    def __init__(
        self,
        config: BacktestConfig,
        timestamps: list[datetime],
        ts_iso: list[str],
        *,
        trace: bool = False,
    ) -> None:
        if config.signal_lag_bars < 1:
            raise ValueError(
                f"signal_lag_bars must be >= 1, got {config.signal_lag_bars}"
            )
        self.config = config
        self.timestamps = timestamps
        self.ts_iso = ts_iso
        self.n_bars = len(timestamps)
        self.limitations: list[str] = []
        if config.allow_short:
            self.limitations.append("short_margin_and_borrow_not_modeled")
        if timestamps and any(
            not schedule_is_effective(config.cost_config, ts)
            for ts in timestamps
        ):
            self.limitations.append(
                "cost_schedule_not_effective_for_trade_date"
            )
        # shortcut: intraday square-off happens at the last bar's close (~15:30
        # IST), while brokers force MIS square-off around 15:20; upgrade if a
        # finer bar or a broker cut-off clock is modelled.
        self._session_end = (
            _session_end_flags(timestamps) if config.intraday else []
        )

        self.realized_equity: Decimal = money(config.initial_capital)
        self.equity_vals: list[Decimal] = []
        # Running peak of recorded equity so drawdown snapshots are O(1)
        # instead of O(bars). Starts empty to match the original
        # max(equity_vals) semantics.
        self._peak_equity: float = float("-inf")
        self.trades: list[Trade] = []
        self._pos: _OpenPosition | None = None
        self._last_bar_vol = 0
        self._pending: deque[int] = deque([0] * config.signal_lag_bars)
        self._pending_confidence: deque[float | None] = deque(
            [None] * config.signal_lag_bars
        )
        self._pending_atr: deque[Decimal | None] = deque(
            [None] * config.signal_lag_bars
        )
        self._pending_stop_context: deque[Mapping[str, Any] | None] = deque(
            [None] * config.signal_lag_bars
        )
        self._pending_size: deque[float] = deque(
            [1.0] * config.signal_lag_bars
        )
        self._pending_stop_distance: deque[float | None] = deque(
            [None] * config.signal_lag_bars
        )
        self._pending_take_profit: deque[float | None] = deque(
            [None] * config.signal_lag_bars
        )
        self._confidence_warned = False
        self.stop_hits = 0
        # Signal-inspector rows are only built when a caller asks for them.
        self.trace_rows: list[dict[str, Any]] | None = [] if trace else None

    def _effective_confidence(self, confidence: float | None) -> float | None:
        """Validate provider output and degrade to unscaled sizing on failure."""
        if self.config.sizing_rule is not SizingRule.CONFIDENCE_SCALED:
            return None
        if confidence is None:
            if not self._confidence_warned:
                logger.warning(
                    "CONFIDENCE_SCALED requested without a confidence provider; "
                    "falling back to unscaled sizing"
                )
                self._confidence_warned = True
            if "confidence_provider_missing" not in self.limitations:
                self.limitations.append("confidence_provider_missing")
            return 1.0
        value = float(confidence)
        if not 0.0 <= value <= 1.0:
            if not self._confidence_warned:
                logger.warning(
                    "confidence %.4f is outside [0, 1]; falling back to "
                    "unscaled sizing",
                    value,
                )
                self._confidence_warned = True
            if "confidence_invalid" not in self.limitations:
                self.limitations.append("confidence_invalid")
            return 1.0
        return value

    def _enter(
        self,
        side: Side,
        bar_idx: int,
        ref_open: Decimal,
        bar_vol: int,
        confidence: float | None = None,
        atr: Decimal | None = None,
        stop_context: Mapping[str, Any] | None = None,
        size_fraction: float = 1.0,
        stop_distance_pct: float | None = None,
        take_profit_pct: float | None = None,
    ) -> bool:
        cfg = self.config
        score = self._effective_confidence(confidence)
        if (
            score is not None
            and cfg.sizing_rule is SizingRule.CONFIDENCE_SCALED
            and score < cfg.min_confidence
        ):
            if "confidence_below_threshold" not in self.limitations:
                self.limitations.append("confidence_below_threshold")
            return False
        desired = _desired_qty(
            cfg,
            ref_open,
            self.realized_equity,
            score,
            size_fraction if size_fraction > 0 else 1.0,
        )
        if desired <= 0:
            return False
        filled = apply_participation_cap(desired, bar_vol, cfg.participation_cap_pct)
        if filled < desired and "participation_cap_clipped" not in self.limitations:
            self.limitations.append("participation_cap_clipped")
        if filled <= 0:
            return False

        entry_px = fill_price(side, ref_open, cfg.tick_size, cfg.slippage_model)
        participated = filled
        if cfg.sizing_rule is SizingRule.FIXED_QTY:
            max_qty = int(
                (self.realized_equity / entry_px).to_integral_value(
                    rounding=ROUND_FLOOR
                )
            )
            filled = min(filled, max(0, max_qty))
            while filled > 0:
                entry_ch = charges_for(
                    side,
                    cfg.segment,
                    entry_px * Decimal(filled),
                    cfg.cost_config,
                )
                if (
                    entry_px * Decimal(filled) + entry_ch.total()
                    <= self.realized_equity
                ):
                    break
                filled -= 1
            if (
                filled < participated
                and "capital_cap_clipped" not in self.limitations
            ):
                self.limitations.append("capital_cap_clipped")
        if filled <= 0:
            return False
        entry_ch = charges_for(
            side, cfg.segment, entry_px * Decimal(filled), cfg.cost_config
        )
        stop_price: Decimal | None = None
        distance: Decimal | None = None
        if stop_distance_pct is not None and stop_distance_pct > 0:
            distance = min(
                Decimal(str(stop_distance_pct)),
                cfg.stop_policy.max_loss_pct if cfg.stop_policy else Decimal("0.05"),
            )
        elif cfg.stop_policy is not None:
            distance = cfg.stop_policy.stop_distance(
                entry_px,
                atr=atr,
                context=stop_context,
                qty=filled,
            )
            distance = min(max(distance, Decimal("0")), cfg.stop_policy.max_loss_pct)
        if distance is not None and distance > 0:
            # A 100% ATR fallback means ATR was unavailable; skip instead of arming
            # a nonsensical stop/RRR bracket from a non-distance.
            if cfg.risk_reward_ratio is not None and distance >= Decimal("1"):
                if "stop_distance_unavailable" not in self.limitations:
                    self.limitations.append("stop_distance_unavailable")
                return False
            if side is Side.BUY:
                stop_price = (entry_px * (Decimal("1") - distance)).quantize(
                    Decimal("0.0001")
                )
            else:
                stop_price = (entry_px * (Decimal("1") + distance)).quantize(
                    Decimal("0.0001")
                )
        target_distance: Decimal | None = None
        if take_profit_pct is not None and take_profit_pct > 0:
            target_distance = Decimal(str(take_profit_pct))
        elif (
            distance is not None
            and distance > 0
            and cfg.risk_reward_ratio is not None
        ):
            target_distance = distance * cfg.risk_reward_ratio
        take_profit_price: Decimal | None = None
        if target_distance is not None and target_distance > 0:
            target = target_distance
            if side is Side.SELL and target >= Decimal("1"):
                target = Decimal("0.9999")  # short target cannot sit at/below zero
            if side is Side.BUY:
                take_profit_price = (
                    entry_px * (Decimal("1") + target)
                ).quantize(Decimal("0.0001"))
            else:
                take_profit_price = (
                    entry_px * (Decimal("1") - target)
                ).quantize(Decimal("0.0001"))
        self._pos = _OpenPosition(
            side=side,
            qty=filled,
            entry_bar=bar_idx,
            entry_time=self.timestamps[bar_idx],
            entry_price=entry_px,
            entry_charges=money(entry_ch.total()),
            stop_price=stop_price,
            take_profit_price=take_profit_price,
        )
        return True

    def _close_position(
        self,
        pos: _OpenPosition,
        exit_bar: int,
        exit_time: datetime,
        ref_exit_price: Decimal,
        bar_vol: int,
        *,
        force: bool = False,
    ) -> Trade | None:
        cfg = self.config
        capped_qty = apply_participation_cap(
            pos.qty, max(0, bar_vol), cfg.participation_cap_pct
        )
        if capped_qty < pos.qty and "exit_participation_capped" not in self.limitations:
            self.limitations.append("exit_participation_capped")
        qty = pos.qty if force else capped_qty
        if qty <= 0:
            return None
        entry_share = (
            money(pos.entry_charges * Decimal(qty) / Decimal(pos.qty))
            if qty < pos.qty
            else pos.entry_charges
        )
        trade = _build_trade(
            pos, qty, entry_share, exit_bar, exit_time, ref_exit_price, cfg
        )
        if qty == pos.qty:
            self._pos = None
        else:
            pos.qty -= qty
            pos.entry_charges = money(pos.entry_charges - entry_share)
        return trade

    def _protective_exits(
        self,
        bar_idx: int,
        open_dec: Decimal,
        low_dec: Decimal | None,
        high_dec: Decimal | None,
        bar_vol: int,
        trace_events: list[dict[str, Any]],
    ) -> bool:
        pos = self._pos
        stopped = False
        if pos is not None and pos.stop_price is not None:
            exit_at: Decimal | None = None
            if pos.side is Side.BUY:
                if open_dec <= pos.stop_price:
                    exit_at = open_dec
                elif low_dec is not None and low_dec <= pos.stop_price:
                    exit_at = pos.stop_price
            else:
                if open_dec >= pos.stop_price:
                    exit_at = open_dec
                elif high_dec is not None and high_dec >= pos.stop_price:
                    exit_at = pos.stop_price
            if exit_at is not None:
                trade = self._close_position(
                    pos, bar_idx, self.timestamps[bar_idx], exit_at, bar_vol
                )
                if trade is not None:
                    self.trades.append(trade)
                    self.realized_equity = money(
                        self.realized_equity + trade.net_pnl
                    )
                    self.stop_hits += 1
                    trace_events.append(_trade_event("stop", trade))
                    stopped = True
        if stopped:
            return True
        pos = self._pos
        if pos is not None and pos.take_profit_price is not None:
            target_hit: Decimal | None = None
            if pos.side is Side.BUY:
                if open_dec >= pos.take_profit_price:
                    target_hit = open_dec
                elif high_dec is not None and high_dec >= pos.take_profit_price:
                    target_hit = pos.take_profit_price
            else:
                if open_dec <= pos.take_profit_price:
                    target_hit = open_dec
                elif low_dec is not None and low_dec <= pos.take_profit_price:
                    target_hit = pos.take_profit_price
            if target_hit is not None:
                trade = self._close_position(
                    pos, bar_idx, self.timestamps[bar_idx], target_hit, bar_vol
                )
                if trade is not None:
                    self.trades.append(trade)
                    self.realized_equity = money(
                        self.realized_equity + trade.net_pnl
                    )
                    trace_events.append(_trade_event("take_profit", trade))
                    return True
        return False

    def on_bar(
        self,
        bar_idx: int,
        raw_signal: int,
        ref_open: Decimal | float,
        ref_close: Decimal | float,
        bar_vol: int,
        confidence: float | None = None,
        low: Decimal | float | None = None,
        high: Decimal | float | None = None,
        atr: Decimal | None = None,
        stop_context: Mapping[str, Any] | None = None,
        size_fraction: float = 1.0,
        stop_distance_pct: float | None = None,
        take_profit_pct: float | None = None,
    ) -> None:
        """Queue signal/confidence with the lag and simulate bar ``bar_idx``.

        ``confidence`` belongs to the signal bar (the bar that produced the
        signal), not the execution bar, so it is lagged with the signal.
        """
        cfg = self.config
        if cfg.signal_lag_bars > 0:
            sig = self._pending.popleft()
            self._pending.append(raw_signal)
            score = self._pending_confidence.popleft()
            self._pending_confidence.append(confidence)
            atr_value = self._pending_atr.popleft()
            self._pending_atr.append(atr)
            context = self._pending_stop_context.popleft()
            self._pending_stop_context.append(stop_context)
            size = self._pending_size.popleft()
            self._pending_size.append(size_fraction)
            stop_dist = self._pending_stop_distance.popleft()
            self._pending_stop_distance.append(stop_distance_pct)
            take_profit = self._pending_take_profit.popleft()
            self._pending_take_profit.append(take_profit_pct)
        else:
            sig = raw_signal
            score = confidence
            atr_value = atr
            context = stop_context
            size = size_fraction
            stop_dist = stop_distance_pct
            take_profit = take_profit_pct

        trace_events: list[dict[str, Any]] = []
        pos_before = self._pos
        session_end = bool(self._session_end[bar_idx]) if self._session_end else False
        self._last_bar_vol = max(0, bar_vol)

        pos = self._pos
        has_levels = pos is not None and (
            pos.stop_price is not None or pos.take_profit_price is not None
        )
        open_dec = (
            ref_open
            if isinstance(ref_open, Decimal)
            else Decimal(str(ref_open))
        ) if (pos is not None or sig != 0) else Decimal("0")
        if has_levels or (pos is None and sig != 0):
            low_dec = (
                None
                if low is None
                else (low if isinstance(low, Decimal) else Decimal(str(low)))
            )
            high_dec = (
                None
                if high is None
                else (high if isinstance(high, Decimal) else Decimal(str(high)))
            )
        else:
            low_dec = None
            high_dec = None

        exited = False
        if has_levels:
            exited = self._protective_exits(
                bar_idx,
                open_dec,
                low_dec,
                high_dec,
                self._last_bar_vol,
                trace_events,
            )

        pos = self._pos
        if pos is None:
            if not exited and sig == 1 and not session_end:
                if self._enter(
                    Side.BUY,
                    bar_idx,
                    open_dec,
                    self._last_bar_vol,
                    score,
                    atr_value,
                    context,
                    size,
                    stop_dist,
                    take_profit,
                ):
                    assert self._pos is not None
                    trace_events.append(_entry_event(self._pos))
                    if self._protective_exits(
                        bar_idx,
                        open_dec,
                        low_dec,
                        high_dec,
                        self._last_bar_vol,
                        trace_events,
                    ):
                        exited = True
            elif not exited and sig == -1 and cfg.allow_short and not session_end:
                if self._enter(
                    Side.SELL,
                    bar_idx,
                    open_dec,
                    self._last_bar_vol,
                    score,
                    atr_value,
                    context,
                    size,
                    stop_dist,
                    take_profit,
                ):
                    assert self._pos is not None
                    trace_events.append(_entry_event(self._pos))
                    if self._protective_exits(
                        bar_idx,
                        open_dec,
                        low_dec,
                        high_dec,
                        self._last_bar_vol,
                        trace_events,
                    ):
                        exited = True
        elif not exited:
            if pos.side is Side.BUY and sig == -1:
                trade = self._close_position(
                    pos,
                    bar_idx,
                    self.timestamps[bar_idx],
                    open_dec,
                    self._last_bar_vol,
                )
                if trade is not None:
                    self.trades.append(trade)
                    self.realized_equity = money(
                        self.realized_equity + trade.net_pnl
                    )
                    trace_events.append(_trade_event("signal", trade))
                    if self._pos is None and cfg.allow_short and not session_end:
                        if self._enter(
                            Side.SELL,
                            bar_idx,
                            open_dec,
                            self._last_bar_vol,
                            score,
                            atr_value,
                            context,
                            size,
                            stop_dist,
                            take_profit,
                        ):
                            assert self._pos is not None
                            trace_events.append(_entry_event(self._pos))
                            self._protective_exits(
                                bar_idx,
                                open_dec,
                                low_dec,
                                high_dec,
                                self._last_bar_vol,
                                trace_events,
                            )
            elif pos.side is Side.SELL and sig == 1:
                trade = self._close_position(
                    pos,
                    bar_idx,
                    self.timestamps[bar_idx],
                    open_dec,
                    self._last_bar_vol,
                )
                if trade is not None:
                    self.trades.append(trade)
                    self.realized_equity = money(
                        self.realized_equity + trade.net_pnl
                    )
                    trace_events.append(_trade_event("signal", trade))
                    if self._pos is None and not session_end:
                        if self._enter(
                            Side.BUY,
                            bar_idx,
                            open_dec,
                            self._last_bar_vol,
                            score,
                            atr_value,
                            context,
                            size,
                            stop_dist,
                            take_profit,
                        ):
                            assert self._pos is not None
                            trace_events.append(_entry_event(self._pos))
                            self._protective_exits(
                                bar_idx,
                                open_dec,
                                low_dec,
                                high_dec,
                                self._last_bar_vol,
                                trace_events,
                            )

        # Intraday: no position survives the session close.
        if session_end and self._pos is not None:
            if "intraday_session_close" not in self.limitations:
                self.limitations.append("intraday_session_close")
            close_dec = (
                ref_close
                if isinstance(ref_close, Decimal)
                else Decimal(str(ref_close))
            )
            trade = self._close_position(
                self._pos,
                bar_idx,
                self.timestamps[bar_idx],
                close_dec,
                self._last_bar_vol,
                force=True,
            )
            if trade is not None:
                self.trades.append(trade)
                self.realized_equity = money(self.realized_equity + trade.net_pnl)
                trace_events.append(_trade_event("session_close", trade))

        pos = self._pos
        if pos is None:
            eq_value = self.realized_equity
            self.equity_vals.append(eq_value)
            self._peak_equity = max(self._peak_equity, float(eq_value))
        else:
            close_dec = (
                ref_close
                if isinstance(ref_close, Decimal)
                else Decimal(str(ref_close))
            )
            if pos.side is Side.BUY:
                unrealized = (close_dec - pos.entry_price) * Decimal(pos.qty)
            else:
                unrealized = (pos.entry_price - close_dec) * Decimal(pos.qty)
            bar_eq = money(
                self.realized_equity - pos.entry_charges + unrealized
            )
            self.equity_vals.append(bar_eq)
            self._peak_equity = max(self._peak_equity, float(bar_eq))

        if self.trace_rows is not None:
            notes: list[str] = []
            if not trace_events and sig != 0:
                if sig == 1 and pos_before is not None:
                    notes.append("already_long")
                elif sig == 1:
                    notes.append("no_fill")
                elif pos_before is None:
                    notes.append("nothing_to_exit")
                else:
                    notes.append("exit_skipped")
            self.trace_rows.append(
                {
                    "signal": int(raw_signal),
                    "exec_signal": int(sig),
                    "position": self._position_dict(),
                    "equity": float(self.equity_vals[-1]),
                    "events": trace_events,
                    "notes": notes,
                }
            )

    def _position_dict(self) -> dict[str, Any] | None:
        """Open position after the current bar, or None when flat."""
        pos = self._pos
        if pos is None:
            return None
        return {
            "side": pos.side.value,
            "qty": pos.qty,
            "entry_price": float(pos.entry_price),
            "entry_time": pos.entry_time.isoformat(),
            "stop_price": float(pos.stop_price) if pos.stop_price is not None else None,
            "take_profit_price": (
                float(pos.take_profit_price)
                if pos.take_profit_price is not None
                else None
            ),
        }

    def position_snapshot(self) -> dict[str, Any]:
        """State exposed to the hybrid RL policy at the current bar."""
        pos = self._pos
        equity = self.equity_vals[-1] if self.equity_vals else self.realized_equity
        if pos is None:
            return {
                "has_position": False,
                "qty_fraction": 0.0,
                "stop_distance": 0.0,
                "cash_fraction": 1.0,
                "drawdown": 0.0,
            }
        entry = float(pos.entry_price) if pos.entry_price > 0 else 1.0
        stop_distance = max(0.0, (entry - float(pos.stop_price or entry)) / entry)
        peak = max(self._peak_equity, float(equity))
        drawdown = max(0.0, (peak - float(equity)) / peak) if peak > 0 else 0.0
        return {
            "has_position": True,
            "qty_fraction": 1.0,
            "stop_distance": stop_distance,
            "cash_fraction": 0.0,
            "drawdown": drawdown,
        }

    def cancelled_result(self) -> BacktestResult:
        """Build a cancelled BacktestResult preserving metadata."""
        cfg = self.config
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
                "bars": self.n_bars,
                "from": self.ts_iso[0] if self.ts_iso else None,
                "to": self.ts_iso[-1] if self.ts_iso else None,
                "limitations": list(self.limitations),
                "indicative": cfg.allow_short,
                "sizing_rule": cfg.sizing_rule.value,
                "min_confidence": cfg.min_confidence,
                "max_position_pct": float(cfg.max_position_pct),
                "risk_per_trade_pct": float(cfg.risk_per_trade_pct),
                "stop_distance_pct": float(cfg.stop_distance_pct),
                "confidence_curve": cfg.confidence_curve,
                "stop_policy": (
                    cfg.stop_policy.name if cfg.stop_policy is not None else None
                ),
                "stop_hits": self.stop_hits,
                "stop_out_rate": (
                    self.stop_hits / len(self.trades) if self.trades else 0.0
                ),
            },
            max_result_bytes=cfg.max_result_bytes,
        )

    def finalize(
        self,
        final_close: Decimal,
        indicator_series: dict[str, list[dict[str, Any]]] | None = None,
        *,
        include_series: bool = True,
    ) -> BacktestResult:
        """Close any open position at final_close and compute metrics."""
        cfg = self.config
        if self._pos is not None and self.n_bars > 0:
            last_idx = self.n_bars - 1
            trade = self._close_position(
                self._pos,
                last_idx,
                self.timestamps[last_idx],
                final_close,
                self._last_bar_vol,
            )
            if trade is not None:
                self.trades.append(trade)
                self.realized_equity = money(
                    self.realized_equity + trade.net_pnl
                )
                if self.trace_rows:
                    self.trace_rows[-1]["events"].append(
                        _trade_event("end_of_data", trade)
                    )
            if self._pos is None:
                self.equity_vals[last_idx] = self.realized_equity
                self._peak_equity = max(
                    self._peak_equity, float(self.realized_equity)
                )
                if "open_position_closed_at_end" not in self.limitations:
                    self.limitations.append("open_position_closed_at_end")
                if self.trace_rows:
                    self.trace_rows[-1]["position"] = None
                    self.trace_rows[-1]["equity"] = float(self.realized_equity)
            else:
                pos = self._pos
                unrealized = (
                    (final_close - pos.entry_price)
                    if pos.side is Side.BUY
                    else (pos.entry_price - final_close)
                ) * Decimal(pos.qty)
                mark = money(
                    self.realized_equity - pos.entry_charges + unrealized
                )
                self.equity_vals[last_idx] = mark
                self._peak_equity = max(self._peak_equity, float(mark))
                if "open_position_unfilled_at_end" not in self.limitations:
                    self.limitations.append("open_position_unfilled_at_end")
                if self.trace_rows:
                    self.trace_rows[-1]["position"] = self._position_dict()
                    self.trace_rows[-1]["equity"] = float(mark)

        eq_float = np.array([float(v) for v in self.equity_vals], dtype=np.float64)
        eq_series = pd.Series(
            eq_float, index=pd.DatetimeIndex(self.timestamps), dtype=np.float64
        )

        if include_series:
            peaks = np.maximum.accumulate(eq_float) if self.n_bars > 0 else eq_float
            with np.errstate(divide="ignore", invalid="ignore"):
                dd_float = np.where(
                    peaks > 0.0, (peaks - eq_float) / peaks * 100.0, 0.0
                )
            dd_float = np.where(np.isfinite(dd_float), dd_float, 0.0)

            equity_out = [
                {"ts": self.ts_iso[i], "value": float(self.equity_vals[i])}
                for i in range(self.n_bars)
            ]
            drawdown_out = [
                {"ts": self.ts_iso[i], "value": round(float(dd_float[i]), 4)}
                for i in range(self.n_bars)
            ]
        else:
            equity_out = []
            drawdown_out = []

        metrics: Metrics = compute_metrics(
            trades=self.trades, equity=eq_series, bars_per_year=cfg.timeframe
        )

        return BacktestResult(
            status="ok",
            metrics=metrics,
            trades=self.trades,
            equity=equity_out,
            drawdown=drawdown_out,
            indicator_series=indicator_series if indicator_series is not None else {},
            meta={
                "rules_version": RULES_VERSION,
                "cost_config_version": cfg.cost_config.version,
                "signal_lag_bars": cfg.signal_lag_bars,
                "timeframe": cfg.timeframe,
                "bars": self.n_bars,
                "from": self.ts_iso[0] if self.ts_iso else None,
                "to": self.ts_iso[-1] if self.ts_iso else None,
                "limitations": list(self.limitations),
                "indicative": cfg.allow_short,
                "sizing_rule": cfg.sizing_rule.value,
                "min_confidence": cfg.min_confidence,
                "max_position_pct": float(cfg.max_position_pct),
                "risk_per_trade_pct": float(cfg.risk_per_trade_pct),
                "stop_distance_pct": float(cfg.stop_distance_pct),
                "confidence_curve": cfg.confidence_curve,
                "stop_policy": (
                    cfg.stop_policy.name if cfg.stop_policy is not None else None
                ),
                "stop_hits": self.stop_hits,
                "stop_out_rate": (
                    self.stop_hits / len(self.trades) if self.trades else 0.0
                ),
            },
            max_result_bytes=cfg.max_result_bytes,
        )
