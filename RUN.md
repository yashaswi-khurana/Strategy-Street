# Running Strategy Street

Verified on this machine: **2026-11-29**. All commands below were executed and
the resulting services were health-checked.

> Fast path (everything is already installed and the database is already up):
> ```bash
> make doctor          # should print 11 PASS once the API is running
> make api             # terminal 1 -> http://localhost:8081
> make engine          # terminal 2 -> http://localhost:9101/metrics
> make web             # terminal 3 -> http://localhost:4200
> ```

---

## 0. Current state of this machine

| Thing | State |
|---|---|
| TimescaleDB / Postgres 16.3 | Running on `localhost:5433`, migrations at **v16 (up to date)** |
| Redis 7 | Running on `localhost:6379` |
| Data | 2,797 stocks, ~21.6M 1-minute candles, 7 strategies, 4 backtest runs |
| Go | 1.23.6 installed; `api/go.mod` requires `go 1.26.0`, auto-downloaded via `GOTOOLCHAIN=auto` (verified `go1.26.0`) |
| Python | 3.14.8, venv already at `engine/.venv` |
| Node | v20.18.0, `web/node_modules` already installed |
| Docker CLI | **Not usable by this user** (`permission denied` on `/var/run/docker.sock`) |
| Port `8080` | Occupied by a process that does not answer HTTP; the local API uses **8081** instead |

Because the database and Redis are already running, **use the local
development path (Section 2)**. Do not run `make up` on this machine unless you
fix Docker access (Section 6).

---

## 1. One-time setup (already done here)

```bash
cp .env.example .env     # .env already exists
make doctor              # loads .env, checks toolchain + DB + Redis + API
```

`make doctor` is the only supported way to run the checks: running
`go run ./cmd/doctor` directly skips `.env`, so it falls back to
`postgres:postgres@localhost:5433` and fails auth.

Key values already set in `.env`:

```ini
DATABASE_URL=postgres://postgres:<password>@localhost:5433/strategystreet?sslmode=disable
REDIS_URL=redis://localhost:6379/0
API_ADDR=0.0.0.0:8081
ENGINE_METRICS_PORT=9101        # engine default, not required in .env
```

> `.env` contains real Upstox credentials and the DB password. Keep it out of
> git and out of docs. `web/proxy.conf.json` proxies `/api`, `/healthz`, `/ws`
> to `http://localhost:8081`, so it must match `API_ADDR`.

For a fresh clone, install dependencies first:

```bash
cd api    && go mod download
cd engine && uv sync --extra dev        # or: python -m venv .venv && .venv/bin/pip install -e '.[dev]'
cd web    && npm ci
```

---

## 2. Run the stack locally (three terminals)

```bash
# Terminal 1 - Go API: REST, WebSocket, backfill, paper trading, /metrics
make api

# Terminal 2 - Python strategy engine: Redis Streams worker + /metrics
make engine

# Terminal 3 - Angular dev server
make web
```

Expected output:

- API: `connected to timescaledb/postgres successfully`, `connected to redis successfully`, `listening on 0.0.0.0:8081`
- Engine: `Engine /metrics server started` with `port: 9101`, then `Engine RedisStreamsWorker started`
- Web: `Application bundle generation complete`, `Local: http://localhost:4200/`

Stop each with `Ctrl-C`. If you launched them in the background:

```bash
pkill -f 'go run ./cmd/api'; pkill -f 'engine.main'; pkill -f 'ng serve'
```

---

## 3. Smoke test

```bash
curl -s http://localhost:8081/healthz            # {"status":"ok"}
curl -s http://localhost:8081/readyz             # DB + Redis readiness
curl -s http://localhost:8081/api/v1/status      # subsystem breakdown
curl -s http://localhost:8081/metrics | head     # Prometheus metrics
curl -s http://localhost:9101/metrics | grep engine_up   # engine_up 1
curl -s http://localhost:9102/healthz            # {"status":"ok"} (chart indicators)
curl -s -o /dev/null -w '%{http_code}\n' http://localhost:4200/   # 200
```

