# Backtesting Architecture

How a backtest moves through the repository: the Go API (control plane), Redis
Streams (transport), the Python engine (data plane), and Postgres/Redis/artifacts
(results). Scope is the backtest job path plus the engine components that run
outside it.

## At a glance

| Plane | Process | Responsibility | Key code |
| --- | --- | --- | --- |
| Control | `make api` (Go, `:8081`) | Validate a run, fan out per-stock jobs, track progress, persist results, serve the query API and WS frames | `api/internal/backtest/`, `api/internal/httpx/backtests.go`, `api/internal/queue/` |
| Transport | Redis Streams | Job stream, consumer group, progress stream, result cache, dead-letter stream, cancel flags | `engine/worker/consumer.py`, `api/internal/queue/redis_queue.go` |
| Data | `make engine` (Python 3.12, `:9101`) | Load candles, compile the strategy, run the vectorized engine, write artifacts, report metrics | `engine/engine/main.py`, `engine/worker/`, `engine/backtest/` |
| Storage | PostgreSQL + Redis + artifacts | Run lifecycle, per-stock metrics, sector summary, hot counters, trades/equity JSON | `db/migrations/0010_*`, `0011_*`, `0020_*` |

The web app (`make web`, `:4200`) is a client of the query API and the
`BACKTEST_PROGRESS` WebSocket frame. It has no direct engine access.

```
Angular ──REST──> Go API ──XADD jobs:backtest──> Redis ──XREADGROUP──> Python worker
   ▲                │                              ▲                       │
   │                ├── backtests + counters ──────┘                       │
   └──WS progress───┤                                                      │
                    ├── candles /api/v1/candles (DB-first + Upstox) <──────┤ (worker data loader)
                    ├── strategy version /api/v1/strategy-versions/{id} <──┤ (worker strategy loader)
                    └── POST /internal/runs/{run_id}/metrics <─────────────┘
```

## Request lifecycle

1. **Submit** — `POST /api/v1/backtests/run` (`backtests.go`). The body carries
   `strategy_version_id`, `timeframe`, `from`/`to`, an optional sector/symbol
   universe, param overrides, `data_source` (`auto`|`strict`), portfolio fields,
   and optional RL fields.
2. **Reuse check** — when `reuse_completed=true`, an existing `COMPLETED` /
   `COMPLETED_WITH_ERRORS` run with the same version, timeframe and range is
   returned with HTTP 200 and `reused=true` (`FindCompletedRun`).
3. **Validate** — timeframe, range (`from < to`), data-source policy, universe
   (at least one active stock), strategy version ownership.
4. **Coverage pre-flight** — see below. `auto` is advisory; `strict` rejects
   under-covered runs with HTTP 422 `insufficient_coverage`.
5. **Create run** — a `backtest_runs` row (`QUEUED`), merged params
   (version params + request params + portfolio params + data-source/RL fields),
   and Redis counters (`run:<id>` hash) are initialised.
6. **Fan out** — one `BacktestJob` per symbol is enqueued (8 concurrent
   producers). Job IDs are `<run_id>:<stock_id>`, so delivery is idempotent at
   the job level.
7. **Execute** — a Python worker pops jobs from the consumer group, loads
   candles and strategy code, runs `backtest.vectorized.run`, writes a
   `trades.json` artifact, and POSTs metrics to the API.
8. **Aggregate** — the orchestrator's monitor goroutine reads progress events,
   increments Redis counters, flushes counts to Postgres every 5 s, and
   broadcasts WS frames roughly once per second.
9. **Finalise** — on completion the results store computes sector summaries,
   the scorer writes composite scores, the run is marked terminal, and a final
   WS frame is sent.
10. **Query** — the UI polls `GET /api/v1/backtests/{id}` and reads results,
    summary, compare and artifacts through `BacktestResultsHandler`.

## Control plane (Go API)

### Endpoints

| Method + path | Purpose |
| --- | --- |
| `POST /api/v1/backtests/run` | Start or reuse a run (202, or 200 when reused) |
| `GET /api/v1/backtests` | List runs, filtered by version/status, paged |
| `GET /api/v1/backtests/{run_id}` | Run status + `done` / `percent` (live ETA arrives in progress frames) |
| `POST /api/v1/backtests/{run_id}/cancel` | Cooperative cancel |
| `DELETE /api/v1/backtests/{run_id}` | Delete a terminal run |
| `GET /api/v1/backtests/{run_id}/results` | Per-stock metrics, sortable and cursor-paged |
| `GET /api/v1/backtests/{run_id}/results/{symbol}` | One symbol, with presigned artifact URLs |
| `GET /api/v1/backtests/{run_id}/summary` | Aggregated run summary |
| `GET /api/v1/backtests/compare?run_ids=…` | Compare runs |
| `POST /internal/runs/{run_id}/metrics` | Worker → API metric upsert (internal) |
| `GET /api/v1/artifacts?key=…&expires=…&sig=…` | HMAC-verified trades/equity download (URLs are returned per symbol) |

