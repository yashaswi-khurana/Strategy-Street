"""Tests for SS-018 Vectorized Single-Stock Backtest Engine."""

from __future__ import annotations

import json
import subprocess
import sys
from datetime import datetime, timedelta, timezone
from decimal import Decimal
from pathlib import Path

import numpy as np
import pandas as pd
import pytest

from backtest import (
    BacktestConfig,
    SizingRule,
    run,
    validate_backtest_result_schema,
)
from costs import Segment, Side, charges_for, fixed_ticks, round_trip_pnl
from sdk import BaseStrategy, StrategyContractError
from sdk.examples import BuyAndHoldStrategy, EMACrossStrategy

IST = timezone(timedelta(hours=5, minutes=30))
FIXTURE_CSV = Path(__file__).parent / "fixtures" / "ohlcv.csv"


class _ScriptedStrategy(BaseStrategy):
    def __init__(self, signals: list[int], overlays: list[str] | None = None) -> None:
        super().__init__()
        self._signals = signals
        if overlays:
            self.plot_overlays = overlays

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        df["signal"] = self._signals
        if "ema" in self.plot_overlays:
            df["ema"] = df["close"].astype(float)
        return df


def _make_df(
    opens: list[float],
    closes: list[float],
    volumes: list[int] | None = None,
) -> pd.DataFrame:
    n = len(opens)
    vols = volumes if volumes is not None else [10_000] * n
    ts = [
        datetime(2024, 1, 1, 9, 15, tzinfo=IST) + timedelta(minutes=5 * i)
        for i in range(n)
    ]
    return pd.DataFrame(
        {
            "bucket_time": ts,
            "open": opens,
            "high": [max(o, c) + 1.0 for o, c in zip(opens, closes)],
            "low": [min(o, c) - 1.0 for o, c in zip(opens, closes)],
            "close": closes,
            "volume": vols,
            "oi": [0] * n,
        }
    )


def test_scenario_1_winner_hand_computed_next_bar_open() -> None:
    # Signal BUY at bar 0 (executes at bar 1 open = 100.00)
    # Signal SELL at bar 2 (executes at bar 3 open = 110.00)
    df = _make_df(
        opens=[95.0, 100.0, 105.0, 110.0, 112.0],
        closes=[96.0, 104.0, 106.0, 111.0, 112.0],
    )
    strat = _ScriptedStrategy([1, 0, -1, 0, 0], overlays=["ema"])
    cfg = BacktestConfig(
        timeframe="5m",
        initial_capital=Decimal("100000.00"),
        sizing_rule=SizingRule.FIXED_QTY,
        sizing_value=Decimal("100"),
        participation_cap_pct=Decimal("1.0"),
        slippage_model=fixed_ticks(0),
    )
    res = run(df, strat, cfg)
    validate_backtest_result_schema(res.to_dict())

    assert res.status == "ok"
    assert len(res.trades) == 1
    t = res.trades[0]
    assert t.entry_time == df["bucket_time"].iloc[1].to_pydatetime()
    assert t.exit_time == df["bucket_time"].iloc[3].to_pydatetime()
    assert t.entry_price == Decimal("100.00")
    assert t.exit_price == Decimal("110.00")

    expected = round_trip_pnl(
        Decimal("100.00"), Decimal("110.00"), 100, Segment.EQUITY_INTRADAY
    )
    assert t.net_pnl == expected.net
    assert t.charges == expected.charges
    assert Decimal(str(res.equity[-1]["value"])) == Decimal("100000.00") + expected.net
    assert "ema" in res.indicator_series
    assert res.meta["signal_lag_bars"] == 1


def test_execution_lag_zero_changes_entry_price() -> None:
    df = _make_df(opens=[90.0, 100.0, 105.0, 110.0], closes=[92.0, 102.0, 106.0, 111.0])
    strat = _ScriptedStrategy([1, 0, -1, 0])
    lag1 = run(
        df,
        strat,
        BacktestConfig(
            sizing_rule=SizingRule.FIXED_QTY,
            sizing_value=Decimal("10"),
            participation_cap_pct=Decimal("1.0"),
            signal_lag_bars=1,
        ),
    )
    lag0 = run(
        df,
        strat,
        BacktestConfig(
            sizing_rule=SizingRule.FIXED_QTY,
            sizing_value=Decimal("10"),
            participation_cap_pct=Decimal("1.0"),
            signal_lag_bars=0,
        ),
    )
    assert lag1.trades[0].entry_price == Decimal("100.00")
    assert lag0.trades[0].entry_price == Decimal("90.00")


