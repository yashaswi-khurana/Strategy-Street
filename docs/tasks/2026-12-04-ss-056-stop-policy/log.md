# Implementation Log: SS-056 — Probabilistic Stop Policy

## T1: Stop model
- Added `engine/ml/stop_model.py`: LightGBM MAE-quantile models, conformal
  residuals, coverage, P(stop), expected shortfall, utility grid, max-loss cap,
  top features, deterministic artifact.

## T2: Policies
- Added `engine/backtest/stop_policy.py`: `StopPolicy` protocol,
  `FixedPctStop`, `ATRStop`, `ProbabilisticStop`, causal `atr_series`.

## T3: Execution integration
- `BacktestConfig.stop_policy`; `ExecutionSimulator` computes the stop at entry,
  checks it intrabar, fills gaps through the stop at the open, and reports
  `stop_hits` / `stop_out_rate` / `stop_policy` in meta. Stop distance is clipped
  to `max_loss_pct` in both the policy and the engine.

## T4: Comparison harness
- Added `engine/backtest/stop_eval.py`: OOS comparison of fixed/ATR/probabilistic
  with Sharpe/net-PnL scoring and an explicit accept/reject decision.

## T5: Verification
- `cd engine && .venv/bin/ruff check .` -> All checks passed.
- `cd engine && .venv/bin/mypy .` -> no issues (91 files).
- `cd engine && .venv/bin/pytest -q` -> 189 passed, 2 skipped.
- New stop suite: 7 passed.

## Plan check
Matches plan. Review note: probabilistic execution requires the signal-bar row
to carry SS-045 feature columns; the engine passes the strategy output row as the
stop context. A model with missing features fails loudly at inference rather
than silently widening the stop.