### Orchestrator stages

`api/internal/backtest/orchestrator.go` owns the run lifecycle:

- **Universe** — `ResolveActiveUniverse(ctx, sectorIDs, symbols)`.
- **Param merge** — strategy-version parameters are the base; request params
  win; engine keys (`data_source`, `model_version`, `rl_weight`, `rl_learning`,
  `portfolio_mode`, `capital`, `max_positions`, `allocation`, `db_pool_limit`)
  are added.
- **Run record** — `backtest_runs` with `rules_version` and
  `cost_config_version` provenance.
- **Fan-out** — `queue.BacktestJob` per stock with limits
  `timeout_seconds=600`, `memory_mb=512`, `max_bars=750_000`.
- **Monitor** — a goroutine per run subscribes to the progress stream, dedupes
  by job ID (so a retried job cannot double-count), and keeps `completed` /
  `failed`.
- **Abort rule** — the run fails when more than 20 % of stocks fail
  (`failureAbortThreshold`); the queue is cancelled first.
- **Recovery** — `RecoverStaleRuns` marks `RUNNING` rows whose heartbeat is
  older than 30 s as `FAILED` on boot and cancels their queued work.
- **Cancellation** — `RequestCancel` + `queue.Cancel` + an in-process cancel
  channel; the worker also polls a Redis cancel key.

### Coverage pre-flight

`api/internal/backtest/preflight.go` compares the requested range with the
latest available candle and, when a gap planner is configured, the missing
span. Coverage below the threshold (default **0.80**) marks the symbol
under-covered.

- `strict` — any under-covered symbol returns `InsufficientCoverageError`
  (HTTP 422) and nothing runs.
- `auto` — under-covered symbols are advisory in the response and a durable
  backfill job is enqueued (`EnsureFresh`, deduped against in-flight work).
  For universes larger than 25 symbols the synchronous gap planner is skipped;
  each job's DB-first candle fetch performs the top-up instead.
- The worker likewise maps `strict` to `source=db` and `auto` to `source=auto`.
Backfill jobs write canonical `candles_1m` rows and then refresh the derived
aggregate(s) for the requested timeframe over the job range, so a cold
backtest range becomes readable from the DB rather than looping on `202
preparing`.

### Queue and progress

Redis Streams (`api/internal/queue/redis_queue.go`, `engine/worker/consumer.py`):

| Key / stream | Role |
| --- | --- |
| `jobs:backtest` | Job stream, consumer group `engine-workers` |
| `jobs:progress:<run_id>` | Monotonic progress events |
| `jobs:result:<job_id>` | Cached terminal result (24 h TTL) |
| `jobs:pending:<run_id>` | Per-run job set |
| `jobs:dead` | Dead-letter stream after retries |
| `cancel:<run_id>` | Cooperative cancel flag |
| `run:<run_id>` | Redis hash of completed/failed counters (24 h) |

Backpressure starts at 10 000 stream entries. The Go producer retries enqueue
with backoff; the worker retries a failed job up to 3 times, then dead-letters
it. `XAUTOCLAIM` recovers messages abandoned by a crashed consumer.

## Data plane (Python engine)

`make engine` starts `engine/engine/main.py`, which runs the Redis Streams
worker thread, an engine `/metrics` server on `:9101`, and an indicators HTTP
server on `:9102`. The executor is **warm**: numpy and pandas are imported at
module load so per-job startup stays small.

### Data loading

`build_api_data_loader` (`engine/worker/executor.py`) calls
`GET /api/v1/candles/{symbol}` with `source=db|auto`, `persist=1`, `adjust=1`,
`pin=1`. A `202`/`partial` response means the API is preparing data; the loader
polls with exponential backoff (capped at 10 s, 300 s deadline) while checking
the cancel flag. Returned bars are validated, converted to IST, and their
`dataset_hash` / `dataset_uri` / `data_as_of` / `data_source` attributes are
carried into the result payload for provenance (`db/migrations/0020_*`).

### Strategy loading

`build_api_strategy_loader` fetches
`GET /api/v1/strategy-versions/{id}`, compiles the stored `python_code` in the
worker process, caches it by version ID, and instantiates the subclass of
`sdk.BaseStrategy` with version params overlaid by job params. The static AST
validator used by the save/validate endpoints lives in `engine/sandbox/rules.py`;
backtest jobs execute on the warm worker, not in the sandbox child.

