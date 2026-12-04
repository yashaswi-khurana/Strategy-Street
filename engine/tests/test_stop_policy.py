"""Tests for SS-056 probabilistic stop model, policies and execution."""

from __future__ import annotations

from dataclasses import dataclass
from datetime import datetime, timedelta, timezone
from decimal import Decimal
from pathlib import Path
from typing import Any, Mapping

import numpy as np
import pandas as pd

from backtest.addon import AddOnPolicy
from backtest.portfolio import PortfolioConfig, run_portfolio
from backtest.stop_eval import compare_stop_policies
from backtest.stop_policy import ATRStop, FixedPctStop, atr_series
from backtest.types import BacktestConfig, SizingRule
from backtest.vectorized import run
from costs import fixed_ticks
from ml.features import FEATURE_COLUMNS
from ml.stop_model import (
    StopModelConfig,
    StopRiskModel,
    load_stop_model,
    save_stop_model,
)
from sdk import BaseStrategy

IST = timezone(timedelta(hours=5, minutes=30))


def _frame(rows: int = 600, seed: int = 5) -> pd.DataFrame:
    rng = np.random.default_rng(seed)
    start = datetime(2024, 1, 2, 9, 15, tzinfo=IST)
    records: list[dict[str, Any]] = []
    for index in range(rows):
        signal = float(rng.normal())
        win = bool(rng.random() < 1.0 / (1.0 + np.exp(-1.5 * signal)))
        record: dict[str, Any] = {
            column: float(rng.normal()) for column in FEATURE_COLUMNS
        }
        record.update(
            {
                "bucket_time": start + timedelta(minutes=5 * index),
                "ret_1": signal,
                "label": 1 if win else -1,
                "label_return": 0.01 if win else -0.008,
                "mae_pct": -abs(float(rng.normal(0.005, 0.004))),
                "mfe_pct": abs(float(rng.normal(0.01, 0.005))),
            }
        )
        records.append(record)
    return pd.DataFrame(records)


def _ohlcv(
    times: list[datetime],
    opens: list[float],
    closes: list[float],
) -> pd.DataFrame:
    return pd.DataFrame(
        {
            "bucket_time": times,
            "open": opens,
            "high": [max(o, c) + 0.5 for o, c in zip(opens, closes)],
            "low": [min(o, c) - 0.5 for o, c in zip(opens, closes)],
            "close": closes,
            "volume": [100_000] * len(times),
            "oi": [0] * len(times),
        }
    )


class _Pattern(BaseStrategy):
    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        pattern = [1, 0, -1, 0]
        df["signal"] = [pattern[i % len(pattern)] for i in range(len(df))]
        return df


class _Scripted(BaseStrategy):
    def __init__(self, signals: list[int]) -> None:
        super().__init__()
        self._signals = signals

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        df["signal"] = self._signals
        return df


@dataclass(frozen=True)
class _FakeProbabilistic:
    name: str = "probabilistic"
    max_loss_pct: Decimal = Decimal("0.02")

    def stop_distance(
        self,
        entry_price: Decimal,
        *,
        atr: Decimal | None,
        context: Mapping[str, Any] | None,
        qty: int,
    ) -> Decimal:
        _ = (entry_price, atr, context, qty)
        return self.max_loss_pct


def _fast_stop_config(**overrides: object) -> StopModelConfig:
    base: dict[str, object] = {
        "risk_quantile": 0.9,
        "max_loss_pct": Decimal("0.03"),
        "stop_grid": tuple(
            Decimal(str(value)) for value in (0.005, 0.01, 0.02, 0.03)
        ),
        "n_estimators": 40,
        "seed": 7,
    }
    base.update(overrides)
    return StopModelConfig(**base)  # type: ignore[arg-type]


def test_stop_model_calibration_and_cap() -> None:
    model = StopRiskModel.train(_frame(), config=_fast_stop_config())
    assert 0.0 <= model.metrics["calibration_coverage"] <= 1.0
    recommendation = model.recommend(
        Decimal("100"), _frame().iloc[[0]], qty=10
    )
    assert recommendation.distance_pct <= Decimal("0.03")
    assert recommendation.stop_price < Decimal("100")
    assert recommendation.max_loss_amount == (
        Decimal("100") * 10 * recommendation.distance_pct
    ).quantize(Decimal("0.01"))
    assert len(recommendation.top_features) == 5
    assert 0.0 <= recommendation.probability_stop_hit <= 1.0


