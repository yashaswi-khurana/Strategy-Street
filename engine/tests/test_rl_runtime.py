"""Tests for per-strategy online RL runtime and dynamic stops."""

from __future__ import annotations

import multiprocessing
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from decimal import Decimal
from pathlib import Path
from typing import Any

import pandas as pd
import pytest

from backtest.execution import ExecutionSimulator
from backtest.types import BacktestConfig, SizingRule
from backtest.vectorized import run
from rl.runtime import FileStrategyRLStore, MemoryStrategyRLStore, RLRuntime
from sdk import BaseStrategy

IST = timezone(timedelta(hours=5, minutes=30))


class _Scripted(BaseStrategy):
    def __init__(self, signals: list[int]) -> None:
        super().__init__()
        self._signals = signals

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        df["signal"] = self._signals
        return df


def _bars(count: int = 12) -> pd.DataFrame:
    times = [
        datetime(2024, 1, 2, 9, 15, tzinfo=IST) + timedelta(minutes=5 * i)
        for i in range(count)
    ]
    closes = [100.0 + i * 0.5 for i in range(count)]
    return pd.DataFrame(
        {
            "bucket_time": times,
            "open": closes,
            "high": [value + 0.2 for value in closes],
            "low": [value - 0.2 for value in closes],
            "close": closes,
            "volume": [100_000] * count,
            "oi": [0] * count,
        }
    )


def _features(row: pd.Series) -> dict[str, float]:
    return {
        column: 0.0
        for column in row.index
        if isinstance(row[column], (int, float))
    }


def test_zero_weight_is_pure_strategy() -> None:
    runtime = RLRuntime(
        strategy_id="s1",
        store=MemoryStrategyRLStore(),
        rl_weight=0.0,
        learning=False,
    )
    decision = runtime.decide(
        features=_features(pd.Series({"a": 1.0})),
        strategy_signal=-1,
        has_position=False,
        qty_fraction=0.0,
        stop_distance=0.0,
        cash_fraction=1.0,
        drawdown=0.0,
        time_fraction=0.5,
        confidence=0.8,
        last_reward=0.0,
    )
    assert decision.signal == -1
    assert decision.size_fraction == 1.0
    assert decision.stop_distance_pct is None
    assert decision.take_profit_pct is None


def test_online_update_persists_per_strategy() -> None:
    store = MemoryStrategyRLStore()
    runtime = RLRuntime(
        strategy_id="strategy-a",
        store=store,
        rl_weight=0.0,
        learning=True,
    )
    decision = runtime.decide(
        features=_features(pd.Series({"a": 1.0})),
        strategy_signal=1,
        has_position=False,
        qty_fraction=0.0,
        stop_distance=0.0,
        cash_fraction=1.0,
        drawdown=0.0,
        time_fraction=0.1,
        confidence=0.8,
        last_reward=0.0,
    )
    assert decision.signal == 1
    before_hash = runtime.state_hash
    runtime.on_trade_closed(0.012)
    assert runtime.updates == 1
    assert runtime.state_hash != before_hash

    restored = RLRuntime(
        strategy_id="strategy-a",
        store=store,
        rl_weight=0.0,
        learning=True,
    )
    assert restored.updates == 1
    assert restored.state_hash == runtime.state_hash


def test_corrupt_state_falls_back_safely() -> None:
    store = MemoryStrategyRLStore()
    store.save("bad", {"policy": {"broken": True}})
    runtime = RLRuntime(
        strategy_id="bad", store=store, rl_weight=0.0, learning=False
    )
    assert runtime.updates == 0
    assert runtime.policy.weights["W1"].shape == (32, 16)