def test_scenario_2_loser_falling_momentum() -> None:
    # Monotonically falling series: buying bar 1 open (100), exiting bar 3 open (80)
    df = _make_df(
        opens=[110.0, 100.0, 90.0, 80.0, 70.0],
        closes=[105.0, 95.0, 85.0, 75.0, 65.0],
    )
    strat = _ScriptedStrategy([1, 0, -1, 0, 0])
    res = run(
        df,
        strat,
        BacktestConfig(
            sizing_rule=SizingRule.FIXED_QTY,
            sizing_value=Decimal("50"),
            participation_cap_pct=Decimal("1.0"),
        ),
    )
    assert res.metrics is not None
    assert res.metrics.net_pnl is not None and res.metrics.net_pnl < 0


def test_scenario_3_no_trade() -> None:
    df = _make_df(opens=[100.0, 101.0, 102.0], closes=[100.5, 101.5, 102.5])
    res = run(df, _ScriptedStrategy([0, 0, 0]))
    validate_backtest_result_schema(res.to_dict())
    assert res.trades == []
    assert res.metrics is not None
    assert res.metrics.total_trades == 0
    assert res.metrics.flags == ["no_trades"]
    assert res.equity[-1]["value"] == 100000.0


def test_scenario_4_participation_cap_limits_qty_and_records_limitation() -> None:
    df = _make_df(
        opens=[100.0, 100.0, 105.0, 110.0],
        closes=[100.0, 102.0, 106.0, 110.0],
        volumes=[200, 200, 200, 200],
    )
    strat = _ScriptedStrategy([1, 0, -1, 0])
    cfg = BacktestConfig(
        timeframe="1s",
        initial_capital=Decimal("100000.00"),
        sizing_rule=SizingRule.FIXED_CAPITAL,
        sizing_value=Decimal("100000.00"),
        participation_cap_pct=Decimal("0.10"),
    )
    res = run(df, strat, cfg)
    assert len(res.trades) == 1
    assert res.trades[0].qty == 20
    assert "participation_cap_clipped" in res.meta["limitations"]


def test_scenario_5_shorting_flag() -> None:
    df = _make_df(opens=[100.0, 100.0, 95.0, 90.0], closes=[100.0, 98.0, 92.0, 90.0])
    strat = _ScriptedStrategy([-1, 0, 0, 0])

    no_short = run(df, strat, BacktestConfig(allow_short=False))
    assert no_short.trades == []

    with_short = run(
        df,
        strat,
        BacktestConfig(
            allow_short=True,
            sizing_rule=SizingRule.FIXED_QTY,
            sizing_value=Decimal("10"),
            participation_cap_pct=Decimal("1.0"),
        ),
    )
    assert len(with_short.trades) == 1
    assert with_short.trades[0].side == "SELL"
    assert with_short.trades[0].net_pnl > 0
    assert with_short.meta["indicative"] is True


def test_intraday_squares_off_on_last_bar_and_allows_short() -> None:
    ts = [
        datetime(2024, 1, 1, 9, 15, tzinfo=IST) + timedelta(minutes=5 * i)
        for i in range(4)
    ] + [
        datetime(2024, 1, 2, 9, 15, tzinfo=IST) + timedelta(minutes=5 * i)
        for i in range(2)
    ]
    n = len(ts)
    df = pd.DataFrame(
        {
            "bucket_time": ts,
            "open": [100.0] * n,
            "high": [101.0] * n,
            "low": [99.0] * n,
            "close": [100.0] * n,
            "volume": [10_000] * n,
            "oi": [0] * n,
        }
    )
    cfg = BacktestConfig(
        timeframe="5m",
        intraday=True,
        allow_short=True,
        sizing_rule=SizingRule.FIXED_QTY,
        sizing_value=Decimal("10"),
        participation_cap_pct=Decimal("1.0"),
    )

    long_res = run(df, _ScriptedStrategy([1, 0, 0, 0, 0, 0]), cfg)
    assert len(long_res.trades) == 1
    assert long_res.trades[0].side == "BUY"
    assert long_res.trades[0].exit_time.date() == ts[3].date()
    assert long_res.trades[0].entry_time.date() == long_res.trades[0].exit_time.date()
    assert "intraday_session_close" in long_res.meta["limitations"]

    short_res = run(df, _ScriptedStrategy([-1, 0, 0, 0, 0, 0]), cfg)
    assert len(short_res.trades) == 1
    assert short_res.trades[0].side == "SELL"
    assert short_res.trades[0].entry_time.date() == short_res.trades[0].exit_time.date()


