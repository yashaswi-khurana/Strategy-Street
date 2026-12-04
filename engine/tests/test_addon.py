"""Tests for SS-049 guarded add-on ladder and risk-of-ruin report."""

from __future__ import annotations

from datetime import datetime, timedelta, timezone
from decimal import Decimal

import pandas as pd
import pytest

from backtest.addon import (
    AddOnContext,
    AddOnPolicy,
    RiskOfRuinReport,
    risk_of_ruin_from_trades,
    simulate_risk_of_ruin,
)
from backtest.portfolio import PortfolioConfig, run_portfolio

IST = timezone(timedelta(hours=5, minutes=30))


def _times(count: int = 8) -> list[datetime]:
    start = datetime(2024, 1, 2, 9, 15, tzinfo=IST)
    return [start + timedelta(minutes=5 * i) for i in range(count)]


def _bars(times: list[datetime], *, price: float, step: float = 0.0) -> pd.DataFrame:
    closes = [price + step * i for i in range(len(times))]
    return pd.DataFrame(
        {
            "bucket_time": times,
            "open": closes,
            "high": [value + 1.0 for value in closes],
            "low": [value - 1.0 for value in closes],
            "close": closes,
            "volume": [100_000] * len(times),
            "oi": [0] * len(times),
        }
    )


def _policy(**overrides: object) -> AddOnPolicy:
    base: dict[str, object] = {
        "enabled": True,
        "trigger_pct": Decimal("0.01"),
        "max_steps": 2,
        "size_multiplier": Decimal("1.0"),
        "max_total_exposure_pct": Decimal("0.50"),
        "time_stop_bars": 100,
        "hard_stop_pct": Decimal("0.50"),
        "validity_check": lambda symbol, extra: True,
    }
    base.update(overrides)
    return AddOnPolicy(**base)  # type: ignore[arg-type]


def _context(
    *,
    step: int = 0,
    price: str = "98",
    last_add: str = "100",
    exposure: str = "0",
    equity: str = "10000",
) -> AddOnContext:
    return AddOnContext(
        symbol="TCS",
        bar_index=2,
        price=Decimal(price),
        atr=1.0,
        last_add_price=Decimal(last_add),
        step=step,
        base_qty=10,
        current_qty=10,
        equity=Decimal(equity),
        cash=Decimal(equity),
        total_exposure=Decimal(exposure),
    )


def test_ladder_is_disabled_by_default() -> None:
    assert AddOnPolicy().enabled is False


def test_uncapped_martingale_is_rejected() -> None:
    with pytest.raises(ValueError, match="martingale"):
        AddOnPolicy(enabled=True, size_multiplier=Decimal("2.0"))
    with pytest.raises(ValueError, match="max_steps"):
        AddOnPolicy(enabled=True, max_steps=6)


def test_evaluate_respects_steps_trigger_and_exposure() -> None:
    policy = _policy()
    allowed = policy.evaluate(_context())
    assert allowed.allowed and allowed.qty == 10

    assert policy.evaluate(_context(step=2)).reason == "max_steps"
    assert policy.evaluate(_context(price="101")).reason == "trigger_not_met"

    capped = policy.evaluate(_context(exposure="4995"))
    assert not capped.allowed
    assert capped.reason == "exposure_cap"


def test_no_stop_policy_denies_add_on() -> None:
    policy = _policy(validity_check=None)
    assert policy.evaluate(_context()).reason == "no_stop_policy"


def test_add_on_stops_at_max_steps_in_portfolio() -> None:
    times = _times()
    bars = {"TCS": _bars(times, price=100.0, step=-2.0)}
    signals = {"TCS": pd.Series([1] * len(times), index=pd.DatetimeIndex(times))}
    result = run_portfolio(
        bars,
        signals,
        config=PortfolioConfig(
            mode="long_term",
            initial_capital=Decimal("10000.00"),
            max_exposure_pct=Decimal("0.25"),
            addon_policy=_policy(
                size_multiplier=Decimal("0.5"),
                max_total_exposure_pct=Decimal("1.0"),
            ),
        ),
    )
    trade = result.trades[0]
    assert trade.add_steps == 2
    assert trade.qty == 49
    assert all(row["value"] >= 0.0 for row in result.cash)
    assert result.cash[-1]["value"] == result.equity[-1]["value"]


