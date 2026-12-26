"""Engine-owned risk:reward bracket tests."""

from __future__ import annotations

from datetime import datetime, timedelta, timezone
from decimal import Decimal

import pytest

from backtest.execution import ExecutionSimulator
from backtest.stop_policy import FixedPctStop
from backtest.types import BacktestConfig
from worker.executor import _parse_risk_reward

IST = timezone(timedelta(hours=5, minutes=30))


def _times(n: int) -> list[datetime]:
    start = datetime(2026, 1, 5, 9, 15, tzinfo=IST)
    return [start + timedelta(minutes=15 * i) for i in range(n)]


def test_risk_reward_bracket_uses_ratio_times_stop_distance() -> None:
    times = _times(4)
    cfg = BacktestConfig(
        stop_policy=FixedPctStop(
            pct=Decimal("0.01"), max_loss_pct=Decimal("0.05")
        ),
        risk_reward_ratio=Decimal("6"),
    )
    sim = ExecutionSimulator(cfg, times, [t.isoformat() for t in times], trace=True)
    sim.on_bar(0, 1, 100.0, 100.0, 100_000, low=99.0, high=101.0)
    sim.on_bar(1, 0, 100.0, 100.0, 100_000, low=99.5, high=101.0)
    assert sim.trace_rows is not None
    entry = sim.trace_rows[1]["events"][0]
    assert entry["stop_price"] == pytest.approx(99.0)
    assert entry["take_profit_price"] == pytest.approx(106.0)

    sim.on_bar(2, 0, 100.0, 106.0, 100_000, low=99.5, high=106.0)
    assert len(sim.trades) == 1
    assert sim.trades[0].exit_time == times[2]
    assert sim.trace_rows[2]["events"][0]["reason"] == "take_profit"


def test_risk_reward_config_rejects_non_positive_ratio() -> None:
    with pytest.raises(ValueError):
        BacktestConfig(risk_reward_ratio=Decimal("0"))


def test_parse_risk_reward() -> None:
    assert _parse_risk_reward({}) is None
    risk, reward = _parse_risk_reward({"risk_reward": "0.5:3"})
    assert risk == Decimal("0.5")
    assert reward == Decimal("3")
    with pytest.raises(ValueError):
        _parse_risk_reward({"risk_reward": "3"})
    with pytest.raises(ValueError):
        _parse_risk_reward({"risk_reward": "0:3"})
