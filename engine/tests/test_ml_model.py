"""Tests for SS-046 calibrated confidence model and overfitting gate."""

from __future__ import annotations

import json
import math
import subprocess
import sys
from datetime import datetime, timedelta, timezone
from pathlib import Path

import numpy as np
import pandas as pd

from ml.calibration import (
    Calibrator,
    buckets_monotonic,
    confidence_buckets,
    expected_calibration_error,
    reliability_table,
)
from ml.features import FEATURE_COLUMNS
from ml.gate import (
    GateConfig,
    deflated_sharpe_ratio,
    evaluate_gate,
    minimum_track_record_length,
    probability_of_backtest_overfitting,
)
from ml.model import (
    ModelConfig,
    load_trained_model,
    train_model,
)

IST = timezone(timedelta(hours=5, minutes=30))
ENGINE_ROOT = Path(__file__).resolve().parents[1]


def _sigmoid(values: np.ndarray) -> np.ndarray:
    return 1.0 / (1.0 + np.exp(-values))


def _synthetic_frame(
    *,
    sessions: int = 40,
    bars_per_session: int = 20,
    edge: float = 2.0,
    seed: int = 7,
) -> pd.DataFrame:
    rng = np.random.default_rng(seed)
    rows: list[dict[str, object]] = []
    day = datetime(2024, 1, 2, 9, 15, tzinfo=IST)
    added = 0
    while added < sessions:
        if day.weekday() < 5:
            for bar in range(bars_per_session):
                signal = float(rng.normal())
                win = bool(rng.random() < float(_sigmoid(np.asarray(edge * signal))))
                bucket_time = day + timedelta(minutes=5 * bar)
                row: dict[str, object] = {
                    column: float(rng.normal()) for column in FEATURE_COLUMNS
                }
                row.update(
                    {
                        "bucket_time": bucket_time,
                        "ret_1": signal,
                        "base_signal": 1.0,
                        "label": 1 if win else -1,
                        "label_return": (
                            0.012 + float(rng.normal(0.0, 0.0005))
                            if win
                            else -0.008 + float(rng.normal(0.0, 0.0005))
                        ),
                        "label_end_time": bucket_time + timedelta(minutes=5),
                        "barrier": "profit_target" if win else "stop_loss",
                        "entry_price": 100.0,
                        "stop_price": 99.5,
                        "mae_pct": (
                            -0.003 if win else -0.012
                        ) + float(rng.normal(0.0, 0.0005)),
                    }
                )
                rows.append(row)
            added += 1
        day += timedelta(days=1)
    return pd.DataFrame(rows)


def _fast_config(**overrides: object) -> ModelConfig:
    base: dict[str, object] = {
        "kind": "lightgbm",
        "n_estimators": 40,
        "n_splits": 2,
        "min_trades": 0,
        "ece_max": 1.0,
        "dsr_min": 0.0,
        "pbo_max": 1.0,
        "require_edge": False,
        "require_mintrl": False,
    }
    base.update(overrides)
    return ModelConfig(**base)  # type: ignore[arg-type]


def test_calibration_reduces_ece_on_synthetic_probabilities() -> None:
    rng = np.random.default_rng(11)
    true_probability = rng.beta(2.0, 5.0, size=6000)
    target = (rng.random(6000) < true_probability).astype(np.int64)
    # Deliberately under-confident raw scores.
    raw = 0.5 + 0.45 * (true_probability - 0.5)

    split = 3000
    calibrator = Calibrator("isotonic").fit(raw[:split], target[:split])
    calibrated = calibrator.transform(raw[split:])

    raw_ece = expected_calibration_error(target[split:], raw[split:])
    calibrated_ece = expected_calibration_error(target[split:], calibrated)
    assert calibrated_ece < raw_ece
    assert calibrated_ece < 0.05
    assert len(reliability_table(target[split:], calibrated)) == 10


