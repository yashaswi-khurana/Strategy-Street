"""Tests for walk-forward robustness: sensitivity and trade bootstrap."""

from __future__ import annotations

import math
from datetime import datetime, timedelta, timezone
from decimal import Decimal

import pandas as pd

from backtest import (
    BacktestConfig,
    SizingRule,
    bootstrap_trade_sequence,
    parameter_sensitivity,
    run_robustness,
    run_walkforward,
)
from sdk.examples import EMACrossStrategy

IST = timezone(timedelta(hours=5, minutes=30))


def _make_bars(n: int) -> pd.DataFrame:
    t0 = datetime(2024, 1, 1, 9, 15, tzinfo=IST)
    ts = [t0 + timedelta(minutes=5 * i) for i in range(n)]
    closes = [100.0 + 0.05 * i + 2.5 * math.sin(i / 6.0) for i in range(n)]
    opens = [closes[0]] + closes[:-1]
    return pd.DataFrame(
        {
            "bucket_time": ts,
            "open": opens,
            "high": [max(o, c) + 0.5 for o, c in zip(opens, closes)],
            "low": [min(o, c) - 0.5 for o, c in zip(opens, closes)],
            "close": closes,
            "volume": [25_000] * n,
            "oi": [0] * n,
        }
    )


def _config() -> BacktestConfig:
    capital = Decimal("100000.00")
    return BacktestConfig(
        timeframe="5m",
        initial_capital=capital,
        sizing_rule=SizingRule.FIXED_CAPITAL,
        sizing_value=capital,
    )


def test_bootstrap_is_deterministic_and_bounded() -> None:
    pnls = [12.5, -8.0, 4.0, 21.0, -3.5, 9.0]
    first = bootstrap_trade_sequence(pnls, iterations=300, seed=11)
    second = bootstrap_trade_sequence(pnls, iterations=300, seed=11)

    assert first == second
    assert first["trades"] == 6
    assert first["iterations"] == 300
    assert 0.0 <= first["probability_of_profit"] <= 1.0

    net = first["net_pnl"]
    assert net["min"] <= net["p5"] <= net["p50"] <= net["p95"] <= net["max"]
    assert first["max_drawdown_pct"]["p5"] <= first["max_drawdown_pct"]["p95"]
    assert first["equity_band"][0] == {
        "step": 0,
        "p5": 0.0,
        "p25": 0.0,
        "p50": 0.0,
        "p75": 0.0,
        "p95": 0.0,
    }
    assert first["equity_band"][-1]["step"] == 6


def test_bootstrap_empty_trade_list_is_explicit() -> None:
    result = bootstrap_trade_sequence([], iterations=100)
    assert result["trades"] == 0
    assert result["probability_of_profit"] is None
    assert result["equity_band"] == []


def test_parameter_sensitivity_builds_two_param_heatmap() -> None:
    folds = [
        {
            "fold": 0,
            "params": {"fast": fast, "slow": slow},
            "is_metrics": {"sharpe": 1.0},
            "oos_metrics": {"sharpe": oos, "net_pnl": 100.0},
        }
        for fast in (5, 9)
        for slow in (15, 21)
        for oos in (0.5 if fast == 5 else 1.5,)
    ]
    result = parameter_sensitivity(folds, metric="sharpe")

    assert result["kind"] == "heatmap"
    assert result["x_param"] in ("fast", "slow")
    assert len(result["cells"]) == 4
    assert {cell["oos"] for cell in result["cells"]} == {0.5, 1.5}
    assert result["x_values"] and result["y_values"]


def test_walkforward_include_trades_is_opt_in() -> None:
    df = _make_bars(400)
    grid = {"ema_fast": [5, 9], "ema_slow": [15, 21]}
    lean = run_walkforward(df, EMACrossStrategy, grid, _config(), folds=2)
    rich = run_walkforward(
        df, EMACrossStrategy, grid, _config(), folds=2, include_trades=True
    )

    assert all("oos_trades" not in row for row in lean.folds)
    assert all("oos_trades" in row for row in rich.folds)
    assert any(row["oos_trades"] for row in rich.folds)


def test_run_robustness_report_shape() -> None:
    df = _make_bars(400)
    grid = {"ema_fast": [5, 9], "ema_slow": [15, 21]}
    result = run_robustness(
        df,
        EMACrossStrategy,
        grid,
        _config(),
        folds=2,
        bootstrap_iterations=200,
        bootstrap_seed=3,
    )

    walk = result["walkforward"]
    assert walk["status"] == "ok"
    assert walk["num_folds"] == 2
    assert result["best_params"]
    assert result["sensitivity"]["kind"] == "heatmap"
    assert result["bootstrap"]["iterations"] == 200
    assert len(result["oos_windows"]) == 2
    # Each fold picks parameters on IS and is judged on its own OOS segment.
    assert len(result["selection"]) == 2
    assert result["selection_summary"]["folds"] == 2
    assert result["selection_summary"]["most_common_params"]
    assert all("_oos_trades" not in row for row in result["selection"])
    # Trade sequences are consumed by the bootstrap, not echoed in the report.
    assert all("oos_trades" not in row for row in walk["folds"])
    assert all("oos_trades" not in row for row in walk["ranked"])
