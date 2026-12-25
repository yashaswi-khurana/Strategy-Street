"""Capital-aware multi-stock portfolio backtest (SS-048).

A portfolio backtest is a different execution model from fanning out
single-stock runs: all symbols share one cash account, one maximum-position
budget, and one equity curve. This module implements an aligned event loop with
Decimal money, session-aware intraday square-off, deterministic allocation, and
per-symbol attribution.

The strategy contract is unchanged: callers pass per-symbol signals in
``{-1, 0, 1}``. Signals from bar ``t`` execute at the next bar's open.
"""

from __future__ import annotations

import json
from dataclasses import dataclass, field
from datetime import datetime
from decimal import ROUND_FLOOR, Decimal
from typing import Any, Literal, Mapping, Sequence

import jsonschema
import numpy as np
import pandas as pd

from costs import (
    DEFAULT_COST_CONFIG,
    CostConfig,
    Segment,
    Side,
    SlippageModel,
    apply_participation_cap,
    charges_for,
    fill_price,
    fixed_ticks,
    money,
    schedule_is_effective,
)
from metrics import Metrics, Trade
from metrics import compute as compute_metrics
from sdk import validate_input_frame

from .addon import AddOnContext, AddOnPolicy

PortfolioMode = Literal["intraday", "long_term"]
AllocationPolicy = Literal["equal", "volatility", "confidence"]

DEFAULT_MAX_RESULT_BYTES = 20 * 1024 * 1024
IST_TIMEZONE = "Asia/Kolkata"


def _money_to_float(value: Decimal) -> float:
    return float(value)


@dataclass(frozen=True, slots=True)
class PortfolioConfig:
    """Configuration for a shared-cash multi-stock backtest."""

    mode: PortfolioMode = "intraday"
    initial_capital: Decimal = Decimal("10000.00")
    max_positions: int = 5
    allocation: AllocationPolicy = "equal"
    max_exposure_pct: Decimal = Decimal("1.0")
    mis_leverage: Decimal = Decimal("1.0")
    holding_period_bars: int | None = None
    signal_lag_bars: int = 1
    timeframe: str = "5m"
    segment: Segment | None = None
    cost_config: CostConfig = DEFAULT_COST_CONFIG
    slippage_model: SlippageModel = field(default_factory=lambda: fixed_ticks(0))
    tick_size: Decimal = Decimal("0.05")
    participation_cap_pct: Decimal = Decimal("0.10")
    dataset_hash: str = ""
    addon_policy: AddOnPolicy = field(default_factory=AddOnPolicy)
    max_result_bytes: int = DEFAULT_MAX_RESULT_BYTES

    def __post_init__(self) -> None:
        if self.mode not in ("intraday", "long_term"):
            raise ValueError("mode must be intraday or long_term")
        if self.allocation not in ("equal", "volatility", "confidence"):
            raise ValueError(
                "allocation must be equal, volatility or confidence"
            )
        if self.initial_capital <= 0:
            raise ValueError("initial_capital must be positive")
        if self.max_positions < 1:
            raise ValueError("max_positions must be >= 1")
        if not (Decimal("0") < self.max_exposure_pct <= Decimal("1")):
            raise ValueError("max_exposure_pct must be in (0, 1]")
        if self.mis_leverage < 1:
            raise ValueError("mis_leverage must be >= 1")
        if self.holding_period_bars is not None and self.holding_period_bars < 1:
            raise ValueError("holding_period_bars must be >= 1 when provided")
        if self.signal_lag_bars < 1:
            raise ValueError("signal_lag_bars must be >= 1")
        if not (Decimal("0") < self.participation_cap_pct <= Decimal("1")):
            raise ValueError("participation_cap_pct must be in (0, 1]")

    @property
    def resolved_segment(self) -> Segment:
        if self.segment is not None:
            return Segment(self.segment)
        if self.mode == "long_term":
            return Segment.EQUITY_DELIVERY
        return Segment.EQUITY_INTRADAY

    @property
    def effective_leverage(self) -> Decimal:
        return self.mis_leverage if self.mode == "intraday" else Decimal("1")

    def to_dict(self) -> dict[str, Any]:
        return {
            "mode": self.mode,
            "initial_capital": str(self.initial_capital),
            "max_positions": self.max_positions,
            "allocation": self.allocation,
            "max_exposure_pct": str(self.max_exposure_pct),
            "mis_leverage": str(self.mis_leverage),
            "holding_period_bars": self.holding_period_bars,
            "signal_lag_bars": self.signal_lag_bars,
            "timeframe": self.timeframe,
            "segment": self.resolved_segment.value,
            "participation_cap_pct": str(self.participation_cap_pct),
            "dataset_hash": self.dataset_hash,
            "addon": {
                "enabled": self.addon_policy.enabled,
                "max_steps": self.addon_policy.max_steps,
                "size_multiplier": str(self.addon_policy.size_multiplier),
                "max_total_exposure_pct": str(
                    self.addon_policy.max_total_exposure_pct
                ),
                "time_stop_bars": self.addon_policy.time_stop_bars,
                "hard_stop_pct": str(self.addon_policy.hard_stop_pct),
            },
        }


