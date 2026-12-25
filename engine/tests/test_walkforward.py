"""Tests for SS-019 walk-forward (IS/OOS) harness and parameter grid."""

from __future__ import annotations

import hashlib
import json
import math
import subprocess
import sys
import time
from datetime import datetime, timedelta, timezone
from decimal import Decimal
from pathlib import Path

import pandas as pd
import pytest

from backtest import (
    BacktestConfig,
    SizingRule,
    expand_param_grid,
    rank_results,
    run,
    run_walkforward,
    split,
)
from backtest.walkforward import _with_warmup_context
from sdk import BaseStrategy
from sdk.examples import EMACrossStrategy

IST = timezone(timedelta(hours=5, minutes=30))
FIXTURE_CSV = Path(__file__).parent / "fixtures" / "ohlcv.csv"


def _make_bars(
    n: int,
    start: datetime | None = None,
    step_minutes: int = 5,
) -> pd.DataFrame:
    t0 = start or datetime(2024, 1, 1, 9, 15, tzinfo=IST)
    ts = [t0 + timedelta(minutes=step_minutes * i) for i in range(n)]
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


def _make_multi_session_bars(days: int = 10, bars_per_day: int = 10) -> pd.DataFrame:
    rows: list[dict[str, object]] = []
    cur_date = datetime(2024, 1, 1, 9, 15, tzinfo=IST)  # Monday
    added_days = 0
    idx = 0
    while added_days < days:
        if cur_date.weekday() < 5:
            for b in range(bars_per_day):
                ts = cur_date + timedelta(minutes=5 * b)
                c = 100.0 + 0.1 * idx + math.sin(idx / 3.0)
                rows.append(
                    {
                        "bucket_time": ts,
                        "open": c - 0.05,
                        "high": c + 0.5,
                        "low": c - 0.5,
                        "close": c,
                        "volume": 20_000,
                        "oi": 0,
                    }
                )
                idx += 1
            added_days += 1
        cur_date += timedelta(days=1)
    return pd.DataFrame(rows)


def test_split_70_30_on_1000_bars() -> None:
    df = _make_bars(1000)
    folds = split(df, is_pct=0.7, mode="chronological", folds=1)
    assert len(folds) == 1
    is_df, oos_df = folds[0]
    assert len(is_df) == 700
    assert len(oos_df) == 300
    assert is_df["bucket_time"].max() < oos_df["bucket_time"].min()


@pytest.mark.parametrize("mode", ["chronological", "rolling"])
def test_split_multifold_non_overlapping_oos(mode: str) -> None:
    df = _make_bars(1000)
    folds = split(df, is_pct=0.7, mode=mode, folds=4)  # type: ignore[arg-type]
    assert len(folds) == 4
    prev_oos_end = None
    for is_df, oos_df in folds:
        assert is_df["bucket_time"].max() < oos_df["bucket_time"].min()
        if prev_oos_end is not None:
            assert prev_oos_end < oos_df["bucket_time"].min()
        prev_oos_end = oos_df["bucket_time"].max()


def test_split_by_session_never_straddles_session() -> None:
    df = _make_multi_session_bars(days=10, bars_per_day=10)
    folds = split(df, is_pct=0.7, mode="chronological", folds=3, by_session=True)
    assert len(folds) == 3
    for is_df, oos_df in folds:
        is_dates = set(pd.to_datetime(is_df["bucket_time"]).dt.date)
        oos_dates = set(pd.to_datetime(oos_df["bucket_time"]).dt.date)
        assert is_dates.isdisjoint(oos_dates)
        assert is_df["bucket_time"].max() < oos_df["bucket_time"].min()


def test_param_grid_expansion_cap_and_ranking() -> None:
    grid = expand_param_grid({"b": [10, 20], "a": [1, 2]})
    assert grid == [
        {"a": 1, "b": 10},
        {"a": 1, "b": 20},
        {"a": 2, "b": 10},
        {"a": 2, "b": 20},
    ]

    with pytest.raises(ValueError, match="max_runs"):
        expand_param_grid({"a": [1, 2, 3], "b": [4, 5]}, max_runs=4)

    rows = [
        {"fold": 0, "params": {"x": 2}, "oos_metrics": {"sharpe": 1.0, "net_pnl": 100}},
        {"fold": 0, "params": {"x": 1}, "oos_metrics": {"sharpe": 1.0, "net_pnl": 100}},
        {
            "fold": 0,
            "params": {"x": 3},
            "oos_metrics": {"sharpe": None, "net_pnl": 500},
        },
        {"fold": 0, "params": {"x": 4}, "oos_metrics": {"sharpe": 2.0, "net_pnl": 50}},
    ]
    ranked = rank_results(rows, metric="sharpe")
    assert [r["params"]["x"] for r in ranked] == [4, 1, 2, 3]


