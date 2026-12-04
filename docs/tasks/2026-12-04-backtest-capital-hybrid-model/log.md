# Implementation Log: Backtest Capital + Hybrid Model

## T1: Hybrid layer
- Added `engine/backtest/hybrid.py`: masks decision actions, softmaxes RL Q
  values, blends a one-hot strategy direction with `strategy_weight`/
  `rl_weight`, and returns the max-weight variant (direction, size, stop mode).

## T2: Execution + capital
- `ExecutionSimulator` accepts a `size_fraction` per signal and scales all sizing
  rules; `position_snapshot()` exposes state to the hybrid layer.
- `vectorized.run(..., hybrid_policy=...)` applies the winning direction/size and
  records `hybrid_model_version`, `hybrid_counts`, `hybrid_weights` in meta.

## T3: Worker/API
- Engine executor reads `params.capital` and `params.model_version`, loads the
  registry model (`model_id@version`), and builds `HybridPolicy`. A missing model
  fails the job.
- `StartRunRequest.ModelVersion` is merged into job params; `capital` already
  flows through the portfolio param normalizer.

## T4: UI
- Run Backtest panel adds Initial capital, Model version (`rl_decision@1`) and RL
  weight fields.

## T5: Verification
- `cd engine && .venv/bin/ruff check .` -> All checks passed.
- `cd engine && .venv/bin/mypy .` -> no issues (112 files).
- `cd engine && .venv/bin/pytest -q` -> 239 passed, 2 skipped.
- `cd api && go build ./... && go test ./internal/backtest/ ./internal/httpx/` -> ok.
- `cd web && npm test ...` -> 81 SUCCESS; app/spec tsc clean.

## Plan check
Matches plan. Limitation: the winning stop mode is advisory; per-trade RL stop
application is a follow-up.