@dataclass(frozen=True, slots=True)
class PortfolioTrade:
    """One realized round trip with its symbol attribution."""

    symbol: str
    entry_time: datetime
    exit_time: datetime
    qty: int
    entry_price: Decimal
    exit_price: Decimal
    gross_pnl: Decimal
    charges: Decimal
    net_pnl: Decimal
    holding_bars: int
    reason: str
    add_steps: int = 0

    def to_trade(self) -> Trade:
        return Trade(
            entry_time=self.entry_time,
            exit_time=self.exit_time,
            side=Side.BUY.value,
            qty=self.qty,
            entry_price=self.entry_price,
            exit_price=self.exit_price,
            gross_pnl=self.gross_pnl,
            charges=self.charges,
            net_pnl=self.net_pnl,
            holding_bars=self.holding_bars,
            is_win=self.net_pnl > 0,
        )

    def to_dict(self) -> dict[str, Any]:
        return {
            "symbol": self.symbol,
            "entry_time": self.entry_time.isoformat(),
            "exit_time": self.exit_time.isoformat(),
            "qty": self.qty,
            "entry_price": _money_to_float(self.entry_price),
            "exit_price": _money_to_float(self.exit_price),
            "gross_pnl": _money_to_float(self.gross_pnl),
            "charges": _money_to_float(self.charges),
            "net_pnl": _money_to_float(self.net_pnl),
            "holding_bars": self.holding_bars,
            "reason": self.reason,
            "add_steps": self.add_steps,
        }


@dataclass(frozen=True, slots=True)
class SymbolAttribution:
    """Per-symbol contribution to the portfolio result."""

    symbol: str
    trades: int
    wins: int
    net_pnl: Decimal
    charges: Decimal

    def to_dict(self) -> dict[str, Any]:
        return {
            "symbol": self.symbol,
            "trades": self.trades,
            "wins": self.wins,
            "net_pnl": _money_to_float(self.net_pnl),
            "charges": _money_to_float(self.charges),
        }


@dataclass(frozen=True, slots=True)
class PortfolioResult:
    """Portfolio equity curve, trades, metrics and attribution."""

    status: str
    config: PortfolioConfig
    equity: list[dict[str, Any]]
    drawdown: list[dict[str, Any]]
    cash: list[dict[str, Any]]
    exposure: list[dict[str, Any]]
    trades: list[PortfolioTrade]
    metrics: Metrics
    attribution: dict[str, SymbolAttribution]
    meta: dict[str, Any]

    def to_dict(self) -> dict[str, Any]:
        return {
            "status": self.status,
            "config": self.config.to_dict(),
            "equity": list(self.equity),
            "drawdown": list(self.drawdown),
            "cash": list(self.cash),
            "exposure": list(self.exposure),
            "trades": [trade.to_dict() for trade in self.trades],
            "metrics": self.metrics.to_dict(),
            "attribution": {
                symbol: item.to_dict()
                for symbol, item in sorted(self.attribution.items())
            },
            "meta": dict(self.meta),
        }

    def to_json(self, indent: int | None = None) -> str:
        raw = json.dumps(self.to_dict(), indent=indent, allow_nan=False)
        size = len(raw.encode("utf-8"))
        if size > self.config.max_result_bytes:
            raise ValueError(
                f"PortfolioResult JSON size ({size} bytes) exceeds limit "
                f"({self.config.max_result_bytes} bytes)"
            )
        return raw


PORTFOLIO_RESULT_SCHEMA: dict[str, Any] = {
    "$schema": "https://json-schema.org/draft/2020-12/schema",
    "type": "object",
    "required": [
        "status",
        "config",
        "equity",
        "drawdown",
        "cash",
        "exposure",
        "trades",
        "metrics",
        "attribution",
        "meta",
    ],
    "additionalProperties": False,
    "properties": {
        "status": {"type": "string", "enum": ["ok"]},
        "config": {"type": "object"},
        "equity": {"type": "array", "items": {"type": "object"}},
        "drawdown": {"type": "array", "items": {"type": "object"}},
        "cash": {"type": "array", "items": {"type": "object"}},
        "exposure": {"type": "array", "items": {"type": "object"}},
        "trades": {"type": "array", "items": {"type": "object"}},
        "metrics": {"type": "object"},
        "attribution": {"type": "object"},
        "meta": {"type": "object"},
    },
}


