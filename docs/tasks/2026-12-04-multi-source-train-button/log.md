# Implementation Log: Multi-Source Training + Train Button

## T1: Python trainer
- Added `engine/rl/train_sources.py`: accepts explicit backtest/paper/actual
  parquet exports, dedupes timestamps, trains/gates the decision policy and
  records source row counts + combined dataset hash.

## T2: API job
- Added `api/internal/mltrain`: fixed-command subprocess trainer with
  allow-listed sources, background context, job status and artifact path.
- Added `api/internal/httpx/ml_train.go`, router routes and main wiring with
  `ML_TRAIN_*` env config.

## T3: UI
- Added `MlTrainService`, source checkboxes, Train/Refresh buttons and status in
  `MlControlsComponent`.

## T4: Verification
- `cd engine && .venv/bin/ruff check .` -> All checks passed.
- `cd engine && .venv/bin/mypy .` -> no issues (110 files).
- `cd engine && .venv/bin/pytest -q` -> 233 passed, 2 skipped.
- `cd api && go test ./internal/mltrain/ ./internal/httpx/ ...` -> ok.
- `cd web && npm test -- --watch=false --browsers=ChromeHeadless` -> 81 SUCCESS.
- Demo training job now passes: behavior-clone candidate, OOS net +496.04
  (3 trades), gate `beats_baseline`; previous Q-only policy lost -879.26 and was
  correctly rejected.
- `npx tsc --noEmit` app/spec -> clean.

## Plan check
Matches plan. Review fixes: training uses `context.Background()` so the job is
not cancelled with the request; duplicate timestamps across sources are deduped
before purged splits.
