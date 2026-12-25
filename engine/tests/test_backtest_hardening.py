"""Regression tests for backtest execution and metric hardening fixes."""

from __future__ import annotations

from datetime import date, datetime, timedelta, timezone
from decimal import Decimal

import numpy as np
import pandas as pd
import pytest

from backtest import (
    BacktestConfig,
    ExecutionSimulator,
    SizingRule,
    bootstrap_trade_sequence,
    compare_stop_policies,
    run,
    run_engine,
    run_portfolio,
    run_walkforward,
)
from backtest.addon import risk_of_ruin_from_trades, simulate_risk_of_ruin
from backtest.engines_zipline import _trades_from_transactions
from backtest.portfolio import PortfolioConfig
from backtest.stop_policy import FixedPctStop
from costs import (
    DEFAULT_COST_CONFIG,
    Segment,
    Side,
    charges_for,
    fill_price,
    percent,
)
from metrics import Trade, bars_per_year_for, compute
from sandbox.runner import _child_env
from sdk import BaseStrategy, StrategyContractError, execute_strategy

IST = timezone(timedelta(hours=5, minutes=30))


def _times(n: int, start: datetime | None = None) -> list[datetime]:
    base = start or datetime(2024, 1, 2, 9, 15, tzinfo=IST)
    return [base + timedelta(minutes=5 * i) for i in range(n)]


def _df(
    opens: list[float],
    closes: list[float] | None = None,
    *,
    lows: list[float] | None = None,
    highs: list[float] | None = None,
    volumes: list[int] | None = None,
) -> pd.DataFrame:
    n = len(opens)
    closes = closes if closes is not None else list(opens)
    if lows is None:
        lows = [min(o, c) - 1.0 for o, c in zip(opens, closes)]
    if highs is None:
        highs = [max(o, c) + 1.0 for o, c in zip(opens, closes)]
    return pd.DataFrame(
        {
            "bucket_time": _times(n),
            "open": opens,
            "high": highs,
            "low": lows,
            "close": closes,
            "volume": volumes if volumes is not None else [100_000] * n,
            "oi": [0] * n,
        }
    )


class _Scripted(BaseStrategy):
    def __init__(self, signals: list[int]) -> None:
        super().__init__()
        self._signals = signals

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        df["signal"] = self._signals
        return df


class _LookaheadStrategy(BaseStrategy):
    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        df["signal"] = (df["close"].shift(-1) > df["close"]).astype(int)
        return df


class _MutatingStrategy(BaseStrategy):
    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        df["close"] = df["close"] + 100.0
        df["signal"] = 0
        return df


def _config(**overrides: object) -> BacktestConfig:
    base: dict[str, object] = {
        "sizing_rule": SizingRule.FIXED_QTY,
        "sizing_value": Decimal("10"),
        "participation_cap_pct": Decimal("1.0"),
        "segment": Segment.EQUITY_INTRADAY,
    }
    base.update(overrides)
    return BacktestConfig(**base)  # type: ignore[arg-type]


def test_vectorized_rejects_lookahead_strategy() -> None:
    df = _df([100.0, 101.0, 102.0, 103.0, 104.0])
    with pytest.raises(StrategyContractError):
        execute_strategy(_LookaheadStrategy(), df)
    with pytest.raises(StrategyContractError):
        run(df, _LookaheadStrategy(), _config())


def test_vectorized_rejects_modified_ohlcv() -> None:
    df = _df([100.0, 101.0, 102.0])
    with pytest.raises(StrategyContractError):
        run(df, _MutatingStrategy(), _config())


def test_signal_lag_zero_is_rejected() -> None:
    with pytest.raises(ValueError):
        BacktestConfig(signal_lag_bars=0)
    with pytest.raises(ValueError):
        PortfolioConfig(signal_lag_bars=0)


def test_fixed_qty_is_capped_by_capital() -> None:
    df = _df([100.0] * 4, volumes=[10_000_000] * 4)
    res = run(
        df,
        _Scripted([1, 0, -1, 0]),
        _config(
            initial_capital=Decimal("10000"),
            sizing_value=Decimal("100000"),
        ),
    )
    assert len(res.trades) == 1
    trade = res.trades[0]
    assert trade.qty < 100_000
    assert trade.qty * trade.entry_price <= Decimal("10000")
    assert "capital_cap_clipped" in res.meta["limitations"]