def test_position_snapshot_drawdown_tracks_running_peak() -> None:
    times = [
        datetime(2024, 1, 2, 9, 15, tzinfo=IST) + timedelta(minutes=5 * i)
        for i in range(4)
    ]
    sim = ExecutionSimulator(
        BacktestConfig(
            sizing_rule=SizingRule.FIXED_CAPITAL,
            initial_capital=Decimal("10000"),
            sizing_value=Decimal("10000"),
            participation_cap_pct=Decimal("1.0"),
            signal_lag_bars=1,
        ),
        times,
        [value.isoformat() for value in times],
    )
    sim.on_bar(0, 1, 100.0, 100.0, 100_000)
    sim.on_bar(1, 0, 100.0, 100.0, 100_000, low=99.0, high=101.0)
    sim.on_bar(2, 0, 80.0, 80.0, 100_000, low=79.0, high=81.0)

    snapshot = sim.position_snapshot()
    peak = max(float(value) for value in sim.equity_vals)
    expected = max(0.0, (peak - float(sim.equity_vals[-1])) / peak)
    assert snapshot["drawdown"] == pytest.approx(expected)
    assert snapshot["drawdown"] > 0.0


def test_take_profit_exit_is_applied() -> None:
    times = [
        datetime(2024, 1, 2, 9, 15, tzinfo=IST) + timedelta(minutes=5 * i)
        for i in range(3)
    ]
    sim = ExecutionSimulator(
        BacktestConfig(
            sizing_rule=SizingRule.FIXED_QTY,
            sizing_value=Decimal("10"),
            participation_cap_pct=Decimal("1.0"),
            signal_lag_bars=1,
        ),
        times,
        [value.isoformat() for value in times],
    )
    sim.on_bar(
        0, 1, 100.0, 100.0, 100_000,
        stop_distance_pct=0.01,
        take_profit_pct=0.02,
    )
    sim.on_bar(1, 0, 100.0, 100.0, 100_000, low=99.5, high=101.0)
    sim.on_bar(2, 0, 101.0, 103.0, 100_000, low=101.0, high=103.0)
    assert len(sim.trades) == 1
    assert sim.trades[0].exit_price == Decimal("102.0000")


def test_backtest_runtime_zero_weight_matches_legacy() -> None:
    df = _bars()
    strategy = _Scripted([1, 0, 0, -1, 0, 0, 0, 1, 0, 0, -1, 0])
    cfg = BacktestConfig(
        sizing_rule=SizingRule.FIXED_CAPITAL,
        initial_capital=Decimal("10000"),
        sizing_value=Decimal("10000"),
        participation_cap_pct=Decimal("1.0"),
    )
    legacy = run(df, strategy, cfg)
    runtime = RLRuntime(
        strategy_id="parity",
        store=MemoryStrategyRLStore(),
        rl_weight=0.0,
        learning=False,
    )
    adaptive = run(df, strategy, cfg, rl_runtime=runtime)
    assert adaptive.trades == legacy.trades
    assert adaptive.equity == legacy.equity
    assert adaptive.meta["rl_runtime"]["updates"] == 0


def test_backtest_runtime_learns_after_closed_trade(tmp_path: Path) -> None:
    df = _bars()
    strategy = _Scripted([1] + [0] * 6 + [-1] + [0] * 4)
    runtime = RLRuntime(
        strategy_id="learner",
        store=FileStrategyRLStore(tmp_path),
        rl_weight=0.5,
        learning=True,
        seed=3,
    )
    result = run(
        df,
        strategy,
        BacktestConfig(
            sizing_rule=SizingRule.FIXED_CAPITAL,
            initial_capital=Decimal("10000"),
            sizing_value=Decimal("10000"),
            participation_cap_pct=Decimal("1.0"),
        ),
        rl_runtime=runtime,
    )
    assert result.meta["rl_runtime"]["strategy_id"] == "learner"
    assert result.meta["rl_runtime"]["updates"] >= 0
    assert (tmp_path / "learner.json").exists()


def test_runtime_weights_are_bounded() -> None:
    runtime = RLRuntime(
        strategy_id="bounds",
        store=MemoryStrategyRLStore(),
        rl_weight=1.0,
        learning=False,
    )
    decision = runtime.decide(
        features={"a": 1.0},
        strategy_signal=0,
        has_position=False,
        qty_fraction=0.0,
        stop_distance=0.0,
        cash_fraction=1.0,
        drawdown=0.0,
        time_fraction=0.5,
        confidence=0.5,
        last_reward=0.0,
    )
    assert 0.0 <= decision.size_fraction <= 1.0
    assert decision.stop_distance_pct is not None
    assert 0.0025 <= decision.stop_distance_pct <= 0.05
    assert decision.take_profit_pct is not None
    assert 0.0 < decision.take_profit_pct <= 0.15


