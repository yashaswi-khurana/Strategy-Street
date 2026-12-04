# Implementation Log — Adaptive Per-Strategy RL Runtime (Phase 1)

## What shipped
- `engine/rl/runtime.py`: per-strategy MLP policy (`16→32→32`), direction/size/
  stop/risk-reward heads, causal online policy-gradient update, bounded
  gradients, per-strategy `FileStrategyRLStore`/`MemoryStrategyRLStore`.
- `engine/backtest/execution.py`: per-trade stop-distance and take-profit
  overrides; dynamic trailing stop remains config-driven.
- `engine/backtest/vectorized.py`: `rl_runtime` integration, `rl_weight` blend,
  size/stop/target application, update after every closed trade, state hash in
  result meta.
- `engine/worker/executor.py`: loads per-strategy runtime from
  `RL_STATE_DIR` (default `/tmp/strategy-street-artifacts/rl_state`), reads
  `rl_weight`/`rl_learning`, no model-version dependency.
- `api/internal/queue`: jobs now carry `strategy_id`.
- `api/internal/backtest`: `rl_weight`, `rl_learning` are merged into run params.
- `db/migrations/0024_strategy_rl_state.{up,down}.sql`: per-strategy state table
  (file store is the working Phase-1 store).
- Backtest UI: model-version field removed; RL weight + capital remain.

## Verification
- `cd engine && .venv/bin/ruff check .` -> All checks passed.
- `cd engine && .venv/bin/mypy .` -> no issues (114 files).
- `cd engine && .venv/bin/pytest -q` -> 246 passed, 2 skipped.
- `cd api && go build ./...` -> ok; backtest/queue tests pass.
- `cd web && npx tsc --noEmit` app/spec -> clean.
- `make migrate-up` -> `24/u strategy_rl_state` applied.
- Live API backtest with `capital=25000`, `rl_weight=0.5`, `rl_learning=true`:
  completed with 3 trades, net PnL **+₹812.57**, return **3.25%**.
- Second run loaded the same state and increased `updates` from 2 to 4,
  proving per-strategy persistence and online updates.

## Known limits (not claimed as done)
- Paper-engine and live-trade hooks are Phase 2/3 in the plan; only backtest
  online learning is wired and verified here.
- Stop/risk-reward values are applied per trade; trailing behavior still uses
  the configured stop policy rather than a fully learned trailing state.
- State is file-backed for Phase 1; the `strategy_rl_state` table exists but is
  not yet the runtime store.