To check strategy overlays directly, pick a version ID from `GET /api/v1/strategies`
(`latest_version_id`) and call:

```bash
curl -s "http://localhost:8081/api/v1/strategy-versions/<version-id>/indicators?symbol=TCS&tf=5m"
```

### View a strategy on the chart

1. Open `http://localhost:4200/chart`.
2. Pick a strategy in the **Strategy** dropdown (it uses the latest version).
3. The chart draws the strategy's `plot_overlays` (price lines, e.g. `ema_fast`,
   `ema_slow`) and `plot_subcharts` (`rsi` pane), with a legend above the chart.
   Scrolling left lazy-loads older candles and re-computes the overlay over the
   expanded window, so the strategy lines extend with the price history. Empty
   windows are skipped: the candles API returns `previous_bucket_time`, so the
   chart jumps across data gaps instead of stopping at the first missing range.
4. Deep links work: `/chart?version=<version-id>&tf=5m` or
   `/chart?strategy=<strategy-id>&symbol=TCS`.
5. The Go API proxies to the engine's indicator service on port `9102`
   (`ENGINE_INDICATORS_URL`, default `http://localhost:9102`). If the engine is
   down the chart shows "Strategy indicators unavailable".

### Edit or delete a strategy

On **Strategies** (`/strategies`):

- **Edit** opens inline name/description fields. **Save** calls
  `PATCH /api/v1/strategies/{id}`; duplicate names return a visible error.
- **Delete** asks for confirmation, then calls `DELETE /api/v1/strategies/{id}`
  and removes the row.

Deletion is a **soft delete** (`strategies.deleted_at`): immutable versions,
backtests, and paper history are retained, the strategy disappears from lists,
analytics, and new chart/backtest selection, and its name can be reused.
Migration `0017`/`0018` adds the column and filters the best-strategy view.

### Backtest data source (auto vs strict)

`POST /api/v1/backtests/run` accepts `data_source`:

- `auto` (default): coverage is advisory. The run is created, the
  `under_covered` list is returned, and P2 top-ups are enqueued. Engine jobs
  read TimescaleDB first and top up from Upstox only for gaps.
- `strict`: an under-covered run returns `422 insufficient_coverage`.

Cold persisted ranges (> 62 days) return **202** with `partial=true`,
`job_id`, and `retry_after_seconds`; the engine polls with backoff while
reporting a `PREPARING` phase. Data-prep budget is 300s per job (600s job
limit, 750k bars max). See `docs/adr/0030-backtest-cold-data-budget.md`.

### Dataset pinning (SS-042)

Engine jobs request `pin=1`. The candles response then includes
`dataset_hash` and `dataset_uri`; the bars are archived once at
`datasets/{sha256}.json` (content-addressed, deduped) and the hash is over
`bucket_time|open|high|low|close|volume|oi` in fixed 4-decimal formatting.
Provenance is persisted on `backtest_stock_metrics` as `dataset_hash`,
`dataset_uri`, `data_as_of`, and `data_source`.

A future `source=pin&hash=...` replay mode is designed but **not implemented**;
see `docs/adr/0031-pinned-dataset-replay.md`.

`Upstox Auth: degraded (expired)` in `/api/v1/status` is expected offline; the
platform still runs with stored candles. Re-auth from the UI at
`http://localhost:4200/settings` when you need live data.

Useful UI routes:

| Route | Page |
|---|---|
| `/chart` | Candlestick charts |
| `/strategies` | Strategy list / editor |
| `/backtests` | Backtest runs and detail |
| `/paper` | Paper trading deployments |
| `/analytics` | Analytics |
| `/status` | Live subsystem health |
| `/settings` | Upstox credentials / token |

---

## 4. Database migrations and data