def test_run_walkforward_4x4_and_trade_reconciliation() -> None:
    df = _make_bars(600)
    grid = {"ema_fast": [5, 9], "ema_slow": [15, 21]}
    cfg = BacktestConfig(
        timeframe="5m",
        initial_capital=Decimal("100000.00"),
        sizing_rule=SizingRule.FIXED_CAPITAL,
        sizing_value=Decimal("100000.00"),
    )

    res = run_walkforward(
        df,
        lambda **kw: EMACrossStrategy(**kw),
        grid,
        cfg,
        is_pct=0.7,
        mode="chronological",
        folds=4,
    )
    assert len(res.folds) == 16
    for row in res.folds:
        assert row["is_metrics"] is not None
        assert row["oos_metrics"] is not None
        assert "degradation" in row

    # Reconcile trade counts manually against direct vectorized runs
    fold_pairs = split(df, is_pct=0.7, mode="chronological", folds=4)
    combos = expand_param_grid(grid)
    manual_is_trades = 0
    manual_oos_trades = 0
    for is_df, oos_df in fold_pairs:
        for params in combos:
            is_strat = EMACrossStrategy(**params)
            oos_strat = EMACrossStrategy(**params)
            is_input, is_warmup = _with_warmup_context(df, is_df, is_strat)
            oos_input, oos_warmup = _with_warmup_context(df, oos_df, oos_strat)
            is_r = run(is_input, is_strat, cfg, warmup_rows=is_warmup)
            oos_r = run(oos_input, oos_strat, cfg, warmup_rows=oos_warmup)
            assert is_r.metrics is not None and oos_r.metrics is not None
            manual_is_trades += is_r.metrics.total_trades
            manual_oos_trades += oos_r.metrics.total_trades

    assert res.summary["total_is_trades"] == manual_is_trades
    assert res.summary["total_oos_trades"] == manual_oos_trades


def test_overfit_strategy_triggers_overfit_flag() -> None:
    # Build data that rises in the first 70% (IS) and falls in the last 30% (OOS)
    n = 400
    t0 = datetime(2024, 1, 1, 9, 15, tzinfo=IST)
    ts = [t0 + timedelta(minutes=5 * i) for i in range(n)]
    closes: list[float] = []
    for i in range(n):
        if i < 280:
            closes.append(100.0 + 0.5 * i + (1.0 if i % 2 == 0 else -0.5))
        else:
            closes.append(240.0 - 0.8 * (i - 280) + (0.5 if i % 2 == 0 else -1.0))
    opens = [closes[0]] + closes[:-1]
    df = pd.DataFrame(
        {
            "bucket_time": ts,
            "open": opens,
            "high": [max(o, c) + 0.5 for o, c in zip(opens, closes)],
            "low": [min(o, c) - 0.5 for o, c in zip(opens, closes)],
            "close": closes,
            "volume": [50_000] * n,
            "oi": [0] * n,
        }
    )

    class _MemorisedStrategy(BaseStrategy):
        params = {"bias": 1}

        def generate_signals(self, frame: pd.DataFrame) -> pd.DataFrame:
            out = frame.copy()
            # Trades every 2 bars: wins in rising IS, loses in falling OOS
            sigs = [
                1 if idx % 4 == 0 else (-1 if idx % 4 == 2 else 0)
                for idx in range(len(out))
            ]
            out["signal"] = sigs
            return out

    res = run_walkforward(
        df,
        lambda **kw: _MemorisedStrategy(**kw),
        {"bias": [1, 2]},
        is_pct=0.7,
        folds=2,
    )
    assert res.overfit_flag is True


def test_walkforward_determinism_json_hash() -> None:
    df = _make_bars(300)
    grid = {"ema_fast": [5, 9], "ema_slow": [15, 21]}
    r1 = run_walkforward(
        df, lambda **kw: EMACrossStrategy(**kw), grid, folds=2
    ).to_json()
    r2 = run_walkforward(
        df, lambda **kw: EMACrossStrategy(**kw), grid, folds=2
    ).to_json()
    h1 = hashlib.sha256(r1.encode("utf-8")).hexdigest()
    h2 = hashlib.sha256(r2.encode("utf-8")).hexdigest()
    assert h1 == h2


def test_walkforward_50k_bars_4x4_under_10s() -> None:
    df = _make_bars(50_000)
    grid = {"ema_fast": [5, 9], "ema_slow": [15, 21]}
    t_start = time.perf_counter()
    res = run_walkforward(
        df,
        lambda **kw: EMACrossStrategy(**kw),
        grid,
        is_pct=0.7,
        mode="chronological",
        folds=4,
    )
    elapsed = time.perf_counter() - t_start
    assert len(res.folds) == 16
    assert elapsed < 10.0, f"50k 4x4 walkforward took {elapsed:.2f}s (>= 10s)"


def test_walkforward_cli_json_output(tmp_path: Path) -> None:
    out_file = tmp_path / "wf.json"
    proc = subprocess.run(
        [
            sys.executable,
            "-m",
            "engine.backtest.walkforward",
            "--csv",
            str(FIXTURE_CSV),
            "--strategy",
            "ema_cross",
            "--grid",
            "ema_fast=5,9",
            "--grid",
            "ema_slow=15,21",
            "--folds",
            "2",
            "--json",
            str(out_file),
        ],
        capture_output=True,
        text=True,
        check=False,
    )
    assert proc.returncode == 0, proc.stderr
    payload = json.loads(out_file.read_text(encoding="utf-8"))
    assert payload["status"] == "ok"
    assert payload["num_folds"] == 2
    assert len(payload["folds"]) == 8
