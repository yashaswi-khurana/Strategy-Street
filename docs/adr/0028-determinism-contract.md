# ADR 0028: Paper-Trading Determinism Contract & Replay Gate

- **Status:** Accepted
- **Date:** 2026-11-29
- **Milestone:** 4 — Paper trading (SS-028)

## Context

The platform's core paper-trading guarantee (Spec §6) is that given the same sequence of closed bars, re-running the paper trader produces the exact same entries, quantities, slippage, charges, and win rates. Without a formal determinism contract and automated regression gate, subtle float drift, config mutations, or map-iteration changes can silently break parity.

## Decision

### 1. Determinism Levers & Refusal Rule

Every recorded replay fixture (`internal/paper/replay`) captures a `Levers` header:
- `bar_list_hash` (SHA-256 of canonical OHLCV + timestamps)
- `strategy_source_ref` + `ast_hash`
- `cost_config_version`
- `slippage_config_json`
- `risk_config_json`
- `rules_version`

Before executing `Replay(fixture, currentLevers)`, `ValidateLevers` compares every lever. If any lever differs, `Replay` **refuses with `ErrLeverMismatch`** rather than reporting a spurious ledger diff.

### 2. Structural Diff & Exact Decimal Money

- `DiffLedgers` compares `FinalEquity`, `TotalCharges`, and every `FixtureTrade` field (`entry_price`, `exit_price`, `gross_pnl`, `charges_and_taxes`, `net_pnl`) as canonical `shopspring/decimal` strings.
- On divergence, `DiffResult` reports `FirstDivergentSeq`, both `ExpectedEvent` and `ActualEvent`, and the `DivergentBar`.
- Three golden fixtures (`winner_day.json`, `loser_day.json`, `kill_switch_day.json`) are committed under `api/internal/paper/replay/testdata/` and executed in CI via `make replay-fixtures` (requiring zero diff).

### 3. O(1) Rolling Stats & Nightly Reconciliation

- `paper_deployment_stats` is updated **transactionally** inside `paperledger.PostgresStore.InsertTrade` so `GET /api/v1/paper-trading/summary` executes in O(1) per deployment without scanning `paper_trades` or `paper_ledger_events`.
- `paperstats.PostgresStore.ReconcileAll` recomputes stats from `paper_trades` nightly, logs any drift (`ReconcileDelta`), and repairs `paper_deployment_stats`.

### 4. Throttled WebSocket `PAPER_STATS`

- `ws.PaperStatsPublisher` emits `PAPER_STATS` frames at most once per second per deployment with a trailing-edge timer flush so the final update after the last trade is never dropped.

### 5. Future Work

- Cross-engine parity verification comparing vectorized/event-driven Python backtest outputs (SS-017) against `PaperEngine.Replay` on identical historical sessions is deferred to a future milestone.
