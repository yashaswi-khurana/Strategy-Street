"""Engine-owned risk:reward bracket tests."""

from __future__ import annotations

from datetime import datetime, timedelta, timezone
from decimal import Decimal

import pytest

from backtest.execution import ExecutionSimulator
from backtest.stop_policy import ATRStop, FixedPctStop
from backtest.types import SizingRule
from backtest.types import BacktestConfig
from worker.executor import _build_risk_reward_config, _parse_risk_reward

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


def test_intraday_short_rrr_bracket_and_target() -> None:
    times = _times(4)
    cfg = BacktestConfig(
        intraday=True,
        allow_short=True,
        sizing_rule=SizingRule.FIXED_QTY,
        sizing_value=Decimal("10"),
        participation_cap_pct=Decimal("1.0"),
        stop_policy=ATRStop(multiple=Decimal("1"), max_loss_pct=Decimal("1")),
        risk_reward_ratio=Decimal("3"),
    )
    sim = ExecutionSimulator(cfg, times, [t.isoformat() for t in times], trace=True)
    # SELL before any BUY -> short entry on bar 1 at 100, ATR=4 -> stop 104, target 88.
    sim.on_bar(0, -1, 100.0, 100.0, 100_000, low=99.0, high=101.0, atr=Decimal("4"))
    sim.on_bar(1, 0, 100.0, 100.0, 100_000, low=99.0, high=101.0, atr=Decimal("4"))
    assert sim.trace_rows is not None
    entry = sim.trace_rows[1]["events"][0]
    assert entry["side"] == "SELL"
    assert entry["stop_price"] == pytest.approx(104.0)
    assert entry["take_profit_price"] == pytest.approx(88.0)

    sim.on_bar(2, 0, 95.0, 90.0, 100_000, low=87.0, high=96.0, atr=Decimal("4"))
    assert len(sim.trades) == 1
    assert sim.trades[0].side == "SELL"
    assert sim.trades[0].exit_price == Decimal("88.0000")
    assert sim.trace_rows[2]["events"][0]["reason"] == "take_profit"


def test_rrr_skips_entry_when_atr_unavailable() -> None:
    times = _times(3)
    cfg = BacktestConfig(
        stop_policy=ATRStop(multiple=Decimal("0.5"), max_loss_pct=Decimal("1")),
        risk_reward_ratio=Decimal("6"),
    )
    sim = ExecutionSimulator(cfg, times, [t.isoformat() for t in times], trace=True)
    sim.on_bar(0, 1, 100.0, 100.0, 100_000, low=99.0, high=101.0, atr=None)
    sim.on_bar(1, 0, 100.0, 100.0, 100_000, low=99.0, high=101.0, atr=None)
    assert sim.trades == []
    assert sim.trace_rows is not None
    assert sim.trace_rows[1]["position"] is None
    assert "stop_distance_unavailable" in sim.limitations


def test_percent_mode_gives_fixed_1pct_stop_and_2pct_target() -> None:
    policy, ratio = _build_risk_reward_config(
        {"risk_reward": "1:2", "risk_reward_mode": "pct"}
    )
    assert isinstance(policy, FixedPctStop)
    assert policy.pct == Decimal("0.01")
    assert ratio == Decimal("2")

    times = _times(3)
    cfg = BacktestConfig(
        stop_policy=policy,
        risk_reward_ratio=ratio,
        sizing_rule=SizingRule.FIXED_QTY,
        sizing_value=Decimal("10"),
        participation_cap_pct=Decimal("1.0"),
    )
    sim = ExecutionSimulator(cfg, times, [t.isoformat() for t in times], trace=True)
    sim.on_bar(0, 1, 100.0, 100.0, 100_000, low=99.5, high=100.5)
    sim.on_bar(1, 0, 100.0, 100.0, 100_000, low=99.5, high=100.5)
    entry = sim.trace_rows[1]["events"][0]
    assert entry["stop_price"] == pytest.approx(99.0)
    assert entry["take_profit_price"] == pytest.approx(102.0)

    with pytest.raises(ValueError):
        _build_risk_reward_config({"risk_reward": "1:2", "risk_reward_mode": "bogus"})
    with pytest.raises(ValueError):
        _build_risk_reward_config({"risk_reward": "100:200", "risk_reward_mode": "pct"})
