"""Tests for SS-051 shadow mode, diff, promotion gate and drift."""

from __future__ import annotations

from datetime import datetime, timedelta, timezone
from decimal import Decimal

import pandas as pd

from rl.shadow import (
    ShadowConfig,
    ShadowDecision,
    ShadowReport,
    check_calibration_drift,
    diff_runs,
    evaluate_promotion,
    export_feedback_dataset,
    run_shadow,
)

IST = timezone(timedelta(hours=5, minutes=30))


def _bars(closes: list[float]) -> pd.DataFrame:
    times = [
        datetime(2024, 1, 2, 9, 15, tzinfo=IST) + timedelta(minutes=5 * i)
        for i in range(len(closes))
    ]
    return pd.DataFrame(
        {
            "bucket_time": times,
            "open": closes,
            "high": [value + 1 for value in closes],
            "low": [value - 1 for value in closes],
            "close": closes,
            "volume": [10_000] * len(closes),
            "oi": [0] * len(closes),
        }
    )


class _OrderSink:
    def __init__(self) -> None:
        self.calls = 0

    def send(self, order: object) -> None:
        _ = order
        self.calls += 1


def test_shadow_records_decisions_and_sends_no_orders() -> None:
    sink = _OrderSink()
    result = run_shadow(
        _bars([100, 101, 104, 105, 104, 103]),
        [1, 0, -1, 0, 0, 0],
        symbol="TCS",
        confidence=[0.8] * 6,
        model_version="model-v1",
        config=ShadowConfig(initial_equity=Decimal("10000")),
        order_sink=sink,
    )
    assert sink.calls == 0
    assert result.meta["orders_sent"] == 0
    assert result.trades == 1
    assert any(decision.action == "enter" for decision in result.decisions)
    exit_decisions = [
        decision for decision in result.decisions if decision.action == "exit"
    ]
    assert exit_decisions
    assert exit_decisions[0].counterfactual_pnl is not None
    assert exit_decisions[0].model_version == "model-v1"
    assert exit_decisions[0].confidence == 0.8


def test_shadow_is_deterministic() -> None:
    bars = _bars([100, 101, 104, 105, 104, 103])
    signals = [1, 0, -1, 0, 0, 0]
    first = run_shadow(
        bars,
        signals,
        symbol="TCS",
        confidence=[0.7] * 6,
        model_version="m1",
    )
    second = run_shadow(
        bars,
        signals,
        symbol="TCS",
        confidence=[0.7] * 6,
        model_version="m1",
    )
    assert first.to_dict() == second.to_dict()


def test_diff_reports_first_divergence() -> None:
    backtest = [{"timestamp": "t1", "symbol": "TCS", "side": "BUY", "qty": 10}]
    paper = [{"timestamp": "t1", "symbol": "TCS", "side": "BUY", "qty": 10}]
    shadow = [{"timestamp": "t1", "symbol": "TCS", "side": "BUY", "qty": 9}]
    report = diff_runs(backtest, paper, shadow)
    assert report.matched == 0
    assert report.first_divergence is not None
    assert "qty divergence" in report.first_divergence


def test_diff_matches_identical_runs() -> None:
    trades = [
        {"timestamp": "t1", "symbol": "TCS", "side": "BUY", "qty": 10},
        {"timestamp": "t2", "symbol": "INFY", "side": "BUY", "qty": 5},
    ]
    report = diff_runs(trades, trades, trades)
    assert report.matched == 2
    assert report.matched_pct == 100.0
    assert report.first_divergence is None


def _report(returns: tuple[float, ...], trades: int) -> ShadowReport:
    decision = ShadowDecision(
        timestamp="2024-01-02T09:15:00+05:30",
        symbol="TCS",
        base_signal=1,
        confidence=0.8,
        chosen_size=10,
        model_version="m1",
        counterfactual_pnl=returns[0] if returns else None,
        action="exit",
    )
    return ShadowReport(
        symbol="TCS",
        model_version="m1",
        decisions=(decision,),
        equity=(10000.0, 10100.0),
        net_pnl=sum(returns),
        returns=returns,
        max_drawdown_pct=1.0,
        trades=trades,
        meta={"orders_sent": 0},
    )


def test_promotion_gate_blocks_untrained_and_passes_qualified() -> None:
    blocked = evaluate_promotion(
        _report((), 0),
        ece=0.02,
        config=ShadowConfig(min_days=1, min_trades=1),
    )
    assert not blocked.passed
    assert "insufficient_trades" in blocked.reasons

    qualified = evaluate_promotion(
        _report((0.01,) * 20, 20),
        ece=0.02,
        config=ShadowConfig(min_days=1, min_trades=1),
    )
    assert qualified.passed, qualified.reasons


def test_promotion_gate_rejects_bad_calibration_and_drawdown() -> None:
    result = evaluate_promotion(
        _report((0.01,) * 20, 20),
        ece=0.50,
        config=ShadowConfig(max_ece=0.10, max_drawdown_pct=0.5),
    )
    assert "calibration_ece_above_threshold" in result.reasons
    assert "drawdown_above_threshold" in result.reasons


def test_calibration_drift_triggers_retrain() -> None:
    alert = check_calibration_drift(0.05, 0.20, threshold=0.05)
    assert alert.drifted
    assert alert.retrain_recommended
    assert "retrain" in alert.message
    stable = check_calibration_drift(0.05, 0.06, threshold=0.05)
    assert not stable.drifted


def test_feedback_dataset_is_reproducible() -> None:
    result = run_shadow(
        _bars([100, 101, 104, 105, 104, 103]),
        [1, 0, -1, 0, 0, 0],
        symbol="TCS",
        confidence=[0.8] * 6,
        model_version="model-v1",
    )
    first = export_feedback_dataset(result.decisions)
    second = export_feedback_dataset(result.decisions)
    assert first.sha256 == second.sha256
    assert first.payload == second.payload
    assert first.rows == len(result.decisions)
    assert len(first.sha256) == 64
