# Summary — Adaptive Per-Strategy RL Runtime (Phase 1)

- **Outcome:** Every strategy now has a same-architecture MLP with separate
  weights, blended by `rl_weight`; it outputs direction, size, stop and
  risk-reward, applies hard caps, and updates causally after each closed
  backtest trade. State persists per `strategy_id` and is reused across runs.
- **Evidence:** engine **246 passed / 2 skipped**, mypy/ruff clean; Go build and
  backtest/queue tests pass; migration 0024 applied; live backtest
  `capital=25000`, `rl_weight=0.5` completed with **+₹812.57** and 3 trades;
  a second run loaded state and increased updates 2 → 4.
- **Not yet done:** paper-engine and live-trade hooks; file-backed store is
  Phase 1, SQL table is ready; trailing-stop learning remains partial.
