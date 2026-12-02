# ADR 0030: Backtest Data Source, DB-First Reads & Cold-Run Budget

## Status
Accepted (SS-041)

## Context
Backtests need deterministic, adjusted OHLCV over multi-year ranges. TimescaleDB
is the system of record, but a cold run may request history the database does
not yet have (new listing, pruned range, first backtest for a symbol). Fetching
years of 1-minute data synchronously inside one HTTP request is slow and holds
connections open; rejecting the run is hostile in the default path.

## Decisions

### 1. `data_source`: `auto` (default) vs `strict`
`POST /api/v1/backtests/run` accepts `data_source`:
- `auto` — coverage is **advisory**. The run is created, the under-covered list
  is returned in `under_covered`, and P2 backfills are enqueued. Jobs read
  DB-first and top up from Upstox.
- `strict` — coverage below threshold still returns `422
  insufficient_coverage`, even if `allow_partial=true` is sent.

The effective policy is persisted in `backtest_runs.params_json` as
`data_source` and copied onto every `queue.BacktestJob`.

### 2. DB-first `source=auto`
The candle router serves a cold window from TimescaleDB when coverage is
complete (same tolerance used for the hot tail). The vendor is used only when
the DB cannot satisfy the window. This makes warm reruns vendor-free and keeps
the DB authoritative for reproducible results.

### 3. Sync budget + `202 preparing data`
For `persist=1` (backtest) `source=auto` requests whose span exceeds **62
days**, the API first checks DB coverage. If incomplete, it enqueues a P2
backfill and returns:

```json
{
  "candles": [],
  "partial": true,
  "job_id": 123,
  "status": "pending",
  "retry_after_seconds": 2
}
```

with HTTP **202**. The engine loader polls the same URL with exponential
backoff (1s → 10s cap) until data is ready or its data-prep deadline fires.
While polling it emits a `PREPARING` progress status.

Ranges at or below the budget are fetched synchronously from the vendor and
written back (`persist=1`), preserving the fast path for monthly windows.

### 4. Cold-run budget
- Engine data-prep timeout: **300s** per job (`build_api_data_loader`).
- Queue job limit: **600s**, leaving headroom for polling + compute.
- `MaxBars`: **750,000**. Five years of 1-minute data is ≈ 472,500 bars
  (252 sessions × 375 bars × 5), so it fits with margin.
- Loader appends `source=<db|auto>&persist=1&adjust=1`. `strict` maps to
  `source=db`; SS-042 adds `pin=1` so each job's bars are archived and hashed.

### 5. Cancellation
The engine forwards the run's cancel flag into the data loader. Poll sleeps are
sliced (≤250ms) so a cancelled run stops requesting within a poll interval;
`JobCancelled` is mapped to a `cancelled` job outcome and the orchestrator marks
the run `CANCELLED`. A shared backfill already handed to the scheduler may
finish in the background, but no further requests are made on behalf of the run.

## Consequences
### Positive
- Default runs no longer fail on cold history.
- Warm reruns bypass Upstox entirely.
- Multi-year 1m runs are bounded by explicit time/bar budgets.

### Negative / Trade-offs
- A cold `auto` run depends on the backfill scheduler and Upstox token; if the
  vendor is unavailable the job times out rather than rejecting immediately.
- The 62-day sync budget is a constant; smaller windows still block on the
  vendor and synchronous write-back.
- Strict runs cannot benefit from the engine's Upstox top-up by design.
