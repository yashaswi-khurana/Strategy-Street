# Summary: SS-051 — Shadow Mode & Sim-to-Real Feedback Loop

- **Outcome:** Added a no-order shadow evaluator that records every decision with
  model version, confidence, chosen size and counterfactual PnL; a
  backtest/paper/shadow trade diff; a promotion gate (days, trades, ECE,
  drawdown, DSR); calibration drift alerts; and a reproducible feedback dataset.
- **Key decisions:** the Go paper engine remains the only order path; shadow is
  a read-only Python evaluator using the same statutory cost model. No order sink
  is ever invoked (`orders_sent` is always 0).
- **Verification:**
  - `cd engine && .venv/bin/ruff check .` -> All checks passed.
  - `cd engine && .venv/bin/mypy .` -> no issues (100 files).
  - `cd engine && .venv/bin/pytest -q` -> 205 passed, 2 skipped.
  - `cd api && go test ./internal/backtest/` -> ok.
- **Assumptions / gaps:** shadow currently evaluates supplied closed-bar signals
  and confidence; wiring it to the live paper event bus is an integration step
  for the paper service. The diff uses trade timestamps/symbol/side as keys.
- **Follow-ups (out of scope):** UI calibration dashboard (SS-053), live
  promotion controls, paper-service event subscription.