def validate_portfolio_result_schema(payload: dict[str, Any]) -> None:
    """Validate a serialized PortfolioResult against the artifact schema."""
    jsonschema.validate(instance=payload, schema=PORTFOLIO_RESULT_SCHEMA)


@dataclass
class _Position:
    symbol: str
    qty: int
    entry_price: Decimal
    entry_time: datetime
    entry_bar: int
    margin: Decimal
    entry_charges: Decimal
    initial_qty: int = 0
    initial_bar: int = 0
    add_steps: int = 0
    last_add_price: Decimal = Decimal("0")
    entry_notional: Decimal = Decimal("0")


@dataclass(frozen=True)
class _SymbolData:
    name: str
    opens: np.ndarray
    closes: np.ndarray
    volumes: np.ndarray
    signals: np.ndarray
    confidence: np.ndarray
    atr: np.ndarray
    close_mark: np.ndarray
    valid: np.ndarray
    local_index: np.ndarray
    session_end: np.ndarray
    last_valid: int


def _as_ist_index(
    values: pd.DatetimeIndex | Sequence[object] | pd.Series,
) -> pd.DatetimeIndex:
    index = pd.DatetimeIndex(pd.to_datetime(pd.Series(values)))
    if index.tz is None:
        return index.tz_localize(IST_TIMEZONE)
    return index.tz_convert(IST_TIMEZONE)


def _align_signal(
    frame: pd.DataFrame,
    signals: Sequence[int] | pd.Series | None,
) -> pd.Series:
    index = _as_ist_index(frame["bucket_time"])
    if signals is None:
        return pd.Series(0, index=index, dtype="int64")
    if isinstance(signals, pd.Series):
        values = signals.copy()
        if isinstance(values.index, pd.DatetimeIndex):
            values.index = _as_ist_index(values.index)
            values = values.reindex(index)
        elif len(values) == len(index):
            values = pd.Series(values.to_numpy(), index=index)
        else:
            raise ValueError(
                "signal series must have a datetime index or match bar count"
            )
    else:
        if len(signals) != len(index):
            raise ValueError("signal length must match the symbol's bars")
        values = pd.Series(list(signals), index=index)
    values = values.fillna(0).astype("int64")
    unique = set(int(v) for v in values.to_numpy())
    if not unique.issubset({-1, 0, 1}):
        raise ValueError("signals must be in {-1, 0, 1}")
    return values


def _align_confidence(
    frame: pd.DataFrame,
    confidence: Sequence[float] | pd.Series | None,
) -> pd.Series:
    index = _as_ist_index(frame["bucket_time"])
    if confidence is None:
        return pd.Series(1.0, index=index, dtype="float64")
    if isinstance(confidence, pd.Series):
        values = confidence.copy()
        if isinstance(values.index, pd.DatetimeIndex):
            values.index = _as_ist_index(values.index)
            values = values.reindex(index)
        elif len(values) == len(index):
            values = pd.Series(values.to_numpy(), index=index)
        else:
            raise ValueError(
                "confidence series must have a datetime index or match bar count"
            )
    else:
        if len(confidence) != len(index):
            raise ValueError("confidence length must match the symbol's bars")
        values = pd.Series(list(confidence), index=index)
    values = pd.to_numeric(values, errors="coerce").fillna(0.0)
    values = values.clip(lower=0.0, upper=1.0)
    return values.astype("float64")


def _align_atr(
    frame: pd.DataFrame,
    atr: Sequence[float] | pd.Series | None,
) -> pd.Series:
    index = _as_ist_index(frame["bucket_time"])
    if atr is None:
        return pd.Series(0.0, index=index, dtype="float64")
    if isinstance(atr, pd.Series):
        values = atr.copy()
        if isinstance(values.index, pd.DatetimeIndex):
            values.index = _as_ist_index(values.index)
            values = values.reindex(index)
        elif len(values) == len(index):
            values = pd.Series(values.to_numpy(), index=index)
        else:
            raise ValueError("ATR series must match the symbol's bars")
    else:
        if len(atr) != len(index):
            raise ValueError("ATR length must match the symbol's bars")
        values = pd.Series(list(atr), index=index)
    return (
        pd.to_numeric(values, errors="coerce")
        .fillna(0.0)
        .clip(lower=0.0)
        .astype("float64")
    )


