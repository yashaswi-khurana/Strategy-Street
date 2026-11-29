# Strategy Street

Algorithmic Trading, Multi-Timeframe Market Data Warehousing, Cross-Stock Backtesting, and Deterministic Paper-Trading Platform.

## Architecture

```mermaid
flowchart LR
  Upstox["Upstox WS / REST"] --> API["Go API & Ingestion (api:8080)"]
  API -->|"CopyBatch / SQL"| TS["TimescaleDB (:5432)"]
  API -->|"Redis Streams"| Redis["Redis (:6379)"]
  Redis --> Engine["Python Strategy Engine (:9101)"]
  Engine -->|"Results & Artifacts"| API
  Web["Angular UI (:4200)"] <-->|"REST + WS /ws/market-stream"| API
  API -->|"/metrics"| Prom["Prometheus (:9090)"]
  Engine -->|"/metrics"| Prom
  Prom --> Graf["Grafana (:3000)"]
```

## Documentation

- **Product Specification**: [algorithmic-trading-platform.md](algorithmic-trading-platform.md)
- **Operations Runbook**: [docs/runbook.md](docs/runbook.md)
- **Metrics Catalogue**: [docs/observability/metrics.md](docs/observability/metrics.md)
- **ADR Index**: [docs/adr/README.md](docs/adr/README.md)
- **Issues & Roadmap**: [docs/issues/README.md](docs/issues/README.md)

## Repository Structure

```text
├── api/             # Go REST API, WS hub, ingestion, backfill, paper engine, CLI tools
├── engine/          # Python 3.12 strategy engine, sandbox, and /metrics worker
├── web/             # Angular 18 frontend (charts, studio, backtests, paper, /status)
├── db/              # TimescaleDB migrations & reference seeds
├── deploy/          # Docker Compose, Prometheus alerts, Grafana dashboards
├── tests/load/      # k6 load test scenarios (ws_fanout, paper_load, backtest_burst)
├── scripts/         # Ops scripts (backup-restore-drill.sh)
└── docs/            # ADRs, contracts, domain specs, runbook, metrics catalogue
```

## Quick Start

1. **Copy environment configuration and check prerequisites:**
   ```bash
   cp .env.example .env
   make doctor
   ```

2. **Start the local stack (TimescaleDB, Redis, API, Engine, Prometheus, Grafana):**
   ```bash
   make up
   ```

3. **Run migrations, reference seeds, and deterministic demo dataset:**
   ```bash
   make migrate-up
   make seed
   make seed-demo
   ```

4. **Verify health & observability:**
   - API health & subsystem status: `http://localhost:8080/healthz`, `http://localhost:8080/api/v1/status`
   - UI status page: `http://localhost:4200/status`
   - Prometheus: `http://localhost:9090`
   - Grafana: `http://localhost:3000` (dashboards auto-provisioned: Ingestion, Backtests, Paper trading, Platform health)

5. **Run tests, linters, and drills:**
   ```bash
   make test
   make lint
   make replay-fixtures
   make restore-drill
   ```