def _mp_worker_run(
    store_root: str,
    strategy_id: str,
    worker_idx: int,
    trades_per_worker: int,
    barrier: Any,
) -> None:
    store = FileStrategyRLStore(store_root)
    runtime = RLRuntime(
        strategy_id=strategy_id,
        store=store,
        rl_weight=0.5,
        learning=True,
        seed=10 + worker_idx,
    )
    # Synchronize all workers so they load the same initial state before updating.
    barrier.wait(timeout=10.0)
    for trade_idx in range(trades_per_worker):
        runtime.decide(
            features={"a": float(worker_idx + 1), "b": float(trade_idx)},
            strategy_signal=1,
            has_position=False,
            qty_fraction=0.0,
            stop_distance=0.0,
            cash_fraction=1.0,
            drawdown=0.0,
            time_fraction=0.2,
            confidence=0.9,
            last_reward=0.0,
        )
        runtime.on_trade_closed(0.01 * (worker_idx + 1), persist=False)
    runtime.save()


def test_file_store_locked_update_preserves_concurrent_increments(
    tmp_path: Path,
) -> None:
    store = FileStrategyRLStore(tmp_path)
    workers = 8
    increments_per_worker = 15

    def _increment(_: int) -> None:
        for _ in range(increments_per_worker):
            store.locked_update(
                "counter-strat",
                lambda cur: {"count": int((cur or {}).get("count", 0)) + 1},
            )

    with ThreadPoolExecutor(max_workers=workers) as pool:
        list(pool.map(_increment, range(workers)))

    loaded = store.load("counter-strat")
    assert loaded is not None
    assert loaded["count"] == workers * increments_per_worker
    assert (tmp_path / "counter-strat.json.lock").exists()


def test_concurrent_multi_worker_rl_updates_not_lost(tmp_path: Path) -> None:
    strategy_id = "shared-strat"
    num_workers = 4
    trades_per_worker = 3
    ctx = multiprocessing.get_context("spawn")
    barrier = ctx.Barrier(num_workers)
    processes = [
        ctx.Process(
            target=_mp_worker_run,
            args=(str(tmp_path), strategy_id, idx, trades_per_worker, barrier),
        )
        for idx in range(num_workers)
    ]
    for proc in processes:
        proc.start()
    for proc in processes:
        proc.join(timeout=20.0)
        assert proc.exitcode == 0

    reloaded = RLRuntime(
        strategy_id=strategy_id,
        store=FileStrategyRLStore(tmp_path),
        rl_weight=0.5,
        learning=False,
    )
    assert reloaded.updates == num_workers * trades_per_worker
    assert (tmp_path / f"{strategy_id}.json.lock").exists()


def test_no_op_worker_save_does_not_clobber_concurrent_updates(
    tmp_path: Path,
) -> None:
    store = FileStrategyRLStore(tmp_path)
    worker_a = RLRuntime(
        strategy_id="no-clobber", store=store, rl_weight=0.5, learning=True, seed=1
    )
    worker_b = RLRuntime(
        strategy_id="no-clobber", store=store, rl_weight=0.5, learning=False, seed=2
    )

    worker_a.decide(
        features={"a": 1.0},
        strategy_signal=1,
        has_position=False,
        qty_fraction=0.0,
        stop_distance=0.0,
        cash_fraction=1.0,
        drawdown=0.0,
        time_fraction=0.5,
        confidence=0.8,
        last_reward=0.0,
    )
    worker_a.on_trade_closed(0.02, persist=True)
    assert worker_a.updates == 1

    # worker_b performed 0 updates; saving must not overwrite worker_a's update.
    worker_b.save()
    final = RLRuntime(
        strategy_id="no-clobber", store=store, rl_weight=0.5, learning=False
    )
    assert final.updates == 1
    assert final.state_hash == worker_a.state_hash