def _last_of_session(master: pd.DatetimeIndex) -> np.ndarray:
    dates = master.tz_convert(IST_TIMEZONE).date
    flags = np.zeros(len(master), dtype=bool)
    for i in range(len(master) - 1):
        flags[i] = dates[i] != dates[i + 1]
    if len(master):
        flags[-1] = True
    return flags


def _symbol_data(
    symbol: str,
    frame: pd.DataFrame,
    signals: Sequence[int] | pd.Series | None,
    confidence: Sequence[float] | pd.Series | None,
    atr: Sequence[float] | pd.Series | None,
    master: pd.DatetimeIndex,
) -> _SymbolData:
    validate_input_frame(frame)
    ordered = frame.copy()
    ordered["bucket_time"] = _as_ist_index(ordered["bucket_time"])
    ordered = ordered.sort_values("bucket_time", kind="mergesort")
    signal_series = _align_signal(ordered, signals)
    confidence_series = _align_confidence(ordered, confidence)
    atr_values = _align_atr(ordered, atr)
    indexed = ordered.set_index("bucket_time")
    reindexed = indexed.reindex(master)
    closes = pd.to_numeric(reindexed["close"], errors="coerce")
    close_mark = closes.ffill().bfill().to_numpy(dtype=np.float64)
    valid = reindexed["open"].notna().to_numpy(dtype=bool)
    local_index = np.full(len(master), -1, dtype=np.int64)
    local_index[valid] = np.arange(int(valid.sum()), dtype=np.int64)
    session_end = np.zeros(len(master), dtype=bool)
    ordered_times = pd.DatetimeIndex(ordered["bucket_time"])
    dates = ordered_times.tz_convert(IST_TIMEZONE).date
    for j, ts in enumerate(ordered_times):
        if j == len(ordered_times) - 1 or dates[j] != dates[j + 1]:
            pos = master.get_loc(ts)
            if isinstance(pos, (int, np.integer)):
                session_end[int(pos)] = True
    valid_positions = np.flatnonzero(valid)
    last_valid = int(valid_positions[-1]) if valid_positions.size else -1
    return _SymbolData(
        name=symbol,
        opens=pd.to_numeric(reindexed["open"], errors="coerce").to_numpy(
            dtype=np.float64
        ),
        closes=closes.to_numpy(dtype=np.float64),
        volumes=pd.to_numeric(
            reindexed["volume"], errors="coerce"
        ).fillna(0).to_numpy(dtype=np.int64),
        signals=signal_series.reindex(master).fillna(0).to_numpy(dtype=np.int64),
        confidence=confidence_series.reindex(master)
        .fillna(0.0)
        .to_numpy(dtype=np.float64),
        atr=atr_values.reindex(master).fillna(0.0).to_numpy(dtype=np.float64),
        close_mark=close_mark,
        valid=valid,
        local_index=local_index,
        session_end=session_end,
        last_valid=last_valid,
    )


def _realized_volatility(closes: np.ndarray, index: int, window: int = 20) -> float:
    start = max(0, index - window)
    values = np.asarray(closes[start:index], dtype=np.float64)
    values = values[np.isfinite(values)]
    if values.size < 3:
        return 1.0
    returns = np.diff(values) / values[:-1]
    returns = returns[np.isfinite(returns)]
    if returns.size < 2:
        return 1.0
    vol = float(np.std(returns, ddof=1))
    return vol if vol > 0.0 else 1.0


def _allocation_weights(
    candidates: Sequence[str],
    data: Mapping[str, _SymbolData],
    index: int,
    policy: AllocationPolicy,
    *,
    max_positions: int = 1,
) -> dict[str, float]:
    if not candidates:
        return {}
    if policy == "equal":
        weight = 1.0 / float(max_positions)
        return {symbol: weight for symbol in candidates}
    if policy == "volatility":
        raw = {
            symbol: 1.0 / _realized_volatility(data[symbol].closes, index)
            for symbol in candidates
        }
    else:
        raw = {
            symbol: float(data[symbol].confidence[index])
            for symbol in candidates
        }
    total = sum(raw.values())
    if total <= 0.0:
        return {symbol: 1.0 for symbol in candidates}
    return {symbol: value / total for symbol, value in raw.items()}


