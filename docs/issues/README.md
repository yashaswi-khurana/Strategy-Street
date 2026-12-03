# Strategy Street Issues & Milestones

This directory tracks platform issues and milestones.

## Milestones

- **Milestone 0: Foundations**
  - [SS-001: Monorepo Scaffold, Dev Environment, Config & Health](SS-001-monorepo-scaffold.md)
  - [SS-002: Migration Tool + Core Metadata Schema & Seeds](SS-002-metadata-schema.md)

- **Milestone 1: Data Layer & Market Streaming**
  - [SS-003: TimescaleDB Hypertables, Continuous Aggregates & Multi-Timeframe Candle Storage](SS-003-candle-hypertables.md)
  - [SS-004: Continuous Aggregates for 5m → 1Y + Retention/Compression](SS-004-continuous-aggregates.md)

- **Milestone 2: Hybrid Candle Serving, Backtesting & Provenance**
  - SS-035: Candle Retention Extension & Dataset Provenance — 5y `candles_1m`, 35d `candles_1s`, `backtest_stock_metrics` provenance columns ([ADR 0004](../adr/0004-bucket-origins.md), migrations `0019`/`0020`).
  - SS-036: One-Time CAGG Repair for Historical 1m — bounded `cagg-repair` command and runbook ([ADR 0004](../adr/0004-bucket-origins.md)).
  - SS-037: Source-Aware Candle Provider (`db | auto | upstox`) — hot tail, DB-first coverage checks, vendor fallback ([ADR 0032](../adr/0032-hybrid-db-upstox-serving.md)).
  - SS-038: CAGG-Parity Rollup & Adjustment Parity — Go rollups/adjustment parity with TimescaleDB CAGGs and `adjusted_candles()`.
  - SS-039: Read-Through Write-Back & Explicit CAGG Refresh — async/sync 1m persistence and hierarchy refresh ([ADR 0032](../adr/0032-hybrid-db-upstox-serving.md)).
  - SS-040: Chart Lazy-Load from Upstox on Scroll — older windows extend candles and strategy overlays.
  - SS-041: Backtest DB-First + Upstox Top-Up — `data_source=auto|strict`, 202 preparation, engine polling, cancellation ([ADR 0030](../adr/0030-backtest-cold-data-budget.md)).
  - SS-042: Dataset Pinning — canonical bar hash, content-addressed artifacts, provenance forwarding ([ADR 0031](../adr/0031-pinned-dataset-replay.md)).
  - SS-043: Observability, Cache & Load Test — candle metrics, TTL window cache, shared circuit breaker, k6 budgets, Grafana alerts ([ADR 0032](../adr/0032-hybrid-db-upstox-serving.md), metrics catalogue).
  - SS-044: Hybrid DB + Upstox Serving Documentation — [ADR 0032](../adr/0032-hybrid-db-upstox-serving.md), amended 0008/0009, runbook playbooks, env/index refresh.

## Repository Layout

- `api/` — Go 1.23 REST API and orchestrator
- `engine/` — Python 3.12 strategy and computation engine
- `web/` — Angular 18 frontend client
- `contracts/` — Shared schema contracts and protobuf definitions
- `db/migrations/` — Database migrations (managed via golang-migrate)
- `deploy/` — Docker Compose and local deployment manifests
- `docs/` — Architecture documentation, specifications, and issues