def test_confidence_buckets_are_monotonic_for_known_signal() -> None:
    rng = np.random.default_rng(13)
    signal = rng.normal(size=6000)
    probabilities = _sigmoid(2.2 * signal)
    target = (rng.random(6000) < _sigmoid(2.0 * signal)).astype(np.int64)
    returns = np.where(target == 1, 0.01, -0.006)

    buckets = confidence_buckets(target, probabilities, returns, n_buckets=5)
    assert len(buckets) == 5
    assert buckets_monotonic(buckets)
    assert buckets[-1].win_rate > buckets[0].win_rate
    assert buckets[-1].expectancy > buckets[0].expectancy


def test_gate_rejects_overfit_model() -> None:
    rng = np.random.default_rng(17)
    target = rng.integers(0, 2, size=500)
    probabilities = rng.random(500)
    returns = np.where(target == 1, 0.01, -0.02)
    result = evaluate_gate(
        target,
        probabilities,
        returns,
        config=GateConfig(),
        decision_threshold=0.5,
        ece=0.25,
    )
    assert not result.passed
    assert "ece_above_threshold" in result.reasons
    assert "deflated_sharpe_below_threshold" in result.reasons
    assert "gated_expectancy_not_better" in result.reasons


def test_gate_math_penalises_overfitting() -> None:
    positive = np.full(200, 0.01)
    negative = np.full(200, -0.01)
    assert deflated_sharpe_ratio(positive) > 0.95
    assert deflated_sharpe_ratio(negative) < 0.5
    assert math.isinf(minimum_track_record_length(negative))

    # Trial 0 wins in one half, trial 1 wins in the other, so the in-sample
    # leader always underperforms out of sample.
    matrix = np.asarray(
        [[1.0] * 50 + [-1.0] * 50, [-1.0] * 50 + [1.0] * 50]
    )
    assert probability_of_backtest_overfitting(matrix, n_blocks=4) >= 0.5
    assert probability_of_backtest_overfitting(np.asarray([[1.0] * 100])) == 0.0


def test_gate_requires_minimum_trades_and_track_record() -> None:
    target = np.asarray([1, 0, 1, 0] * 50, dtype=np.int64)
    probabilities = np.full(200, 0.1)
    returns = np.where(target == 1, 0.01, -0.01)
    result = evaluate_gate(
        target,
        probabilities,
        returns,
        config=GateConfig(min_trades=1000, dsr_min=0.0, ece_max=1.0),
        decision_threshold=0.5,
        ece=0.0,
    )
    assert "insufficient_trades" in result.reasons
    assert "mintrl_not_met" in result.reasons


def test_zero_variance_returns_fail_gate() -> None:
    target = np.asarray([1, 0] * 100, dtype=np.int64)
    probabilities = np.full(200, 0.9)
    returns = np.zeros(200)
    result = evaluate_gate(
        target,
        probabilities,
        returns,
        config=GateConfig(
            dsr_min=0.5, ece_max=1.0, pbo_max=1.0, min_trades=0
        ),
        decision_threshold=0.5,
        ece=0.0,
    )
    assert deflated_sharpe_ratio(returns) == 0.0
    assert "deflated_sharpe_below_threshold" in result.reasons


def test_gate_result_serializes_infinite_mintrl() -> None:
    result = evaluate_gate(
        np.asarray([1, 0] * 100, dtype=np.int64),
        np.full(200, 0.5),
        np.zeros(200),
        config=GateConfig(
            dsr_min=0.0,
            ece_max=1.0,
            pbo_max=1.0,
            min_trades=0,
            require_edge=False,
            require_mintrl=False,
        ),
        decision_threshold=0.5,
        ece=0.0,
    )
    assert math.isinf(result.mintrl)
    assert result.to_dict()["mintrl"] is None


def test_calibrator_handles_single_class_fold() -> None:
    calibrator = Calibrator("isotonic").fit([0.1, 0.4, 0.9], [1, 1, 1])
    assert calibrator.method == "identity"
    assert np.allclose(calibrator.transform([0.2, 0.8]), 1.0)