def _settle_exit(
    position: _Position,
    exit_time: datetime,
    exit_bar: int,
    reference_price: Decimal,
    reason: str,
    config: PortfolioConfig,
    qty: int | None = None,
) -> tuple[PortfolioTrade, Decimal, Decimal, Decimal, Decimal, Decimal]:
    old_qty = position.qty
    close_qty = old_qty if qty is None else qty
    segment = config.resolved_segment
    exit_price = fill_price(
        Side.SELL, reference_price, config.tick_size, config.slippage_model
    )
    ratio = Decimal(close_qty) / Decimal(old_qty)
    margin_share = (
        position.margin if close_qty == old_qty else money(position.margin * ratio)
    )
    notional_share = (
        position.entry_notional
        if close_qty == old_qty
        else money(position.entry_notional * ratio)
    )
    entry_charges_share = (
        position.entry_charges
        if close_qty == old_qty
        else money(position.entry_charges * ratio)
    )
    notional = exit_price * Decimal(close_qty)
    exit_charges = charges_for(Side.SELL, segment, notional, config.cost_config)
    gross = money((exit_price - position.entry_price) * Decimal(close_qty))
    total_charges = money(entry_charges_share + exit_charges.total())
    net = money(gross - total_charges)
    trade = PortfolioTrade(
        symbol=position.symbol,
        entry_time=position.entry_time,
        exit_time=exit_time,
        qty=close_qty,
        entry_price=position.entry_price,
        exit_price=exit_price,
        gross_pnl=gross,
        charges=total_charges,
        net_pnl=net,
        holding_bars=max(1, exit_bar - position.entry_bar),
        reason=reason,
        add_steps=position.add_steps,
    )
    cash_delta = money(margin_share + gross - exit_charges.total())
    invested_delta = money(notional_share)
    return (
        trade,
        cash_delta,
        invested_delta,
        margin_share,
        entry_charges_share,
        notional_share,
    )