def test_pct_equity_vs_fixed_capital_recalculates_per_trade() -> None:
    # Trade 1 doubles equity (100 -> 200); Trade 2 should size larger under pct_equity
    df = _make_df(
        opens=[100.0, 100.0, 200.0, 200.0, 200.0, 220.0],
        closes=[100.0, 150.0, 200.0, 200.0, 210.0, 220.0],
        volumes=[100_000] * 6,
    )
    strat = _ScriptedStrategy([1, -1, 0, 1, -1, 0])
    pct_res = run(
        df,
        strat,
        BacktestConfig(
            initial_capital=Decimal("10000.00"),
            sizing_rule=SizingRule.PCT_EQUITY,
            sizing_value=Decimal("1.0"),
            participation_cap_pct=Decimal("1.0"),
        ),
    )
    fix_res = run(
        df,
        strat,
        BacktestConfig(
            initial_capital=Decimal("10000.00"),
            sizing_rule=SizingRule.FIXED_CAPITAL,
            sizing_value=Decimal("10000.00"),
            participation_cap_pct=Decimal("1.0"),
        ),
    )
    assert pct_res.trades[1].qty > fix_res.trades[1].qty


def test_bad_frames_rejected_with_typed_error() -> None:
    df = _make_df(opens=[100.0, 101.0], closes=[100.0, np.nan])
    with pytest.raises(StrategyContractError):
        run(df, _ScriptedStrategy([0, 0]))

    dup_df = _make_df(opens=[100.0, 101.0], closes=[100.0, 101.0])
    dup_df["bucket_time"] = [
        dup_df["bucket_time"].iloc[0],
        dup_df["bucket_time"].iloc[0],
    ]
    with pytest.raises(StrategyContractError):
        run(dup_df, _ScriptedStrategy([0, 0]))


def test_cancellation_stops_and_returns_cancelled() -> None:
    df = _make_df(opens=[100.0] * 20, closes=[100.0] * 20)
    res = run(df, _ScriptedStrategy([0] * 20), cancel_check=lambda: True)
    validate_backtest_result_schema(res.to_dict())
    assert res.status == "cancelled"


def test_buy_and_hold_analytical_check() -> None:
    df = _make_df(
        opens=[100.0, 100.0, 110.0, 120.0],
        closes=[100.0, 105.0, 115.0, 120.0],
        volumes=[10_000] * 4,
    )
    res = run(
        df,
        BuyAndHoldStrategy(),
        BacktestConfig(
            sizing_rule=SizingRule.FIXED_QTY,
            sizing_value=Decimal("10"),
            participation_cap_pct=Decimal("1.0"),
        ),
    )
    assert len(res.trades) == 1
    c_in = charges_for(Side.BUY, Segment.EQUITY_INTRADAY, Decimal("1000.00"))
    c_out = charges_for(Side.SELL, Segment.EQUITY_INTRADAY, Decimal("1200.00"))
    expected_net = Decimal("200.00") - c_in.total() - c_out.total()
    assert res.trades[0].net_pnl == expected_net
    assert Decimal(str(res.equity[-1]["value"])) == Decimal("100000.00") + expected_net


def test_cli_ema_cross_json_output(tmp_path: Path) -> None:
    out_file = tmp_path / "out.json"
    proc = subprocess.run(
        [
            sys.executable,
            "-m",
            "engine.backtest.run",
            "--csv",
            str(FIXTURE_CSV),
            "--strategy",
            "ema_cross",
            "--tf",
            "5m",
            "--capital",
            "100000",
            "--json",
            str(out_file),
        ],
        capture_output=True,
        text=True,
        check=False,
    )
    assert proc.returncode == 0, proc.stderr
    payload = json.loads(out_file.read_text(encoding="utf-8"))
    validate_backtest_result_schema(payload)
    assert payload["status"] == "ok"
    assert payload["meta"]["timeframe"] == "5m"
    # Verify EMACrossStrategy ran cleanly
    assert isinstance(EMACrossStrategy(), BaseStrategy)