def test_train_twice_same_artifact_hash(tmp_path: Path) -> None:
    frame = _synthetic_frame(sessions=26, bars_per_session=15)
    config = _fast_config()
    first = train_model(
        frame, config=config, dataset_hash="a" * 64, artifact_dir=tmp_path / "a"
    )
    second = train_model(
        frame, config=config, dataset_hash="a" * 64, artifact_dir=tmp_path / "b"
    )

    assert first.promotable and second.promotable
    assert first.artifact_sha256 == second.artifact_sha256
    assert first.artifact_path is not None
    assert second.artifact_path is not None
    assert first.artifact_path.read_bytes() == second.artifact_path.read_bytes()
    stored = json.loads(first.artifact_path.read_text(encoding="utf-8"))
    assert stored["artifact_sha256"] == first.artifact_sha256
    assert stored["gate"]["passed"] is True


def test_inference_is_deterministic_and_fast(tmp_path: Path) -> None:
    frame = _synthetic_frame(sessions=26, bars_per_session=15)
    result = train_model(
        frame, config=_fast_config(), artifact_dir=tmp_path
    )
    assert result.artifact_path is not None
    model = load_trained_model(result.artifact_path)

    batch = frame.iloc[:500]
    first = model.predict_confidence(batch)
    second = model.predict_confidence(batch)
    assert np.array_equal(first, second)
    assert np.all((first >= 0.0) & (first <= 1.0))

    import time

    start = time.perf_counter()
    model.predict_confidence(batch)
    elapsed = time.perf_counter() - start
    assert elapsed < 1.0


def test_predict_rejects_missing_features(tmp_path: Path) -> None:
    frame = _synthetic_frame(sessions=26, bars_per_session=15)
    result = train_model(frame, config=_fast_config(), artifact_dir=tmp_path)
    try:
        result.model.predict_confidence({"ret_1": 0.5})
    except ValueError as exc:
        assert "missing feature columns" in str(exc)
    else:  # pragma: no cover
        raise AssertionError("missing features must be rejected")


def test_stop_head_reports_calibration_and_coverage(tmp_path: Path) -> None:
    frame = _synthetic_frame(sessions=30, bars_per_session=20)
    result = train_model(frame, config=_fast_config(), artifact_dir=tmp_path)

    assert result.model.stop_head is not None
    assert result.model.mae_head is not None
    stop_metrics = result.model.stop_head.metrics
    assert 0.0 <= stop_metrics["ece"] <= 1.0
    assert 0.0 <= stop_metrics["stop_rate"] <= 1.0

    mae_metrics = result.model.mae_head.metrics
    assert 0.0 <= mae_metrics["coverage"] <= 1.0
    assert 0.0 < mae_metrics["quantile"] < 1.0

    sample = frame.iloc[:5]
    stop_probability = result.model.predict_stop_probability(sample)
    mae_quantile = result.model.predict_mae_quantile(sample)
    assert np.all((stop_probability >= 0.0) & (stop_probability <= 1.0))
    assert np.isfinite(mae_quantile).all()


def test_train_cli_writes_artifact(tmp_path: Path) -> None:
    frame = _synthetic_frame(sessions=26, bars_per_session=15)
    dataset = tmp_path / "dataset.parquet"
    frame.to_parquet(dataset, index=False)
    artifact_dir = tmp_path / "artifacts"

    proc = subprocess.run(
        [
            sys.executable,
            "-m",
            "ml.train",
            "--dataset",
            str(dataset),
            "--model",
            "logistic",
            "--n-splits",
            "2",
            "--min-trades",
            "0",
            "--ece-max",
            "1",
            "--dsr-min",
            "0",
            "--pbo-max",
            "1",
            "--no-edge",
            "--no-mintrl",
            "--artifact-dir",
            str(artifact_dir),
        ],
        cwd=ENGINE_ROOT,
        capture_output=True,
        text=True,
        check=False,
    )
    assert proc.returncode == 0, proc.stderr
    manifest = json.loads(proc.stdout)
    assert manifest["promotable"] is True
    sha = manifest["artifact_sha256"]
    assert (artifact_dir / "models" / f"{sha}.json").exists()
    assert (artifact_dir / "models" / f"{sha}.manifest.json").exists()