def test_fixed_and_atr_stops_are_hard_capped() -> None:
    fixed = FixedPctStop(pct=Decimal("0.10"), max_loss_pct=Decimal("0.02"))
    assert (
        fixed.stop_distance(
            Decimal("100"), atr=None, context=None, qty=1
        )
        == Decimal("0.02")
    )
    atr = ATRStop(multiple=Decimal("2"), max_loss_pct=Decimal("0.03"))
    assert (
        atr.stop_distance(
            Decimal("100"), atr=Decimal("10"), context=None, qty=1
        )
        == Decimal("0.03")
    )


def test_gap_through_stop_fills_at_open() -> None:
    times = [
        datetime(2024, 1, 2, 9, 15, tzinfo=IST) + timedelta(minutes=5 * i)
        for i in range(4)
    ]
    df = _ohlcv(times, opens=[100, 100, 90, 91], closes=[100, 100, 90, 91])
    result = run(
        df,
        _Scripted([1, 0, 0, 0]),
        BacktestConfig(
            sizing_rule=SizingRule.FIXED_QTY,
            sizing_value=Decimal("10"),
            participation_cap_pct=Decimal("1.0"),
            slippage_model=fixed_ticks(0),
            stop_policy=FixedPctStop(
                pct=Decimal("0.01"), max_loss_pct=Decimal("0.05")
            ),
        ),
    )
    assert len(result.trades) == 1
    assert result.trades[0].entry_price == Decimal("100.00")
    assert result.trades[0].exit_price == Decimal("90.00")
    assert result.meta["stop_hits"] == 1
    assert result.meta["stop_out_rate"] == 1.0


def test_atr_series_is_causal() -> None:
    times = [
        datetime(2024, 1, 2, 9, 15, tzinfo=IST) + timedelta(minutes=5 * i)
        for i in range(20)
    ]
    df = _ohlcv(times, opens=[100.0] * 20, closes=[100.0] * 20)
    baseline = atr_series(df)
    mutated = df.copy()
    mutated.loc[10:, ["open", "high", "low", "close"]] *= 5.0
    changed = atr_series(mutated)
    pd.testing.assert_series_equal(baseline.iloc[:10], changed.iloc[:10])


def test_stop_comparison_reports_and_gates() -> None:
    times = [
        datetime(2024, 1, 2, 9, 15, tzinfo=IST) + timedelta(minutes=5 * i)
        for i in range(30)
    ]
    df = _ohlcv(
        times,
        opens=[100.0 + i * 0.2 for i in range(30)],
        closes=[100.1 + i * 0.2 for i in range(30)],
    )
    strategy = _Pattern()
    report = compare_stop_policies(
        df,
        strategy,
        {
            "fixed": FixedPctStop(Decimal("0.01")),
            "atr": ATRStop(Decimal("2")),
            "probabilistic": _FakeProbabilistic(),
        },
    )
    payload = report.to_dict()
    assert {row["name"] for row in payload["rows"]} == {
        "fixed",
        "atr",
        "probabilistic",
    }
    assert payload["best_baseline"] in ("fixed", "atr")
    assert isinstance(payload["probabilistic_accepted"], bool)


def test_stop_artifact_is_reproducible(tmp_path: Path) -> None:
    frame = _frame()
    first = StopRiskModel.train(frame, config=_fast_stop_config())
    second = StopRiskModel.train(frame, config=_fast_stop_config())
    first_result = save_stop_model(first, artifact_dir=tmp_path / "a")
    second_result = save_stop_model(second, artifact_dir=tmp_path / "b")
    assert first_result.artifact_sha256 == second_result.artifact_sha256
    assert first_result.artifact_path is not None
    assert second_result.artifact_path is not None
    assert first_result.artifact_path.read_bytes() == (
        second_result.artifact_path.read_bytes()
    )
    loaded = load_stop_model(first_result.artifact_path)
    assert loaded.config.max_loss_pct == Decimal("0.03")


def test_portfolio_stop_distance_is_bounded() -> None:
    times = [
        datetime(2024, 1, 2, 9, 15, tzinfo=IST) + timedelta(minutes=5 * i)
        for i in range(5)
    ]
    df = _ohlcv(times, opens=[100, 100, 95, 94, 93], closes=[100, 100, 95, 94, 93])
    signal = pd.Series([1, 1, 0, 0, 0], index=pd.DatetimeIndex(times))
    result = run_portfolio(
        {"TCS": df},
        {"TCS": signal},
        config=PortfolioConfig(
            mode="long_term",
            initial_capital=Decimal("10000"),
            max_exposure_pct=Decimal("0.5"),
            addon_policy=AddOnPolicy(
                enabled=True,
                trigger_pct=Decimal("0.01"),
                max_steps=1,
                max_total_exposure_pct=Decimal("1.0"),
                hard_stop_pct=Decimal("0.02"),
                validity_check=lambda symbol, extra: True,
            ),
        ),
    )
    assert all(row["value"] >= 0.0 for row in result.cash)
