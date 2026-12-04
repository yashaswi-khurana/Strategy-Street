# Implementation Log: SS-046 — Calibrated Confidence Model & Overfitting Gate

## T1: Calibration, metrics and dependencies
- **Restated goal:** Turn raw model scores into trustworthy probabilities and
  audit them with ECE, Brier, log loss, AUC, reliability and buckets.
- **Changes:** added `engine/ml/calibration.py` (isotonic/Platt calibrators,
  metrics, Wilson intervals, confidence buckets); declared `scikit-learn` and
  `lightgbm` in `engine/pyproject.toml` and refreshed `engine/uv.lock`.
- **Tests:** `test_calibration_reduces_ece_on_synthetic_probabilities`,
  `test_confidence_buckets_are_monotonic_for_known_signal`,
  `test_calibrator_handles_single_class_fold` -> PASS.

## T2: Overfitting gate
- **Restated goal:** Refuse to promote a model whose Sharpe is explained by
  multiple testing or that fails calibration/edge checks.
- **Changes:** added `engine/ml/gate.py` with DSR, PBO/CSCV (combinations capped
  at 200), MinTRL, `GateConfig`, `GateResult` and `evaluate_gate`.
- **Tests:** `test_gate_rejects_overfit_model`, `test_gate_math_penalises_overfitting`,
  `test_gate_requires_minimum_trades_and_track_record`,
  `test_zero_variance_returns_fail_gate`,
  `test_gate_result_serializes_infinite_mintrl` -> PASS.

## T3: Model, heads and artifact
- **Restated goal:** Train logistic/LightGBM models, calibrate on a
  chronological tail, evaluate purged walk-forward OOS, and persist a
  deterministic artifact only when the gate passes.
- **Changes:** added `engine/ml/model.py`; `TrainedModel.predict_confidence`,
  stop head, MAE quantile head, `models/{sha}.json` + manifest.
- **Tests:** `test_train_twice_same_artifact_hash`,
  `test_inference_is_deterministic_and_fast`,
  `test_stop_head_reports_calibration_and_coverage`,
  `test_predict_rejects_missing_features` -> PASS.

## T4: CLI
- **Restated goal:** `python -m ml.train --dataset ... --model ...`.
- **Changes:** added `engine/ml/train.py`; rejected models exit `2` and write
  no artifact.
- **Tests:** `test_train_cli_writes_artifact` -> PASS.

## T5: Verification
- `cd engine && .venv/bin/ruff check .` -> All checks passed.
- `cd engine && .venv/bin/mypy .` -> no issues in 83 source files.
- `cd engine && .venv/bin/pytest -q` -> 149 passed, 2 skipped.
- `cd engine && uv run pytest tests/test_ml_model.py -q` -> 13 passed.
- New targeted suite after review fixes -> 13 passed.

## Plan check
Matches plan. Review fix 1: replaced hand-rolled AUC with
`sklearn.metrics.roc_auc_score` (tie handling). Review fix 2: serialize an
infinite MinTRL as `null` so `allow_nan=False` artifacts cannot crash.