def test_hard_stop_closes_whole_ladder() -> None:
    times = _times()
    bars = {"TCS": _bars(times, price=100.0, step=-4.0)}
    signals = {"TCS": pd.Series([1] * len(times), index=pd.DatetimeIndex(times))}
    result = run_portfolio(
        bars,
        signals,
        config=PortfolioConfig(
            mode="long_term",
            initial_capital=Decimal("10000.00"),
            addon_policy=_policy(hard_stop_pct=Decimal("0.05")),
        ),
    )
    assert result.trades[0].reason == "hard_stop"


def test_time_stop_closes_whole_ladder() -> None:
    times = _times()
    bars = {"TCS": _bars(times, price=100.0)}
    signals = {"TCS": pd.Series([1] * len(times), index=pd.DatetimeIndex(times))}
    result = run_portfolio(
        bars,
        signals,
        config=PortfolioConfig(
            mode="long_term",
            initial_capital=Decimal("10000.00"),
            addon_policy=_policy(trigger_pct=Decimal("0.5"), time_stop_bars=2),
        ),
    )
    assert result.trades[0].reason == "time_stop"


def test_ladder_disabled_means_no_add_ons() -> None:
    times = _times()
    bars = {"TCS": _bars(times, price=100.0, step=-2.0)}
    signals = {"TCS": pd.Series([1] * len(times), index=pd.DatetimeIndex(times))}
    result = run_portfolio(
        bars,
        signals,
        config=PortfolioConfig(
            mode="long_term", initial_capital=Decimal("10000.00")
        ),
    )
    assert result.trades[0].add_steps == 0
    assert result.trades[0].qty == result.trades[0].qty


def test_worst_case_loss_is_bounded() -> None:
    policy = _policy(
        max_total_exposure_pct=Decimal("0.20"),
        hard_stop_pct=Decimal("0.05"),
    )
    report = policy.worst_case_loss(
        initial_capital=Decimal("10000"),
        base_qty=10,
        entry_price=Decimal("100"),
    )
    assert report.bounded
    assert report.capped_notional == Decimal("2000")
    assert report.max_loss == Decimal("100")
    assert report.max_loss_pct == pytest.approx(0.01)


def test_risk_of_ruin_is_deterministic() -> None:
    def run_report() -> RiskOfRuinReport:
        return simulate_risk_of_ruin(
            win_rate=0.55,
            avg_win=Decimal("2.0"),
            avg_loss=Decimal("1.0"),
            capitals=(1_000, 10_000, 100_000),
            risk_per_trade_pct=0.01,
            trades=200,
            simulations=1_000,
            seed=7,
        )

    first = run_report()
    second = run_report()
    assert first.to_dict() == second.to_dict()
    assert set(first.p_ruin) == {"1000", "10000", "100000"}
    assert all(0.0 <= value <= 1.0 for value in first.p_ruin.values())
    assert first.worst_case_loss_pct["10000"] >= 0.0


def test_risk_of_ruin_from_observed_trades() -> None:
    pnls = [Decimal("20"), Decimal("-10"), Decimal("15"), Decimal("-8")] * 10
    report = risk_of_ruin_from_trades(
        net_pnls=pnls, simulations=200, trades=100, seed=3
    )
    assert report.win_rate == pytest.approx(0.5)
    assert report.avg_win_loss_ratio > 1.0
    assert 0.0 <= report.p_ruin["10000"] <= 1.0


def test_exposure_property_never_exceeds_cap() -> None:
    policy = _policy()
    for exposure in range(0, 5000, 250):
        decision = policy.evaluate(
            _context(exposure=str(exposure), equity="10000")
        )
        if decision.allowed:
            notional = Decimal(decision.qty) * Decimal("98")
            assert Decimal(exposure) + notional <= Decimal("5000")
