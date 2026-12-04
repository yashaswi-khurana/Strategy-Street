# ADR 0033: Calibrated Confidence Model & Overfitting Promotion Gate

- **Status:** Accepted
- **Date:** 2026-12-04
- **Milestone:** 7 — Adaptive Strategy Layer (SS-046)

## Context

Every candidate signal needs a trustworthy probability of a profitable trade,
not an unaudited vendor accuracy score. A model can also look excellent after
searching many configurations and still have no out-of-sample edge. The
platform therefore needs both calibration and a hard promotion gate.

## Decision

### 1. Pipeline and model scope

`engine.ml.model` trains on the SS-045 dataset contract:

- target: `label > 0` (profitable after costs),
- features: `FEATURE_COLUMNS` (versioned, causal),
- inputs: `label_return` for cost-aware expectancy, `label_end_time` for purged
  walk-forward splits.

Two interchangeable baselines exist: L2 logistic regression (standardised
inside the wrapper) and LightGBM. Both use fixed seeds and a single thread.
LightGBM additionally sets `deterministic=True` and `force_row_wise=True`.
A single-class fold degrades to a constant predictor instead of failing.

### 2. Calibration

Calibration is fitted on a chronological tail of each training fold, never on
the rows used to fit the base model. Isotonic regression is the default; Platt
scaling is available. The artifact stores the step points / coefficients so
inference needs no scikit-learn object. ECE is a gate reason, and a reliability
table plus confidence buckets (win rate and expectancy) are persisted.

### 3. Promotion gate

`engine.ml.gate` enforces:

- **ECE** at or below `ece_max` (default `0.10`).
- **Deflated Sharpe Ratio** at or above `dsr_min` (default `0.95`), using the
  number of decision thresholds evaluated as the trial count.
- **PBO/CSCV** at or below `pbo_max` (default `0.50`).
- **MinTRL**: OOS observations must reach the minimum track record length.
- **Minimum trades** and, by default, gated OOS expectancy must beat the
  ungated candidate set.

A model that fails any check is returned with `promotable=False` and **no
artifact is written**. The CLI exits with status `2` and prints the reasons.
This is the enforcement point: downstream code cannot promote an artifact that
was never written.

### 4. Artifact and reproducibility

The artifact is `models/{sha256}.json` plus a stripped
`models/{sha256}.manifest.json`. The hash covers the full payload (config,
feature version, dataset hash, model string, calibrator, metrics, gate, heads)
excluding only the hash itself. Same dataset + seed + parameters therefore
produce the same bytes and hash.

### 5. Stop and MAE heads

The stop head predicts `P(stop_loss before profit_target)` from the feature set
plus the candidate stop distance, calibrated on a chronological tail. The MAE
head is a LightGBM quantile regressor (default `q=0.90`) reporting holdout
coverage. Both are optional if the dataset has too few resolved rows; they
never block confidence-model training.

## Consequences

- A confidence score is only shown for models that pass the gate; "no model"
  is an accepted outcome.
- Adding a feature or changing a label config invalidates the dataset hash and
  therefore the model artifact, as intended.
- The gate is deliberately sample-sensitive: short OOS windows fail MinTRL.
  Callers may disable individual checks only through explicit configuration,
  and the reasons remain in the manifest.
- `scikit-learn` and `lightgbm` are now engine dependencies; both are CPU-only
  and pinned in `engine/uv.lock`.