def test_new_position_stop_checked_on_entry_bar() -> None:
    df = _df(
        [100.0, 100.0, 100.0, 100.0],
        lows=[99.0, 98.0, 99.0, 99.0],
        highs=[101.0, 101.0, 101.0, 101.0],
    )
    res = run(
        df,
        _Scripted([1, 0, 0, 0]),
        _config(
            stop_policy=FixedPctStop(
                pct=Decimal("0.01"), max_loss_pct=Decimal("0.05")
            )
        ),
    )
    assert len(res.trades) == 1
    trade = res.trades[0]
    assert trade.entry_time == trade.exit_time
    assert trade.exit_time == df["bucket_time"].iloc[1].to_pydatetime()
    assert trade.exit_price <= Decimal("99.00")
    assert res.meta["stop_hits"] == 1


def test_take_profit_does_not_reenter_on_same_bar() -> None:
    times = _times(4)
    sim = ExecutionSimulator(
        _config(),
        times,
        [t.isoformat() for t in times],
    )
    sim.on_bar(0, 1, 100.0, 100.0, 100_000, take_profit_pct=0.02, low=99.0, high=101.0)
    sim.on_bar(1, 1, 100.0, 100.0, 100_000, take_profit_pct=0.02, low=99.0, high=101.0)
    sim.on_bar(2, 0, 100.0, 100.0, 100_000, low=99.0, high=103.0)
    sim.on_bar(3, 0, 100.0, 100.0, 100_000, low=99.0, high=101.0)
    assert len(sim.trades) == 1
    assert sim.trades[0].exit_time == times[2]
    assert sim._pos is None


def test_exit_orders_respect_participation_cap() -> None:
    times = _times(4)
    sim = ExecutionSimulator(
        _config(participation_cap_pct=Decimal("0.10")),
        times,
        [t.isoformat() for t in times],
    )
    sim.on_bar(0, 1, 100.0, 100.0, 100_000, low=99.0, high=101.0)
    sim.on_bar(1, -1, 100.0, 100.0, 100_000, low=99.0, high=101.0)
    sim.on_bar(2, 0, 100.0, 100.0, 0, low=99.0, high=101.0)
    sim.on_bar(3, 0, 100.0, 100.0, 0, low=99.0, high=101.0)
    assert len(sim.trades) == 0
    assert sim._pos is not None
    assert "exit_participation_capped" in sim.limitations


def test_portfolio_signal_exit_fills_at_bar_open() -> None:
    times = _times(3)
    df = pd.DataFrame(
        {
            "bucket_time": times,
            "open": [100.0, 100.0, 120.0],
            "high": [101.0, 101.0, 131.0],
            "low": [99.0, 99.0, 119.0],
            "close": [100.0, 100.0, 130.0],
            "volume": [100_000] * 3,
            "oi": [0] * 3,
        }
    )
    signal = pd.Series([1, -1, 0], index=pd.DatetimeIndex(times))
    res = run_portfolio(
        {"A": df},
        {"A": signal},
        config=PortfolioConfig(
            mode="long_term",
            initial_capital=Decimal("10000"),
            max_positions=1,
        ),
    )
    assert len(res.trades) == 1
    assert res.trades[0].exit_price == Decimal("120.00")


def test_portfolio_volatility_sizing_excludes_execution_bar_close() -> None:
    times = _times(6)

    def run_with_execution_close(modified: bool) -> dict[str, int]:
        a = _df(
            [100.0, 101.0, 102.0, 100.0, 100.0, 100.0],
            [100.0, 101.0, 102.0, 100.0, 100.0, 100.0],
        )
        b = _df(
            [100.0, 102.0, 104.0, 100.0, 100.0, 100.0],
            [100.0, 102.0, 104.0, 100.0, 100.0, 100.0],
        )
        if modified:
            a.loc[3, "close"] = 150.0
            b.loc[3, "close"] = 50.0
        signals = {
            symbol: pd.Series([0, 0, 1, -1, 0, 0], index=pd.DatetimeIndex(times))
            for symbol in ("A", "B")
        }
        result = run_portfolio(
            {"A": a, "B": b},
            signals,
            config=PortfolioConfig(
                mode="long_term",
                initial_capital=Decimal("10000"),
                max_positions=2,
                allocation="volatility",
            ),
        )
        return {trade.symbol: trade.qty for trade in result.trades}

    assert run_with_execution_close(False) == run_with_execution_close(True)


