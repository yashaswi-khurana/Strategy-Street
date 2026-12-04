# Implementation Log: SS-051 — Shadow Mode

## T1: Shadow runner
- Added `engine/rl/shadow.py`: `ShadowConfig`, `ShadowDecision`,
  `ShadowReport`, `run_shadow`. A closed-bar loop records every decision with
  model version, confidence, chosen size and counterfactual PnL. `orders_sent`
  is always 0 and `order_sink` is never invoked.

## T2: Diff
- `diff_runs` compares backtest/paper/shadow trade maps, reports matched count,
  per-run-only counts, first divergence and match percentage.

## T3: Promotion gate
- `evaluate_promotion` blocks on days, trades, ECE, drawdown and DSR; reasons
  are explicit.

## T4: Feedback + drift
- `export_feedback_dataset` emits deterministic JSONL + SHA-256.
- `check_calibration_drift` raises a retrain recommendation above the threshold.

## T5: Verification
- `cd engine && .venv/bin/ruff check .` -> All checks passed.
- `cd engine && .venv/bin/mypy .` -> no issues (100 files).
- `cd engine && .venv/bin/pytest -q` -> 205 passed, 2 skipped.
- New shadow suite: 8 passed.
- `cd api && go test ./internal/backtest/` -> ok.

## Plan check
Matches plan. Review note: the Go paper engine remains the only order path;
shadow is a read-only evaluator, so the no-order guarantee is structural.
