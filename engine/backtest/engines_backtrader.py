"""Backtrader execution adapter.

Signals are produced by the Strategy Street strategy; backtrader owns order
management, portfolio accounting, and commission.  Market orders placed on a
bar fill at the next bar's open, matching the project's signal_lag_bars=1 rule.
"""

from __future__ import annotations

from decimal import Decimal
from typing import Any, Callable

import pandas as pd

from costs import Side, charges_for, money, schedule_is_effective
from metrics import Trade
from sdk.validator import validate_input_frame

from .engines import (
    EngineUnavailableError,
    build_result,
    cancelled_result,
    strategy_signal_series,
)
from .execution import _desired_qty
from .types import BacktestConfig, BacktestResult


class _EngineCancelled(Exception):
    pass


def _affordable_qty(
    config: BacktestConfig, price: Decimal, equity: Decimal, qty: int
) -> int:
    """Shrink qty until notional plus statutory charges fits available cash."""
    while qty > 0:
        charges = charges_for(
            Side.BUY, config.segment, price * qty, config.cost_config
        ).total()
        if price * qty + charges <= equity:
            return qty
        qty = max(0, min(qty - 1, int((equity - charges) / price)))
    return 0


def _commission_info(bt: Any, config: BacktestConfig) -> Any:
    """Route backtrader's per-fill commission through the project cost model."""

    class _ProjectCommission(bt.CommInfoBase):  # type: ignore[misc]
        params = (
            ("cost_config", None),
            ("segment", None),
            ("stocklike", True),
            ("commtype", bt.CommInfoBase.COMM_PERC),
        )

        def _getcommission(self, size: float, price: float, pseudoexec: bool) -> float:
            side = Side.BUY if size > 0 else Side.SELL
            turnover = Decimal(str(abs(size))) * Decimal(str(price))
            return float(
                charges_for(
                    side, self.p.segment, turnover, self.p.cost_config
                ).total()
            )

    return _ProjectCommission(
        cost_config=config.cost_config, segment=config.segment
    )


