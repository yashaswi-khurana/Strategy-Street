"""Zipline execution adapter.

Zipline has no in-memory data entry point, so each job ingests a single-asset
minute bundle into a temporary ZIPLINE_ROOT, runs the algorithm, and maps its
transactions and per-bar portfolio value back onto the project result schema.
The XBOM (BSE) calendar supplies Indian session times (09:16-15:30 IST).
"""

from __future__ import annotations

import os
import shutil
import tempfile
import threading
import uuid
from decimal import Decimal
from typing import Any, Callable

import numpy as np
import pandas as pd

from costs import Side, charges_for, money
from metrics import Trade
from sdk.validator import validate_input_frame

from .engines import (
    EngineUnavailableError,
    build_result,
    cancelled_result,
    strategy_signal_series,
)
from .types import BacktestConfig, BacktestResult

_IST = "Asia/Kolkata"
_REGISTER_LOCK = threading.Lock()


class _EngineCancelled(Exception):
    pass


def _prepare_bars(
    df: pd.DataFrame,
) -> tuple[pd.DataFrame, np.ndarray, list[Any], pd.DatetimeIndex]:
    """Filter bars to XBOM trading minutes and return UTC-naive price data."""
    from zipline.utils.calendar_utils import get_calendar, get_calendar_names

    if "XBOM" not in get_calendar_names():
        raise EngineUnavailableError(
            "zipline build has no XBOM calendar; upgrade zipline-reloaded"
        )
    calendar = get_calendar("XBOM")

    idx = pd.DatetimeIndex(df["bucket_time"])
    if idx.tz is None:
        idx = idx.tz_localize(_IST)
    utc = idx.tz_convert("UTC").tz_localize(None)

    valid_parts = []
    for day in utc.normalize().unique():
        if len(calendar.sessions_in_range(day, day)) == 1:
            valid_parts.append(calendar.session_minutes(day))
    if not valid_parts:
        raise ValueError("no trading sessions in the requested range")
    valid_minutes = pd.DatetimeIndex(
        np.concatenate([part.values for part in valid_parts])
    )
    mask = utc.isin(valid_minutes)
    if not mask.any():
        raise ValueError("no bars fall inside XBOM trading sessions")

    bars = df.loc[mask, ["open", "high", "low", "close", "volume"]].copy()
    bars.index = utc[mask]
    bars.index.name = None
    bars = bars.sort_index()
    timestamps = [t for t, keep in zip(df["bucket_time"], mask) if keep]
    return bars, mask, timestamps, utc[mask]


def _build_ingest(bars: pd.DataFrame, symbol: str) -> Callable[..., None]:
    def ingest_fn(
        environ: Any,
        asset_db_writer: Any,
        minute_bar_writer: Any,
        daily_bar_writer: Any,
        adjustment_writer: Any,
        calendar: Any,
        start_session: Any,
        end_session: Any,
        cache: Any,
        show_progress: Any,
        output_dir: Any,
    ) -> None:
        start = calendar.minute_to_session(bars.index[0])
        end = calendar.minute_to_session(bars.index[-1])
        metadata = pd.DataFrame(
            [
                {
                    "start_date": start,
                    "end_date": end,
                    "auto_close_date": end + pd.Timedelta(days=1),
                    "symbol": symbol,
                    "exchange": "XBOM",
                }
            ]
        )
        minute_bar_writer.write(((0, bars),), show_progress=False)
        asset_db_writer.write(equities=metadata)
        adjustment_writer.write(
            splits=pd.DataFrame(
                {
                    "sid": pd.Series(dtype="int64"),
                    "ratio": pd.Series(dtype="float64"),
                    "effective_date": pd.Series(dtype="datetime64[ns]"),
                }
            ),
            dividends=pd.DataFrame(
                {
                    "sid": pd.Series(dtype="int64"),
                    "amount": pd.Series(dtype="float64"),
                    "ex_date": pd.Series(dtype="datetime64[ns]"),
                    "record_date": pd.Series(dtype="datetime64[ns]"),
                    "declared_date": pd.Series(dtype="datetime64[ns]"),
                    "pay_date": pd.Series(dtype="datetime64[ns]"),
                }
            ),
        )

    return ingest_fn


