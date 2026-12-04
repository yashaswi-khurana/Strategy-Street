# Summary: Backtest Capital + Trained-Model Hybrid Decisions

- **Outcome:** Backtests can now set an **initial capital**, select a registered
  RL model by name (e.g. `rl_decision@1`) and choose an RL weight. At each bar
  the strategy's buy/sell/hold and the RL policy's action weights are blended;
  the highest-weight variant's direction and size drive execution.
- **Key decisions:** explicit weighted blend, no silent RL dominance; blank model
  = legacy strategy-only; missing/invalid model fails the job; the strategy
  contract is unchanged.
- **Verification:**
  - Engine: ruff clean, mypy clean (112 files), **239 passed / 2 skipped**.
  - Go: `go build ./...`; backtest/httpx tests pass.
  - Web: **81 tests pass**, app/spec `tsc` clean.
- **How to use:** Strategy Studio → Run Backtest → set Initial capital, Model
  version `rl_decision@<version>`, RL weight (default 0.5) → Run.
- **Assumptions / gaps:** the winning stop mode is recorded but not yet applied
  per trade; execution uses the configured stop policy. The model must have been
  trained/gated/promoted first.
- **Follow-ups:** apply per-trade RL stop variants, expose strategy weight in the
  UI, show hybrid decision counts in the backtest detail page.