def test_portfolio_signal_lag_skips_missing_symbol_bars() -> None:
    a_times = [
        datetime(2024, 1, 2, 9, 15, tzinfo=IST),
        datetime(2024, 1, 2, 9, 25, tzinfo=IST),
    ]
    b_times = [
        datetime(2024, 1, 2, 9, 15, tzinfo=IST),
        datetime(2024, 1, 2, 9, 20, tzinfo=IST),
        datetime(2024, 1, 2, 9, 25, tzinfo=IST),
    ]
    def bars_at(times: list[datetime]) -> pd.DataFrame:
        return pd.DataFrame(
            {
                "bucket_time": times,
                "open": [100.0] * len(times),
                "high": [101.0] * len(times),
                "low": [99.0] * len(times),
                "close": [100.0] * len(times),
                "volume": [100_000] * len(times),
                "oi": [0] * len(times),
            }
        )

    result = run_portfolio(
        {"A": bars_at(a_times), "B": bars_at(b_times)},
        {
            "A": pd.Series([1, 0], index=pd.DatetimeIndex(a_times)),
            "B": pd.Series([0, 0, 0], index=pd.DatetimeIndex(b_times)),
        },
        config=PortfolioConfig(
            mode="long_term",
            initial_capital=Decimal("10000"),
            max_positions=1,
        ),
    )
    assert len(result.trades) == 1
    assert result.trades[0].entry_time == a_times[1]


def test_portfolio_equal_allocation_reserves_slots() -> None:
    times = _times(6)
    signals = {
        "A": pd.Series([1, 0, 0, 0, 0, 0], index=pd.DatetimeIndex(times)),
        "B": pd.Series([0, 0, 1, 0, 0, 0], index=pd.DatetimeIndex(times)),
    }
    result = run_portfolio(
        {"A": _df([100.0] * 6), "B": _df([100.0] * 6)},
        signals,
        config=PortfolioConfig(
            mode="long_term",
            initial_capital=Decimal("10000"),
            max_positions=2,
            allocation="equal",
        ),
    )
    entered = {trade.symbol for trade in result.trades}
    assert entered == {"A", "B"}


def test_cost_schedule_effective_date_is_enforced_and_flagged() -> None:
    with pytest.raises(ValueError):
        charges_for(
            Side.BUY,
            Segment.EQUITY_DELIVERY,
            Decimal("1000"),
            DEFAULT_COST_CONFIG,
            trade_date=date(2025, 12, 31),
        )
    res = run(_df([100.0] * 3), _Scripted([0, 0, 0]), _config())
    assert "cost_schedule_not_effective_for_trade_date" in res.meta["limitations"]


def test_tick_rounding_is_adverse_for_slippage() -> None:
    buy = fill_price(
        Side.BUY,
        Decimal("100.00"),
        Decimal("0.05"),
        percent(Decimal("0.0002")),
    )
    sell = fill_price(
        Side.SELL,
        Decimal("100.00"),
        Decimal("0.05"),
        percent(Decimal("0.0002")),
    )
    assert buy == Decimal("100.05")
    assert sell == Decimal("99.95")


def test_partial_timeframe_annualisation_matches_market_calendar() -> None:
    assert bars_per_year_for("10m") == 38 * 252
    assert bars_per_year_for("30m") == 13 * 252
    assert bars_per_year_for("3h") == 3 * 252


def test_bootstrap_drawdown_uses_peak_equity() -> None:
    result = bootstrap_trade_sequence(
        [50000.0, -50000.0],
        iterations=1,
        seed=1,
        initial_capital=100000.0,
    )
    assert result["max_drawdown_pct"]["mean"] == pytest.approx(33.3333, abs=1e-3)


def test_risk_of_ruin_preserves_break_even_outcomes() -> None:
    report = risk_of_ruin_from_trades(
        net_pnls=[Decimal("10"), Decimal("-10"), Decimal("0")],
        simulations=100,
        trades=50,
    )
    assert report.break_even_rate == pytest.approx(1 / 3)
    flat = simulate_risk_of_ruin(
        win_rate=0.0,
        break_even_rate=1.0,
        avg_win=Decimal("1"),
        avg_loss=Decimal("1"),
        simulations=20,
        trades=10,
    )
    assert all(value == 0.0 for value in flat.p_ruin.values())


def test_stop_eval_does_not_mix_sharpe_and_currency_scores() -> None:
    class _NoTrade(BaseStrategy):
        def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
            df["signal"] = 0
            return df

    df = _df([100.0 + i for i in range(30)])
    report = compare_stop_policies(
        df,
        _NoTrade(),
        {
            "fixed": FixedPctStop(Decimal("0.01")),
            "probabilistic": FixedPctStop(Decimal("0.02")),
        },
    )
    assert report.rows[0].sharpe is None
    assert report.rows[0].score is None