```bash
make migrate-status   # current migration version
make migrate-up       # apply pending migrations
make migrate-down     # roll back one migration

make seed             # reference data: sectors, stocks, holidays, sessions
make seed-demo        # deterministic demo dataset
make seed-candles     # synthetic 1m candles + refresh continuous aggregates
```

Other data tools:

```bash
make tf-verify                                  # verify continuous aggregates
make ca-recompute STOCK=RELIANCE                # corporate-action factors
make ca-detect STOCK=RELIANCE                   # jump/quality detection
make backfill BACKFILL_ARGS='--symbol=TCS --tf=5m --from=2024-01-01'
```

The API runs with the migrated schema already in place, so you do **not** need
to run migrations just to start the app.

---

## 5. Tests and linters

```bash
make test              # all: Go + Python + Angular
make test-go
make test-engine
make test-web

make lint              # go vet + golangci-lint, ruff + mypy, tsc
make replay-fixtures   # paper-trading determinism gate
make restore-drill     # TimescaleDB backup/restore drill (needs pg tools)
```

Go tests may start testcontainers and therefore need Docker access.

---

## 6. Docker Compose path (optional, currently blocked here)

`make up` fails on this machine because the user cannot access the Docker
socket. To enable it:

```bash
sudo usermod -aG docker "$USER"
newgrp docker            # or log out and back in
docker ps                # must succeed before continuing
```

Then:

```bash
make demo    # boot, migrate, seed demo data, open the UI
make up      # or just: TimescaleDB, Redis, API, Engine, yfinance, web, Prometheus, Grafana
make down
```

The web container serves the production Angular build and proxies `/api`,
`/healthz`, and `/ws` to the API, so the UI is same-origin and needs no CORS.
Postgres data lives in the Docker named volume `pgdata` by default; set
`PGDATA_BIND=/absolute/host/path` in `.env` to bind-mount instead.

Ports published by `deploy/docker-compose.yml`:

| Service | Port |
|---|---|
| Web UI | `${WEB_PORT:-4200}` |
| API | `8080` (compose) vs `8081` (local `make api`) |
| TimescaleDB | `${POSTGRES_PORT}` = `5433` on this machine |
| Redis | `6379` |
| Prometheus | `9090` |
| Grafana | `3000` (admin/admin by default) |

Do not run the compose API and `make api` at the same time: compose binds
`8080`, the local API binds `8081`, and `8080` is already taken here.

---

## 7. Troubleshooting

| Symptom | Cause / fix |
|---|---|
| `make doctor` shows `db:connect FAIL` | Ran `go run ./cmd/doctor` instead of `make doctor`, so `.env` was not loaded. Or the password/port in `DATABASE_URL` is wrong (must be `5433` here). |
| `api:readyz FAIL ... connection refused` | API is not running. Start `make api`. |
| `listen tcp :8081: bind: address already in use` | Another API instance is running: `pkill -f 'cmd/api'`, or change `API_ADDR` in `.env` **and** the target in `web/proxy.conf.json`. |
| UI loads but API calls 404/502 | `web/proxy.conf.json` target does not match `API_ADDR`; restart `make web` after editing. |
| `permission denied ... docker.sock` | Add user to the `docker` group (Section 6). Local path does not need Docker. |
| `go: go.mod requires go >= 1.26.0` | `GOTOOLCHAIN` must be `auto` (default): `go env -w GOTOOLCHAIN=auto`. |
| `make engine` prints nothing | It tries `uv run`, then `.venv/bin/python`, then `python3`. Ensure `engine/.venv` exists (`cd engine && uv sync --extra dev`). |
| Chart says "Strategy indicators unavailable" | The engine indicator service is not reachable. Check `curl localhost:9102/healthz` (or `ENGINE_INDICATORS_URL` when using Docker) and the `make engine` logs. |
| `Upstox Auth: degraded (expired)` | Expected offline. Re-auth via `/settings`; token expires daily ~03:30 IST. |
| Grafana/Prometheus unreachable | They only run under `make up` (Docker), not under the local three-terminal setup. |