def _commission_model(cfg: BacktestConfig) -> Any:
    from zipline.finance.commission import CommissionModel

    class _ProjectCommission(CommissionModel):  # type: ignore[misc]
        def calculate(self, order: Any, transaction: Any) -> float:
            side = Side.BUY if transaction.amount > 0 else Side.SELL
            turnover = Decimal(str(abs(transaction.amount))) * Decimal(
                str(transaction.price)
            )
            return float(
                charges_for(side, cfg.segment, turnover, cfg.cost_config).total()
            )

    return _ProjectCommission()


def _trades_from_transactions(
    transactions: list[dict[str, Any]],
    cfg: BacktestConfig,
    bar_index: pd.DatetimeIndex,
) -> list[Trade]:
    trades: list[Trade] = []
    open_leg: dict[str, Any] | None = None

    def bar_pos(ts: pd.Timestamp) -> int:
        naive = ts.tz_convert("UTC").tz_localize(None)
        return int(bar_index.searchsorted(naive, side="right") - 1)

    for tx in transactions:
        amount = int(tx["amount"])
        if amount == 0:
            continue
        price = Decimal(str(tx["price"]))
        ts = pd.Timestamp(tx["dt"]).tz_convert(_IST)
        qty = abs(amount)
        if open_leg is None:
            open_leg = {
                "side": Side.BUY if amount > 0 else Side.SELL,
                "qty": qty,
                "time": ts.to_pydatetime(),
                "price": price,
                "pos": max(0, bar_pos(ts)),
            }
            continue

        entry = open_leg
        closed_qty = min(int(entry["qty"]), qty)
        if closed_qty <= 0:
            continue
        entry_price: Decimal = entry["price"]
        if entry["side"] is Side.BUY:
            gross = (price - entry_price) * closed_qty
            entry_charges = charges_for(
                Side.BUY, cfg.segment, entry_price * closed_qty, cfg.cost_config
            ).total()
            exit_charges = charges_for(
                Side.SELL, cfg.segment, price * closed_qty, cfg.cost_config
            ).total()
        else:
            gross = (entry_price - price) * closed_qty
            entry_charges = charges_for(
                Side.SELL, cfg.segment, entry_price * closed_qty, cfg.cost_config
            ).total()
            exit_charges = charges_for(
                Side.BUY, cfg.segment, price * closed_qty, cfg.cost_config
            ).total()
        total_charges = money(entry_charges + exit_charges)
        net = money(gross - total_charges)
        exit_pos = max(0, bar_pos(ts))
        trades.append(
            Trade(
                entry_time=entry["time"],
                exit_time=ts.to_pydatetime(),
                side=entry["side"].value,
                qty=closed_qty,
                entry_price=entry_price,
                exit_price=price,
                gross_pnl=money(gross),
                charges=total_charges,
                net_pnl=net,
                holding_bars=max(1, exit_pos - int(entry["pos"])),
                is_win=net > 0,
            )
        )
        if closed_qty == int(entry["qty"]):
            open_leg = None
        else:
            entry["qty"] = int(entry["qty"]) - closed_qty
    return trades