### Vectorized engine

`engine/backtest/vectorized.run` is the production path:

1. `execute_strategy` validates the OHLCV frame and the strategy output
   (`engine/sdk/validator.py`).
2. Signals are read as `{-1, 0, 1}`. With the default `signal_lag_bars=1`, a
   bar-`t` signal is queued and executed at bar `t+1`'s open.
3. Per bar, the loop builds the `ExecutionSimulator.on_bar` call. Optional
   layers may change the decision or the size first:
   - **confidence sizing** (`SizingRule.CONFIDENCE_SCALED`) scales size and caps
     risk per trade;
   - **RL runtime** (`params.rl_weight > 0`) blends online per-strategy
     decisions and can emit stop/target distances;
   - **hybrid policy** (`params.model_version`) blends a tabular RL policy with
     the strategy direction.
4. Indicators declared in `plot_overlays` / `plot_subcharts` are extracted as
   timestamp/value series for the chart.
5. `sim.finalize` returns a `BacktestResult` with metrics, trades, equity,
   drawdown, indicator series and `meta`.

The engine's `BacktestConfig` supports four sizing rules (`fixed_capital`,
`pct_equity`, `fixed_qty`, `confidence_scaled`). The API job path currently
constructs `FIXED_CAPITAL` with `capital` from the job params.

### Execution simulator

`engine/backtest/execution.py` is shared by the vectorized and event-driven
engines so fill, cost and equity accounting cannot drift:

- single position, long-only unless `allow_short`;
- next-bar-open reference price, tick rounding, slippage model, participation
  cap (default 10 % of bar volume);
- statutory charges via `costs` (segment-aware), `Decimal` money throughout;
- optional stop (fixed %, ATR multiple, probabilistic MAE quantile) and take
  profit; stops are signals/fills, not guaranteed prices;
- equity curve, drawdown snapshot per bar, and round-trip `Trade` records.

### Metrics and artifacts

`engine/metrics/compute.py` produces total trades, win rate, gross/net P&L,
return %, profit factor, expectancy, payoff ratio, max drawdown and duration,
Sharpe (bar and daily), Sortino, Calmar, CAGR, average holding period, exposure
and turnover. Annualisation is timeframe-aware (`1s`, `1m`, `3m`, `5m`, `15m`, `1h`,
`1d`). See `docs/domain/metric-definitions.md`.

The worker writes `trades.json` (trades + equity + drawdown, plus RL metadata)
through `LocalArtifactStore` under `ARTIFACT_DIR` (default
`/tmp/strategy-street-artifacts`). It returns a `file://` URI in the metric
payload; the API stores it in `trades_uri` (the schema also carries
`equity_uri`) and serves artifacts through its blob layer with short-TTL signed
URLs.

### RL and hybrid inference

- `params.model_version` (e.g. `rl_decision@1`) loads a `TabularPolicy` from
  the model registry (`RL_MODEL_REGISTRY_PATH` / `ML_REGISTRY_PATH`) and uses
  `HybridPolicy` to combine strategy and RL action weights at inference time.
- `params.rl_weight > 0` without a model version starts the online
  `RLRuntime` (`rl/runtime.py`), which updates causally from closed trades and
  persists state; `rl_learning=false` disables updates.
- RL metadata (`rl_runtime`, `rl_counts`, `hybrid_*`) is copied into
  `result.meta`, the trade artifact, and the metric payload.

## Results and persistence

| Table | Content |
| --- | --- |
| `backtest_runs` | Status, range, universe filter, merged params, counters, heartbeat, cancel flag, finalisation timestamp |
| `backtest_stock_metrics` | One row per (run, stock): trades, win rate, net P&L, return, profit factor, Sharpe/Sortino/Calmar, drawdown, expectancy, CAGR, holding period, artifact URIs, provenance |
| `backtest_sector_summary` | Run-level sector aggregates and composite score |

`FinaliseRun` computes the per-sector summary once the run is terminal;
`analytics.ScoreRun` writes the composite scores used by ranking/analytics.
Progress is read from Redis counters during a run and reconciled with Postgres
on every flush. The WS payload is `BACKTEST_PROGRESS` with run ID, done/total,
percent, current symbol, ETA and status.

## Engine modules not on the API job path

These are implemented and tested but are currently invoked by CLIs/tests, not
by the Redis job dispatcher:

| Module | Capability |
| --- | --- |
| `engine/backtest/portfolio.py` | Shared-cash multi-stock engine (one equity curve, max positions, equal/volatility/confidence allocation, intraday square-off, add-on ladder). The API validates and forwards `portfolio_mode`/`allocation`, but the worker still runs independent per-stock fan-out. |
| `engine/backtest/event_driven.py` | Point-in-time engine with a read-only, causality-guarded `HistoryView` and `on_bar` strategies. Used by the walk-forward harness; `run_event_driven` is exported. |
| `engine/backtest/walkforward.py` | Chronological/rolling IS/OOS folds, parameter grid, degradation and overfit flags. |
| `engine/backtest/stop_policy.py` | `FixedPctStop`, `ATRStop`, `ProbabilisticStop`; the engine tightens to the max-loss budget. |
| `engine/backtest/stop_eval.py` | OOS comparison harness for stop policies. |
| `engine/backtest/addon.py` | Bounded averaging-down ladder and risk-of-ruin simulation. |
| `engine/backtest/fno.py` | Instrument master, expiry/strike resolution, lot/tick rounding and indicative margin for F&O. |
| `engine/backtest/param_grid.py` | Grid expansion and ranking for walk-forward runs. |

## Invariants

- **Causality**: vectorized strategies may only read bars `0..t`;
  `signal_lag_bars` defaults to 1 so execution happens at the next open. The
  event-driven engine enforces this structurally via `HistoryView`.
- **Money**: engine accounting uses `Decimal`; JSON boundaries round to paise.
- **Determinism**: the sandbox/worker fixes seeds and timezone (`Asia/Kolkata`);
  results are reproducible given the same bars and params.
- **Idempotency**: job IDs are `run:stock`; the worker caches terminal results
  and the orchestrator dedupes progress by job ID. Duplicate delivery is safe.
- **Provenance**: every metric row can carry `dataset_hash`, `dataset_uri`,
  `data_source` and `data_as_of` for the exact input bars used.

## Configuration knobs

| Knob | Default | Where |
| --- | --- | --- |
| Coverage threshold | 0.80 | `defaultCoverageThreshold` |
| Progress flush | 5 s | `defaultFlushInterval` |
| WS broadcast | 1 s | `defaultBroadcastInterval` |
| Stale run heartbeat | 30 s | `defaultStaleHeartbeatAge` |
| Failure abort | 20 % of stocks | `failureAbortThreshold` |
| Job timeout / memory / bars | 600 s / 512 MB / 750 000 | `enqueueAll` limits |
| Queue backpressure | 10 000 entries | `defaultMaxStreamLen` |
| Worker retries | 3 | `defaultRetryCount` → `jobs:dead` |
| Result cache TTL | 24 h | `DEFAULT_RESULT_TTL_SECONDS` |
| Artifact dir | `/tmp/strategy-street-artifacts` | `ARTIFACT_DIR` |
| Engine metrics / indicators ports | 9101 / 9102 | `ENGINE_METRICS_PORT`, `ENGINE_INDICATORS_PORT` |

## File map

| Path | Role |
| --- | --- |
| `api/internal/httpx/backtests.go`, `backtest_results.go` | HTTP handlers, error mapping, artifact URLs |
| `api/internal/backtest/orchestrator.go` | Run lifecycle, fan-out, monitor, cancel, recovery |
| `api/internal/backtest/preflight.go` | Coverage checks and auto-mode top-up |
| `api/internal/backtest/portfolio.go` | Portfolio param validation |
| `api/internal/backtest/counters.go` | Redis run counters |
| `api/internal/queue/` | Stream transport, retries, dead letters, metrics |
| `api/internal/store/backtests/`, `backtestresults/` | Postgres run and result stores |
| `engine/engine/main.py` | Worker, metrics and indicators servers |
| `engine/worker/consumer.py` | Consumer group, retries, progress, metric POST |
| `engine/worker/executor.py` | Warm executor, data/strategy loaders, artifact write |
| `engine/backtest/vectorized.py` | Production single-stock engine |
| `engine/backtest/execution.py` | Shared execution/cost/equity simulator |
| `engine/backtest/types.py` | Config, result types, JSON schema |
| `engine/metrics/` | Metric suite and annualisation |
| `web/src/app/features/backtests/` | List/detail UI and `RunProgressService` (WS + poll fallback) |

## See also

- `docs/adr/0030-*` — DB-first data source and cold-run budget.
- `docs/adr/0031-*` — pinned dataset replay (future).
- `docs/adr/0032-*` — hybrid TimescaleDB + Upstox candle serving.
- `docs/adr/0008-*`, `docs/adr/0009-*` — Upstox rate limits and backfill.
- `docs/domain/metric-definitions.md` — metric formulas.
- `docs/contracts/strategy-sdk.md` — strategy input/output contract.