def test_metrics_gross_profit_and_loss_use_gross_pnl() -> None:
    def trade(net: Decimal, gross: Decimal, charges: Decimal) -> Trade:
        return Trade(
            entry_time=datetime(2024, 1, 2, 9, 15, tzinfo=IST),
            exit_time=datetime(2024, 1, 2, 9, 20, tzinfo=IST),
            side="BUY",
            qty=1,
            entry_price=Decimal("100"),
            exit_price=Decimal("102"),
            gross_pnl=gross,
            charges=charges,
            net_pnl=net,
            holding_bars=1,
            is_win=net > 0,
        )

    trades = [
        trade(Decimal("1.00"), Decimal("2.00"), Decimal("1.00")),
        trade(Decimal("-2.50"), Decimal("-2.00"), Decimal("0.50")),
    ]
    eq = pd.Series(
        [100000.0, 100001.0, 99998.5],
        index=pd.DatetimeIndex(_times(3)),
        dtype=np.float64,
    )
    metrics = compute(trades, eq, bars_per_year="1d")
    assert metrics.gross_profit == Decimal("2.00")
    assert metrics.gross_loss == Decimal("-2.00")


def test_sandbox_local_child_env_exposes_source_package() -> None:
    env = _child_env("local")
    assert "PYTHONPATH" in env
    root = __import__("pathlib").Path(__file__).resolve().parents[1]
    assert str(root) in env["PYTHONPATH"]


def test_external_engines_reject_intraday_and_report_ignored_settings() -> None:
    pytest.importorskip("backtrader")
    df = _df([100.0 + 0.1 * i for i in range(10)], volumes=[20_000] * 10)
    strategy = _Scripted([0] * 10)
    with pytest.raises(ValueError):
        run_engine("backtrader", df, strategy, BacktestConfig(intraday=True))
    res = run_engine(
        "backtrader",
        df,
        strategy,
        _config(
            participation_cap_pct=Decimal("0.10"),
            slippage_model=percent(Decimal("0.001")),
            stop_policy=FixedPctStop(Decimal("0.01")),
        ),
    )
    limitations = res.meta["limitations"]
    assert "backtrader_participation_cap_not_applied" in limitations
    assert "backtrader_slippage_model_not_applied" in limitations
    assert "backtrader_stop_policy_not_applied" in limitations


def test_zipline_trade_reconstruction_closes_open_and_reversal_excess() -> None:
    cfg = BacktestConfig(segment=Segment.EQUITY_DELIVERY)
    index = pd.DatetimeIndex(
        [
            pd.Timestamp("2024-01-02 03:45"),
            pd.Timestamp("2024-01-02 03:50"),
        ]
    )
    lone = _trades_from_transactions(
        [
            {
                "dt": pd.Timestamp("2024-01-02 03:45", tz="UTC"),
                "amount": 10,
                "price": 100.0,
            }
        ],
        cfg,
        index,
    )
    assert len(lone) == 1 and lone[0].qty == 10

    reversal = _trades_from_transactions(
        [
            {
                "dt": pd.Timestamp("2024-01-02 03:45", tz="UTC"),
                "amount": 10,
                "price": 100.0,
            },
            {
                "dt": pd.Timestamp("2024-01-02 03:50", tz="UTC"),
                "amount": -15,
                "price": 110.0,
            },
        ],
        cfg,
        index,
        final_price=Decimal("105"),
    )
    assert len(reversal) == 2
    assert reversal[0].qty == 10 and reversal[0].side == "BUY"
    assert reversal[1].qty == 5 and reversal[1].side == "SELL"


def test_walkforward_uses_pre_oos_warmup_history() -> None:
    class _RollingMean(BaseStrategy):
        params = {"window": 3}

        def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
            out = df.copy()
            ma = out["close"].rolling(int(self.params["window"])).mean()
            out["signal"] = (out["close"] > ma).astype(int)
            return out

    n = 30
    closes = [100.0 + i for i in range(n)]
    df = pd.DataFrame(
        {
            "bucket_time": _times(n),
            "open": [c - 0.5 for c in closes],
            "high": [c + 1.0 for c in closes],
            "low": [c - 1.0 for c in closes],
            "close": closes,
            "volume": [100_000] * n,
            "oi": [0] * n,
        }
    )
    result = run_walkforward(
        df,
        _RollingMean,
        {"window": [3]},
        BacktestConfig(
            sizing_rule=SizingRule.FIXED_CAPITAL,
            sizing_value=Decimal("100000"),
            segment=Segment.EQUITY_DELIVERY,
        ),
        folds=1,
        include_trades=True,
    )
    assert result.summary["total_oos_trades"] >= 1
    assert result.folds[0]["oos_trades"]