def run(
    df: pd.DataFrame,
    strategy: Any,
    config: BacktestConfig | None = None,
    *,
    cancel_check: Callable[[], bool] | None = None,
    symbol: str = "ASSET",
    **_unused: Any,
) -> BacktestResult:
    try:
        os.environ.setdefault(
            "ZIPLINE_ROOT", tempfile.mkdtemp(prefix="ss-zipline-")
        )
        from zipline import run_algorithm
        from zipline.api import order_target_percent, set_commission, set_slippage
        from zipline.api import symbol as zipline_symbol
        from zipline.data.bundles import ingest, register, unregister
        from zipline.finance.slippage import FixedSlippage
        from zipline.utils.calendar_utils import get_calendar
    except ImportError as exc:  # pragma: no cover - depends on optional extra
        raise EngineUnavailableError(
            "zipline engine selected but not installed; "
            "install with: pip install 'engine[zipline]'"
        ) from exc

    cfg = config or BacktestConfig()
    validate_input_frame(df)
    if len(df) == 0:
        raise ValueError("cannot run a backtest over zero bars")
    # shortcut: zipline adapter ingests minute bars only; add daily/session
    # bundle support when daily XBOM backtests are needed.
    if cfg.timeframe in {"1s", "1d", "15d", "1mo", "6mo", "1y"}:
        raise ValueError(
            "zipline engine supports intraday 1m-3h timeframes, "
            f"not {cfg.timeframe!r}"
        )

    bars, mask, timestamps, bar_index = _prepare_bars(df)
    signals = strategy_signal_series(df, strategy)[mask]
    ts_list = pd.DatetimeIndex(timestamps).to_pydatetime().tolist()
    limitations: list[str] = []
    dropped = int((~mask).sum())
    if dropped:
        limitations.append(f"dropped_{dropped}_off_calendar_bars")
    if cfg.signal_lag_bars != 1:
        limitations.append("zipline_fixed_signal_lag_1")

    safe_symbol = "".join(
        ch for ch in str(symbol).upper() if ch.isalnum() or ch in "._-"
    ) or "ASSET"
    bundle_name = f"ss_{uuid.uuid4().hex}"
    calendar = get_calendar("XBOM")
    ingest_fn = _build_ingest(bars, safe_symbol)

    signal_by_ts = {ts: int(signals[i]) for i, ts in enumerate(bar_index)}
    equity_by_ts: dict[pd.Timestamp, Decimal] = {}

    def initialize(context: Any) -> None:
        context.asset = zipline_symbol(safe_symbol)
        context.prev_desired = 0
        set_commission(us_equities=_commission_model(cfg))
        set_slippage(us_equities=FixedSlippage(spread=0))

    def handle_data(context: Any, data: Any) -> None:
        if cancel_check is not None and cancel_check():
            raise _EngineCancelled()
        naive = pd.Timestamp(context.datetime).tz_convert("UTC").tz_localize(None)
        if naive not in signal_by_ts:
            return
        equity_by_ts[naive] = Decimal(
            str(context.portfolio.portfolio_value)
        )
        signal = signal_by_ts[naive]
        if signal > 0:
            desired = 1
        elif signal < 0:
            desired = -1 if cfg.allow_short else 0
        else:
            desired = context.prev_desired
        if desired == context.prev_desired:
            return
        if desired == 0:
            order_target_percent(context.asset, 0)
        else:
            value = float(context.portfolio.portfolio_value)
            if cfg.sizing_rule.value == "pct_equity":
                fraction = float(cfg.sizing_value)
            elif cfg.sizing_rule.value == "fixed_qty":
                fraction = min(
                    1.0,
                    float(cfg.sizing_value)
                    * float(data.current(context.asset, "price"))
                    / value,
                )
            else:
                fraction = min(float(cfg.sizing_value), value) / value
            order_target_percent(context.asset, desired * fraction)
        context.prev_desired = desired

    try:
        start = calendar.minute_to_session(bars.index[0])
        end = calendar.session_offset(
            calendar.minute_to_session(bars.index[-1]), 1
        )
        # zipline keeps algorithm state in module globals, so serialize runs.
        with _REGISTER_LOCK:
            register(bundle_name, ingest_fn, calendar_name="XBOM")
            try:
                ingest(bundle_name)
                results = run_algorithm(
                    start=start,
                    end=end,
                    initialize=initialize,
                    capital_base=float(cfg.initial_capital),
                    handle_data=handle_data,
                    data_frequency="minute",
                    bundle=bundle_name,
                    trading_calendar=calendar,
                    default_extension=False,
                    metrics_set="default",
                )
            finally:
                try:
                    unregister(bundle_name)
                except Exception:  # noqa: BLE001 - cleanup is best-effort
                    pass
                root = os.environ.get("ZIPLINE_ROOT", "")
                if root:
                    shutil.rmtree(
                        os.path.join(root, "data", bundle_name),
                        ignore_errors=True,
                    )
    except _EngineCancelled:
        return cancelled_result("zipline")

    transactions: list[dict[str, Any]] = []
    for _, row in results.iterrows():
        transactions.extend(row.get("transactions") or [])
    trades = _trades_from_transactions(transactions, cfg, bar_index)

    equity_values: list[Decimal] = []
    last = Decimal(str(cfg.initial_capital))
    for ts in bar_index:
        last = equity_by_ts.get(ts, last)
        equity_values.append(last)

    return build_result(
        engine="zipline",
        trades=trades,
        equity_values=equity_values,
        timestamps=ts_list,
        config=cfg,
        limitations=limitations,
        extra_meta={"engine_version": "zipline-reloaded"},
    )