def run(
    df: pd.DataFrame,
    strategy: Any,
    config: BacktestConfig | None = None,
    *,
    cancel_check: Callable[[], bool] | None = None,
    **_unused: Any,
) -> BacktestResult:
    try:
        import backtrader as bt
    except ImportError as exc:  # pragma: no cover - depends on optional extra
        raise EngineUnavailableError(
            "backtrader engine selected but not installed; "
            "install with: pip install 'engine[backtrader]'"
        ) from exc

    cfg = config or BacktestConfig()
    validate_input_frame(df)
    if cfg.intraday:
        raise ValueError(
            "backtrader engine does not support intraday square-off; "
            "use the default or bar-by-bar engine"
        )
    n_bars = len(df)
    if n_bars == 0:
        raise ValueError("cannot run a backtest over zero bars")

    signals = strategy_signal_series(df, strategy)
    ts_list = pd.DatetimeIndex(df["bucket_time"]).to_pydatetime().tolist()
    limitations: list[str] = []
    if cfg.signal_lag_bars != 1:
        limitations.append("backtrader_fixed_signal_lag_1")
    if cfg.participation_cap_pct < Decimal("1"):
        limitations.append("backtrader_participation_cap_not_applied")
    if cfg.slippage_model.delta(Decimal("100"), cfg.tick_size) > 0:
        limitations.append("backtrader_slippage_model_not_applied")
    if cfg.stop_policy is not None:
        limitations.append("backtrader_stop_policy_not_applied")
    if cfg.risk_reward_ratio is not None:
        limitations.append("backtrader_risk_reward_not_applied")
    if any(
        not schedule_is_effective(cfg.cost_config, ts) for ts in ts_list
    ):
        limitations.append("cost_schedule_not_effective_for_trade_date")

    feed_df = df.set_index("bucket_time")[
        ["open", "high", "low", "close", "volume"]
    ].copy()
    feed_df.index = pd.DatetimeIndex(feed_df.index)
    if feed_df.index.tz is not None:
        feed_df.index = feed_df.index.tz_localize(None)
    feed = bt.feeds.PandasData(
        dataname=feed_df, datetime=None, openinterest=None
    )

    class _SignalStrategy(bt.Strategy):  # type: ignore[misc]
        params = (
            ("signals", None),
            ("config", None),
            ("ts_list", None),
            ("cancel_check", None),
            ("n_bars", 0),
            ("limitations", None),
            ("bar_pos", None),
        )

        def __init__(self) -> None:
            self._open: dict[str, Any] | None = None
            self.trades: list[Trade] = []
            self.equity_values: list[tuple[Any, Decimal]] = []

        def next_open(self) -> None:
            if self.p.cancel_check is not None and self.p.cancel_check():
                raise _EngineCancelled()
            # next_open runs before next() and len(self) still counts the
            # previous bar, so this is the index of the bar opening now.
            idx = min(len(self), self.p.n_bars - 1)
            if idx == 0:
                return
            signal = int(self.p.signals[idx - 1])
            cfg_inner: BacktestConfig = self.p.config
            price = Decimal(str(self.data.open[0]))
            equity = Decimal(str(self.broker.getvalue()))

            if not self.position:
                if signal > 0:
                    qty = _affordable_qty(
                        cfg_inner,
                        price,
                        equity,
                        _desired_qty(cfg_inner, price, equity),
                    )
                    if qty > 0:
                        self.buy(size=qty)
                elif signal < 0 and cfg_inner.allow_short:
                    qty = _desired_qty(cfg_inner, price, equity)
                    if qty > 0:
                        self.sell(size=qty)
            elif (self.position.size > 0 and signal < 0) or (
                self.position.size < 0 and signal > 0
            ):
                self.close()

        def next(self) -> None:
            idx = min(len(self) - 1, self.p.n_bars - 1)
            self.equity_values.append(
                (self.p.ts_list[idx], Decimal(str(self.broker.getvalue())))
            )

        def notify_order(self, order: Any) -> None:
            if order.status != order.Completed:
                return
            idx = int(self.p.bar_pos(order.executed.dt))
            ts = self.p.ts_list[idx]
            price = Decimal(str(order.executed.price))
            size = int(order.executed.size)
            comm = Decimal(str(order.executed.comm))
            if self._open is None:
                self._open = {
                    "side": Side.BUY if size > 0 else Side.SELL,
                    "qty": abs(size),
                    "idx": idx,
                    "time": ts,
                    "price": price,
                    "charges": comm,
                }
                return

            entry = self._open
            closed_qty = min(int(entry["qty"]), abs(size))
            if closed_qty <= 0:
                return
            entry_price: Decimal = entry["price"]
            gross = (
                (price - entry_price) * closed_qty
                if entry["side"] is Side.BUY
                else (entry_price - price) * closed_qty
            )
            entry_charges = money(
                Decimal(str(entry["charges"]))
                * Decimal(closed_qty)
                / Decimal(str(entry["qty"]))
            )
            total_charges = money(entry_charges + comm)
            net = money(gross - total_charges)
            self.trades.append(
                Trade(
                    entry_time=entry["time"],
                    exit_time=ts,
                    side=entry["side"].value,
                    qty=closed_qty,
                    entry_price=entry_price,
                    exit_price=price,
                    gross_pnl=money(gross),
                    charges=total_charges,
                    net_pnl=net,
                    holding_bars=max(1, idx - int(entry["idx"])),
                    is_win=net > 0,
                )
            )
            if closed_qty == int(entry["qty"]):
                self._open = None
            else:
                entry["qty"] = int(entry["qty"]) - closed_qty
                entry["charges"] = money(Decimal(str(entry["charges"])) - entry_charges)

        def stop(self) -> None:
            if self._open is None or self.p.n_bars == 0:
                return
            entry = self._open
            idx = self.p.n_bars - 1
            ts = self.p.ts_list[idx]
            price = Decimal(str(self.data.close[0]))
            qty = int(entry["qty"])
            entry_price: Decimal = entry["price"]
            if entry["side"] is Side.BUY:
                gross = (price - entry_price) * qty
                exit_charges = charges_for(
                    Side.SELL,
                    self.p.config.segment,
                    price * qty,
                    self.p.config.cost_config,
                ).total()
            else:
                gross = (entry_price - price) * qty
                exit_charges = charges_for(
                    Side.BUY,
                    self.p.config.segment,
                    price * qty,
                    self.p.config.cost_config,
                ).total()
            total_charges = money(Decimal(str(entry["charges"])) + exit_charges)
            net = money(gross - total_charges)
            self.trades.append(
                Trade(
                    entry_time=entry["time"],
                    exit_time=ts,
                    side=entry["side"].value,
                    qty=qty,
                    entry_price=entry_price,
                    exit_price=price,
                    gross_pnl=money(gross),
                    charges=total_charges,
                    net_pnl=net,
                    holding_bars=max(1, idx - int(entry["idx"])),
                    is_win=net > 0,
                )
            )
            self._open = None
            self.p.limitations.append("open_position_closed_at_end")
            if self.equity_values:
                last_ts, last_value = self.equity_values[-1]
                self.equity_values[-1] = (
                    last_ts,
                    money(last_value - exit_charges),
                )

    ts_index = pd.DatetimeIndex(ts_list)

    def _bar_pos(num_dt: float) -> int:
        ts = pd.Timestamp(bt.num2date(num_dt))
        if ts.tzinfo is None:
            ts = ts.tz_localize("Asia/Kolkata")
        pos = int(ts_index.searchsorted(ts, side="right")) - 1
        return max(0, min(n_bars - 1, pos))

    cerebro = bt.Cerebro(stdstats=False, cheat_on_open=True)
    cerebro.adddata(feed)
    cerebro.broker.setcash(float(cfg.initial_capital))
    cerebro.broker.addcommissioninfo(_commission_info(bt, cfg))
    cerebro.addstrategy(
        _SignalStrategy,
        signals=signals,
        config=cfg,
        ts_list=ts_list,
        cancel_check=cancel_check,
        n_bars=n_bars,
        limitations=limitations,
        bar_pos=_bar_pos,
    )
    try:
        run_strats = cerebro.run()
    except _EngineCancelled:
        return cancelled_result("backtrader")
    strat = run_strats[0]

    equity_values = [value for _, value in strat.equity_values]
    if len(equity_values) != n_bars:
        raise RuntimeError(
            "backtrader produced "
            f"{len(equity_values)} equity points for {n_bars} bars"
        )
    return build_result(
        engine="backtrader",
        trades=strat.trades,
        equity_values=equity_values,
        timestamps=ts_list,
        config=cfg,
        limitations=limitations,
        extra_meta={"engine_version": getattr(bt, "__version__", "")},
    )
