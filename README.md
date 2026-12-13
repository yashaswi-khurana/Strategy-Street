# Strategy Street

Algorithmic Trading, Multi-Timeframe Market Data Warehousing, Cross-Stock Backtesting, and Deterministic Paper-Trading Platform.

## Architecture

```mermaid
flowchart LR
  Upstox["Upstox WS / REST"] --> API["Go API & Ingestion (api:8080)"]
  API -->|"CopyBatch / SQL"| TS["TimescaleDB (:5432)"]
  API -->|"DB-first reads (db/auto)"| TS
  API -->|"auth / historical (2 RPS)"| Upstox
  API -->|"write-back + CAGG refresh"| TS
  API --> Cache["TTL window cache + single-flight"]
  API --> Datasets["Pinned datasets (content-addressed)"]
  API -->|"Redis Streams"| Redis["Redis (:6379)"]
  Redis --> Engine["Python Strategy Engine (:9101)"]
  Engine -->|"Results & Artifacts"| API
  Web["Angular UI (:4200)"] <-->|"REST + WS /ws/market-stream"| API
  Backtest["Backtest client"] -->|"202 + poll"| API
  API -->|"/metrics"| Prom["Prometheus (:9090)"]
  Engine -->|"/metrics"| Prom
  Prom --> Graf["Grafana (:3000)"]
```

### Data flow notes

- **Charts:** initial loads and recent windows are served from TimescaleDB
  (`source=auto`, 7-day hot tail). Scrolling into uncovered history uses the
  Upstox historical client at 2 RPS, writes 1m bars back, and refreshes the
  CAGG hierarchy. A 30s in-process window cache coalesces repeated scrolls.
- **Backtests:** DB-first with vendor top-up. `data_source=auto` (default) is
  advisory; `strict` rejects under-covered runs. Cold ranges >62 days return
  `202 partial=true` with a backfill `job_id`; the engine polls while reporting
  `PREPARING`.
- **Macro timeframes (`15d`–`1y`):** permanent CAGGs when covered; otherwise the
  vendor is queried directly at the requested macro timeframe.
- **Provenance:** `pin=1` stores the exact served bars as
  `datasets/{sha256}.json`; results retain `dataset_hash`/`dataset_uri`.
- **Failure handling:** a shared circuit breaker degrades `auto` to DB-only
  (`partial=true`) instead of returning 500.
- **Retention:** 5 years of 1m, 35 days of 1s; derived CAGGs are permanent.
  See `docs/adr/0032-hybrid-db-upstox-serving.md`.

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
├── tests/load/      # k6 scenarios (chart scroll, cache hit, cold backtest, ws fanout, paper)
├── scripts/         # Ops scripts (backup-restore-drill.sh)
└── docs/            # ADRs, contracts, domain specs, runbook, metrics catalogue
```

## Quick Start

**One command boots the stack (TimescaleDB, Redis, API, Engine, yfinance,
Prometheus, Grafana and the web UI), runs migrations, seeds the demo dataset,
and opens the UI:**

```bash
make demo
```

`make demo` copies `.env.example` to `.env` if needed. Stop everything with
`make down`. Prerequisites: Docker with Compose v2.24+; nothing else needs to be
installed on the host.

Manual equivalents, if you prefer step by step:

1. **Environment and prerequisites (optional; `.env` is not required):**
   ```bash
   cp .env.example .env
   make doctor
   ```

2. **Start the stack:**
   ```bash
   make up
   ```

3. **Run migrations, reference seeds, and the deterministic demo dataset:**
   ```bash
   make migrate-up
   make seed
   docker compose -f deploy/docker-compose.yml run --rm --entrypoint /app/seed-demo api
   ```

4. **Verify health & observability:**
   - UI: `http://localhost:4200` (override with `WEB_PORT`); it serves the SPA and proxies `/api`, `/healthz`, and `/ws` to the API
   - API health & subsystem status: `http://localhost:8080/healthz`, `http://localhost:8080/api/v1/status`
   - UI status page: `http://localhost:4200/status`
   - Prometheus: `http://localhost:9090`
   - Grafana: `http://localhost:3000` (dashboards auto-provisioned: Ingestion, Candles fetch/cache/rollups, Backtests, Paper trading, Platform health)

5. **Run tests, linters, and drills:**
   ```bash
   make test
   make lint
   make replay-fixtures
   make restore-drill
   ```