def run_portfolio(
    bars: Mapping[str, pd.DataFrame],
    signals: Mapping[str, Sequence[int] | pd.Series | None],
    *,
    confidence: Mapping[str, Sequence[float] | pd.Series | None] | None = None,
    atr: Mapping[str, Sequence[float] | pd.Series | None] | None = None,
    config: PortfolioConfig | None = None,
) -> PortfolioResult:
    """Run a deterministic shared-cash portfolio backtest.

    ``bars`` must contain one OHLCV frame per symbol. ``signals`` maps each
    symbol to a ``{-1,0,1}`` series aligned to its bars (a bare sequence in bar
    order is also accepted). Missing confidence defaults to 1.0.
    """
    cfg = config or PortfolioConfig()
    if not bars:
        raise ValueError("bars must contain at least one symbol")
    unknown = set(signals) - set(bars)
    if unknown:
        raise ValueError(f"signals contain unknown symbols: {sorted(unknown)}")
    if confidence is not None and set(confidence) - set(bars):
        raise ValueError("confidence contains unknown symbols")

    master = pd.DatetimeIndex(
        sorted(
            {
                timestamp
                for frame in bars.values()
                for timestamp in _as_ist_index(frame["bucket_time"])
            }
        )
    )
    if len(master) == 0:
        raise ValueError("no bars to simulate")

    data = {
        symbol: _symbol_data(
            symbol,
            frame,
            signals.get(symbol),
            (confidence or {}).get(symbol),
            (atr or {}).get(symbol),
            master,
        )
        for symbol, frame in sorted(bars.items())
    }
    symbols = list(data)
    timestamps = master.to_pydatetime().tolist()
    ts_iso = [timestamp.isoformat() for timestamp in timestamps]

    positions: dict[str, _Position] = {}
    pending: dict[str, list[int]] = {
        symbol: [0] * cfg.signal_lag_bars for symbol in symbols
    }
    cash = money(cfg.initial_capital)
    invested = Decimal("0.00")
    equity_values: list[Decimal] = []
    cash_values: list[Decimal] = []
    exposure_values: list[Decimal] = []
    trades: list[PortfolioTrade] = []
    limitations: list[str] = []
    if timestamps and any(
        not schedule_is_effective(cfg.cost_config, ts) for ts in timestamps
    ):
        limitations.append("cost_schedule_not_effective_for_trade_date")
    skipped_positions = 0
    unaffordable = 0
    discarded_signals = 0

    def close_position(
        symbol: str,
        index: int,
        reason: str,
        reference: Any = None,
        *,
        force: bool = False,
    ) -> None:
        nonlocal cash, invested
        position = positions.get(symbol)
        if position is None:
            return
        item = data[symbol]
        previous_qty = position.qty
        capped_qty = apply_participation_cap(
            previous_qty, int(item.volumes[index]), cfg.participation_cap_pct
        )
        if capped_qty < previous_qty:
            if "exit_participation_capped" not in limitations:
                limitations.append("exit_participation_capped")
        fillable = previous_qty if force else capped_qty
        if fillable <= 0:
            return
        if reference is None:
            raw_reference = item.closes[index]
        else:
            raw_reference = reference
        ref = Decimal(str(raw_reference))
        if not ref.is_finite() or ref <= 0:
            ref = Decimal(str(item.close_mark[index]))
        local_idx = int(item.local_index[index])
        if local_idx < 0:
            local_idx = (
                int(item.local_index[item.last_valid])
                if item.last_valid >= 0
                else 0
            )
        (
            trade,
            cash_delta,
            invested_delta,
            margin_share,
            entry_charges_share,
            notional_share,
        ) = _settle_exit(
            position,
            timestamps[index],
            local_idx,
            ref,
            reason,
            cfg,
            qty=fillable,
        )
        cash = money(cash + cash_delta)
        invested = max(Decimal("0.00"), money(invested - invested_delta))
        trades.append(trade)
        if fillable >= previous_qty:
            positions.pop(symbol, None)
        else:
            position.qty -= fillable
            position.margin = money(position.margin - margin_share)
            position.entry_charges = money(
                position.entry_charges - entry_charges_share
            )
            position.entry_notional = money(
                position.entry_notional - notional_share
            )

    def open_position(symbol: str, index: int, budget: Decimal) -> bool:
        nonlocal cash, invested, unaffordable
        item = data[symbol]
        reference = Decimal(str(item.opens[index]))
        if not reference.is_finite() or reference <= 0:
            return False
        segment = cfg.resolved_segment
        leverage = cfg.effective_leverage

        fill = fill_price(
            Side.BUY, reference, cfg.tick_size, cfg.slippage_model
        )
        affordable_notional = cash * leverage
        quantity = int(
            (min(budget, affordable_notional) / fill).to_integral_value(
                rounding=ROUND_FLOOR
            )
        )
        quantity = apply_participation_cap(
            quantity, int(item.volumes[index]), cfg.participation_cap_pct
        )
        while quantity > 0:
            notional = fill * Decimal(quantity)
            margin = notional / leverage
            entry_charges = charges_for(
                Side.BUY, segment, notional, cfg.cost_config
            )
            if margin + entry_charges.total() <= cash:
                break
            quantity -= 1
        if quantity <= 0:
            unaffordable += 1
            return False

        notional = fill * Decimal(quantity)
        margin = notional / leverage
        entry_charges = charges_for(Side.BUY, segment, notional, cfg.cost_config)
        cash = money(cash - margin - entry_charges.total())
        invested = money(invested + notional)
        local_idx = int(item.local_index[index])
        positions[symbol] = _Position(
            symbol=symbol,
            qty=quantity,
            entry_price=fill,
            entry_time=timestamps[index],
            entry_bar=local_idx,
            margin=money(margin),
            entry_charges=money(entry_charges.total()),
            initial_qty=quantity,
            initial_bar=local_idx,
            last_add_price=fill,
            entry_notional=money(notional),
        )
        return True

    def add_to_position(symbol: str, index: int, quantity: int) -> bool:
        nonlocal cash, invested
        position = positions.get(symbol)
        if position is None or quantity < 1:
            return False
        item = data[symbol]
        reference = Decimal(str(item.opens[index]))
        if not reference.is_finite() or reference <= 0:
            return False
        segment = cfg.resolved_segment
        leverage = cfg.effective_leverage
        fill = fill_price(
            Side.BUY, reference, cfg.tick_size, cfg.slippage_model
        )
        affordable = int(
            ((cash * leverage) / fill).to_integral_value(rounding=ROUND_FLOOR)
        )
        quantity = min(quantity, affordable)
        quantity = apply_participation_cap(
            quantity, int(item.volumes[index]), cfg.participation_cap_pct
        )
        while quantity > 0:
            notional = fill * Decimal(quantity)
            margin = notional / leverage
            entry_charges = charges_for(
                Side.BUY, segment, notional, cfg.cost_config
            )
            if margin + entry_charges.total() <= cash:
                break
            quantity -= 1
        if quantity <= 0:
            return False
        notional = fill * Decimal(quantity)
        margin = notional / leverage
        entry_charges = charges_for(Side.BUY, segment, notional, cfg.cost_config)
        cash = money(cash - margin - entry_charges.total())
        invested = money(invested + notional)
        position.margin = money(position.margin + margin)
        position.qty += quantity
        position.entry_notional = money(position.entry_notional + notional)
        position.entry_price = money(
            position.entry_notional / Decimal(position.qty)
        )
        position.entry_charges = money(
            position.entry_charges + entry_charges.total()
        )
        position.add_steps += 1
        position.last_add_price = fill
        return True

    for index in range(len(master)):
        # Execute signals from the lagged bar at this bar's open.
        entries: list[str] = []
        for symbol in symbols:
            item = data[symbol]
            if not bool(item.valid[index]):
                continue
            signal = pending[symbol].pop(0)
            pending[symbol].append(int(item.signals[index]))
            local_idx = int(item.local_index[index])

            position = positions.get(symbol)
            if position is not None:
                policy = cfg.addon_policy
                close_price = item.closes[index]
                if policy.enabled:
                    hard_stop_price = position.entry_price * (
                        Decimal("1") - policy.hard_stop_pct
                    )
                    if (
                        np.isfinite(close_price)
                        and Decimal(str(close_price)) <= hard_stop_price
                    ):
                        close_position(symbol, index, "hard_stop")
                        continue
                    if local_idx - position.initial_bar >= policy.time_stop_bars:
                        close_position(
                            symbol,
                            index,
                            "time_stop",
                            reference=item.opens[index],
                        )
                        continue
                due = (
                    cfg.holding_period_bars is not None
                    and local_idx - position.entry_bar >= cfg.holding_period_bars
                )
                if signal == -1 or due:
                    close_position(
                        symbol,
                        index,
                        "signal_exit" if signal == -1 else "holding_period",
                        reference=item.opens[index],
                    )
                    continue
                if signal == 1 and policy.enabled:
                    price = item.opens[index]
                    if np.isfinite(price) and price > 0:
                        equity_now, _ = _mark_to_market(
                            positions, data, index, cash
                        )
                        decision = policy.evaluate(
                            AddOnContext(
                                symbol=symbol,
                                bar_index=local_idx,
                                price=Decimal(str(price)),
                                atr=float(item.atr[index]),
                                last_add_price=position.last_add_price,
                                step=position.add_steps,
                                base_qty=position.initial_qty,
                                current_qty=position.qty,
                                equity=equity_now,
                                cash=cash,
                                total_exposure=invested,
                                extra={
                                    "close": float(close_price)
                                    if np.isfinite(close_price)
                                    else None,
                                    "bar_index": local_idx,
                                },
                            )
                        )
                        if decision.allowed:
                            add_to_position(symbol, index, decision.qty)
                continue
            if signal == 1:
                if cfg.mode == "intraday" and item.session_end[index]:
                    discarded_signals += 1
                    continue
                entries.append(symbol)

        # Enter at this bar's open. Max positions and exposure are hard limits.
        slots = max(0, cfg.max_positions - len(positions))
        if entries and slots > 0:
            candidates = entries[:slots]
            skipped_positions += max(0, len(entries) - slots)
            weights = _allocation_weights(
                candidates,
                data,
                index,
                cfg.allocation,
                max_positions=cfg.max_positions,
            )
            equity_now, _ = _mark_to_market(
                positions, data, index, cash
            )
            exposure_cap = money(
                equity_now
                * cfg.max_exposure_pct
                * cfg.effective_leverage
            )
            remaining = max(Decimal("0.00"), money(exposure_cap - invested))
            initial_remaining = remaining
            for symbol in candidates:
                if cfg.allocation == "equal":
                    budget = money(
                        exposure_cap * Decimal(str(weights[symbol]))
                    )
                else:
                    budget = money(
                        initial_remaining * Decimal(str(weights[symbol]))
                    )
                budget = min(budget, remaining)
                if budget <= 0:
                    unaffordable += 1
                    continue
                price = data[symbol].opens[index]
                if not np.isfinite(price) or price <= 0:
                    continue
                if open_position(symbol, index, budget):
                    remaining = max(
                        Decimal("0.00"), money(exposure_cap - invested)
                    )
        elif entries:
            skipped_positions += len(entries)

        # Intraday: no position survives its own session close.
        if cfg.mode == "intraday":
            for symbol in symbols:
                item = data[symbol]
                if not bool(item.valid[index]) or not bool(
                    item.session_end[index]
                ):
                    continue
                if symbol in positions:
                    close_position(
                        symbol, index, "session_close", force=True
                    )
                pending[symbol] = [0] * cfg.signal_lag_bars

        equity_now, exposure_now = _mark_to_market(
            positions, data, index, cash
        )
        equity_values.append(equity_now)
        cash_values.append(money(cash))
        exposure_values.append(exposure_now)

    # Realize any long-term position at the symbol's final close and reflect
    # the exit charges in the final equity/cash snapshot.
    for symbol in list(positions):
        last_index = data[symbol].last_valid
        if last_index < 0:
            last_index = len(master) - 1
        close_position(symbol, last_index, "end_of_test")
    final_equity, final_exposure = _mark_to_market(
        positions, data, len(master) - 1, cash
    )
    equity_values[-1] = final_equity
    cash_values[-1] = money(cash)
    exposure_values[-1] = final_exposure

    if positions:
        limitations.append("open_positions_unliquidated_at_end")
    if cash < 0:
        raise RuntimeError("portfolio invariant violated: negative cash")
    if skipped_positions:
        limitations.append(f"max_positions_skipped:{skipped_positions}")
    if unaffordable:
        limitations.append(f"unaffordable_orders:{unaffordable}")
    if discarded_signals:
        limitations.append(f"session_close_discarded:{discarded_signals}")
    if cfg.mode == "intraday" and cfg.mis_leverage > 1:
        limitations.append("mis_leverage_margin_model")
    limitations.append("dca_not_modeled")

    equity_series = pd.Series(
        [float(value) for value in equity_values],
        index=master,
        dtype=np.float64,
    )
    equity_out = [
        {"ts": ts_iso[i], "value": float(equity_values[i])}
        for i in range(len(master))
    ]
    cash_out = [
        {"ts": ts_iso[i], "value": float(cash_values[i])}
        for i in range(len(master))
    ]
    exposure_out = [
        {"ts": ts_iso[i], "value": float(exposure_values[i])}
        for i in range(len(master))
    ]
    peaks = np.maximum.accumulate(np.asarray(equity_values, dtype=np.float64))
    with np.errstate(divide="ignore", invalid="ignore"):
        drawdown_values = np.where(
            peaks > 0.0,
            (peaks - np.asarray(equity_values, dtype=np.float64)) / peaks * 100.0,
            0.0,
        )
    drawdown_out = [
        {"ts": ts_iso[i], "value": round(float(drawdown_values[i]), 4)}
        for i in range(len(master))
    ]

    metrics = compute_metrics(
        trades=[trade.to_trade() for trade in trades],
        equity=equity_series,
        bars_per_year=cfg.timeframe,
    )
    attribution: dict[str, SymbolAttribution] = {}
    for symbol in symbols:
        symbol_trades = [trade for trade in trades if trade.symbol == symbol]
        attribution[symbol] = SymbolAttribution(
            symbol=symbol,
            trades=len(symbol_trades),
            wins=sum(1 for trade in symbol_trades if trade.net_pnl > 0),
            net_pnl=money(sum((t.net_pnl for t in symbol_trades), Decimal("0"))),
            charges=money(
                sum((t.charges for t in symbol_trades), Decimal("0"))
            ),
        )

    meta = {
        "mode": cfg.mode,
        "max_positions": cfg.max_positions,
        "allocation": cfg.allocation,
        "initial_capital": float(cfg.initial_capital),
        "final_equity": float(equity_values[-1]),
        "symbols": symbols,
        "bars": len(master),
        "from": ts_iso[0],
        "to": ts_iso[-1],
        "dataset_hash": cfg.dataset_hash,
        "addon": {
            "enabled": cfg.addon_policy.enabled,
            "max_steps": cfg.addon_policy.max_steps,
            "size_multiplier": str(cfg.addon_policy.size_multiplier),
            "max_total_exposure_pct": str(
                cfg.addon_policy.max_total_exposure_pct
            ),
            "time_stop_bars": cfg.addon_policy.time_stop_bars,
            "hard_stop_pct": str(cfg.addon_policy.hard_stop_pct),
        },
        "limitations": limitations,
    }
    return PortfolioResult(
        status="ok",
        config=cfg,
        equity=equity_out,
        drawdown=drawdown_out,
        cash=cash_out,
        exposure=exposure_out,
        trades=trades,
        metrics=metrics,
        attribution=attribution,
        meta=meta,
    )


def _mark_to_market(
    positions: Mapping[str, _Position],
    data: Mapping[str, _SymbolData],
    index: int,
    cash: Decimal,
) -> tuple[Decimal, Decimal]:
    equity = cash
    exposure = Decimal("0.00")
    for symbol, position in positions.items():
        close = Decimal(str(data[symbol].close_mark[index]))
        equity += position.margin + (close - position.entry_price) * Decimal(
            position.qty
        )
        exposure += close * Decimal(position.qty)
    return money(equity), money(exposure)
