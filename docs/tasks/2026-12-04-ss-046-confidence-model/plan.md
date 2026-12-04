# SS-046 — Calibrated Confidence Model & Overfitting Gate
**Date:** 2026-12-04 | **Status:** In Progress | **Footprint:** Large

## Goal & Done Criteria
Give every candidate signal a calibrated probability of a profitable trade and refuse to
promote a model that fails purged walk-forward, Deflated Sharpe (DSR), PBO and MinTRL
gates. Done when calibration is measured on OOS, confidence buckets are monotonic on a
known signal, an overfit model is rejected, inference is deterministic, and the same
dataset + seed reproduces the same artifact hash.

## Non-Goals (YAGNI Fence)
- No RL, position sizing, portfolio construction, or UI (SS-047+ / SS-053).
- No MAPIE dependency: conformal-style intervals use a NumPy quantile helper.
- No online retraining or model registry service (SS-052).
- No neural networks: logistic + LightGBM only, per issue notes.

## Assumptions & Constraints
- SS-045 dataset columns (`FEATURE_COLUMNS`, `label`, `label_return`, `label_end_time`,
  `barrier`, `entry_price`, `stop_price`, `mae_pct`) are the contract.
- Labels are triple-barrier outcomes; `y = label > 0` (profitable after costs).
- Existing `ml.splits.purged_walkforward_splits` is reused, never re-implemented.
- scikit-learn and LightGBM become declared engine dependencies; no MAPIE.
- Python 3.12 target, ruff line length 88, mypy strict.

## Data / Type Design
- `ModelConfig`: kind (`logistic|lightgbm`), seed, calibration, split/gate thresholds.
- `Calibrator`: isotonic (stored step points) or Platt (stored coef/intercept), identity
  fallback for single-class folds.
- `ConfidenceMetrics`: Brier, log loss, ECE, AUC, precision, reliability table.
- `GateResult`: passed, reasons, DSR, PBO, MinTRL, observations, trades, expectancy.
- `TrainedModel`: base model + calibrator + optional stop/MAE heads +
  `predict_confidence(context)`.
- Artifact JSON at `models/{sha}.json` + `{sha}.manifest.json`; hash excludes itself.

## Approach & Trade-offs
**Chosen:** thin wrappers over scikit-learn/LightGBM; calibration on a chronological
tail of each training fold; gate evaluated over concatenated OOS folds at several
decision thresholds (the thresholds form the trial matrix for PBO/DSR).
**Alternatives rejected:**
- Pure-NumPy models: less faithful to the issue and more code to maintain.
- MAPIE conformal: optional in the issue, extra dependency not needed.
- Single random train/test split: violates ADR-0019 purged walk-forward semantics.

## Edge Cases & Failure Modes
| # | Scenario | Expected Behaviour | Test |
|---|----------|--------------------|------|
| 1 | Single-class training fold | Constant predictor + identity calibration | `test_train_handles_single_class_fold` |
| 2 | Empty / NaN feature matrix | `ValueError` at the boundary | `test_predict_rejects_missing_features` |
| 3 | Deliberately overfit model | Gate fails with explicit reasons, no artifact | `test_gate_rejects_overfit_model` |
| 4 | Too few trades | `insufficient_trades`, not promotable | `test_gate_requires_minimum_trades` |
| 5 | Zero-variance returns | DSR = 0, MinTRL = inf (no false promotion) | `test_zero_variance_returns_fail_gate` |
| 6 | Fewer blocks than PBO needs | PBO = 0.0 (selection risk undefined) | `test_pbo_degenerate_inputs` |
| 7 | Rejected model | No artifact written / `promotable=False` | covered in gate tests |
| 8 | Reproducibility | Same data + seed + params = same hash | `test_train_twice_same_artifact_hash` |

## Principles Check
| Principle | Applies? | Decision |
|-----------|----------|----------|
| DRY | yes | Reuse SS-045 feature/split contracts; one metrics implementation |
| Worst case | yes | Input validation, empty/single-class guards, bounded bins/blocks |
| Scalability | yes | O(n) calibration/metrics; PBO combinations capped at 200 |
| Performance | yes | Inference is a single vectorised predict; 1000 rows < 1 s |
| Async | no | Offline training CLI only |
| Fault tolerance | yes | Rejected model has no artifact; deterministic failures are explicit |
| Degradation | yes | Single-class folds degrade to constant baseline, not a crash |
| CAP | no | Single-process offline job |
| Checks | yes | ruff + mypy + pytest, gate reasons surfaced in manifest |

## Task Breakdown
- [ ] T1: Add scikit-learn + LightGBM dependencies and calibration/metrics module.
- [ ] T2: Add overfitting gate (DSR, PBO, MinTRL, reasons).
- [ ] T3: Add model training, heads, artifact, `predict_confidence`.
- [ ] T4: Add `python -m ml.train` CLI.
- [ ] T5: Tests for calibration, monotonic buckets, gate rejection, reproducibility.
- [ ] T6: Verify `pytest`, `ruff`, `mypy`; write ADR.

## Requirement Traceability
| Requirement | Verification |
|-------------|--------------|
| ECE + reliability diagram | `test_calibration_reduces_ece` |
| Monotonic buckets | `test_confidence_buckets_are_monotonic` |
| DSR/PBO/MinTRL enforced | `test_gate_rejects_overfit_model`, `test_gate_math` |
| Deterministic artifact hash | `test_train_twice_same_artifact_hash` |
| <10 ms/signal in batch | `test_inference_is_deterministic_and_fast` |
| Stop + MAE heads calibrated | `test_stop_head_reports_calibration_and_coverage` |
| CLI | `test_train_cli_writes_artifact` |

## Blast Radius, Risks & Rollback
- **Risk:** new heavy dependencies -> **Mitigation:** pinned versions, CPU-only LightGBM.
- **Risk:** gate too strict -> **Mitigation:** thresholds are config, reasons reported.
- **Rollback:** revert the commit; no schema or runtime-service changes.

## Pre-mortem & Assumption Ledger
1. LightGBM non-determinism across threads -> `n_jobs=1`, `deterministic=True`,
   `force_row_wise=True`, hash covers model string.
2. Gate rejects every honest model on noisy data -> thresholds configurable and
   explicit reasons; acceptance permits rejection.
3. Bucket monotonicity fails on real noise -> report it, do not silently claim it.
- Assumption: label_return is the cost-aware per-trade return. Confidence: high.
- Assumption: OOS folds are large enough for 4 folds. Confidence: medium, verified by
  split guards and synthetic tests.

## Council Outcome
Mini-council (solo, inline): simplest alternative is calibration-only; rejected because
the issue explicitly requires promotion gates. Worst case is a model that passes Sharpe
but is uncalibrated; ECE is a hard gate reason. Newcomer risk is reading DSR as
annualised Sharpe; docstring states it is a probability in [0, 1].

## Plan Revisions
- **Rev 1 (self-critique):** dropped MAPIE and neural nets; kept one metrics module
  and reused SS-045 splits instead of writing new fold logic. Split PBO/DSR into
  `ml/gate.py` so they are unit-testable without training.
