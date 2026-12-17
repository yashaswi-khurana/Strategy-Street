# ADR 0009: Backfill Scope, Canonical `candles_1m` Target, Gap Detection & Scheduler Resilience

## Status
Accepted

## Amendment History
- **2026-12-03 (SS-044):** Amended by [ADR 0032](0032-hybrid-db-upstox-serving.md) (SS-044 requested ADR 0029; renumbered to avoid collision). Historical backfill remains the only writer of `candles_1m`, but serving is now hybrid: DB-first `source=auto` reads, vendor cold/macro reads, synchronous/asynchronous write-back, and a shared circuit breaker. `1s` retention is now **35 days**, not 7. Auto runs enqueue P2 top-ups and cold ranges return 202 while preparing.

## Context
[ADR 0008](0008-rate-limit-budget.md) established the single process-wide 2 RPS Upstox historical REST gateway (`api/internal/upstox/historical`) and noted that multi-year backfills require an incremental, resumable persistence layer (SS-009). Strategy Street serves 14 timeframes ([ADR 0004](0004-bucket-origins.md)): two raw hypertables (`candles_1s`, `candles_1m`), eight `1m`-derived continuous aggregates (`3m`, `5m`, `10m`, `15m`, `30m`, `1h`, `3h`, `1d`), and four `1d`-derived macro continuous aggregates (`15d`, `1mo`, `6mo`, `1y`).

Without explicit scope boundaries and durable gap-driven scheduling:
1. Attempting to backfill `1s` candles over REST (~252 calls/stock-year at 1 day/call) would consume the entire 2 RPS budget and populate data that TimescaleDB drops after 7 days.
2. Backfilling higher timeframes (`3m`..`1y`) directly would violate `IsWritable()` on continuous aggregates and duplicate data already derived from `candles_1m`.
3. Naive timestamp range checks would treat weekends, exchange holidays, and pre-listing periods as missing data, triggering endless redundant vendor requests.
4. Concurrent UI requests (`GET /api/v1/candles/{symbol}`) or process restarts during multi-night backfills would spawn duplicate jobs or lose progress, while sustained Upstox failures would waste rate-limit tokens.

## Decisions

### 1. `1s` Is Live-Only (`ErrNotBackfillable`)
`api/internal/backfill` rejects `candles.Timeframe1s` immediately in `Plan()` with `ErrNotBackfillable` (`"timeframe is not backfillable (1s is live-only)"`):
- **Rate-Limit Budget**: Upstox caps `seconds/1` historical queries to **1 day per call** (~252 calls per stock-year, ~1,260 calls per stock for 5 years; [ADR 0008](0008-rate-limit-budget.md)). Even a small watchlist of `1s` backfills would saturate the ~43,200-request 6-hour overnight budget and starve `1m` history and `P1UI`/`P2PaperWarmup` traffic.
- **35-Day Retention**: Per [ADR 0004](0004-bucket-origins.md), `candles_1s` carries a **7-day compression and 35-day retention policy**. Backfilling `1s` history older than 35 days is immediately discarded by TimescaleDB retention.
- **Boundary**: `candles_1s` is populated exclusively by live market-data streaming; historical backfill starts at `1m`.

### 2. `candles_1m` as the Canonical Backfill Target for SS-004 Continuous Aggregates
All historical candle backfills write exclusively to `candles_1m`:
- **Single Source of Truth**: Per [ADR 0004](0004-bucket-origins.md), `candles_1m` feeds all intraday continuous aggregates (`candles_3m`, `candles_5m`, `candles_10m`, `candles_15m`, `candles_30m`, `candles_1h`, `candles_3h`) **and** the session-aligned daily continuous aggregate `candles_1d` (anchored at `2015-01-01 09:15:00+05:30`).
- **Hierarchical Rollups Including `candles_1d`**: `candles_1d` in turn feeds the macro calendar continuous aggregates (`candles_15d`, `candles_1mo`, `candles_6mo`, `candles_1y`).
- **Write Restriction**: `IsWritable()` forbids direct application writes to continuous aggregates (`3m` through `1y`); TimescaleDB refresh policies autonomously materialize every higher timeframe once `candles_1m` is populated.
- **Request Efficiency**: Fetching `candles_1m` once satisfies every derived timeframe (`3m`..`1y`, including `1d`) without issuing separate vendor requests per timeframe.

### 3. Vendor `1m` History Depth (`earliest_available_at`)
Upstox `1m` history depth varies by instrument (listing date, exchange history, and vendor retention limits):
- `backfill_jobs` persists `earliest_available_at TIMESTAMPTZ` (exposed on `backfill.Job.EarliestAvailableAt *time.Time`).
- When a backfill reaches the oldest `1m` bar the vendor can supply for an instrument, recording `earliest_available_at` establishes the effective historical floor so subsequent `Plan()` and `EnsureFresh()` calls do not repeatedly re-query empty pre-listing or pre-vendor-history windows.

### 4. SQL `generate_series EXCEPT` Gap Detection (`Plan`)
`Plan(ctx, stockID, tf, from, to) ([]Gap, error)` computes missing coverage directly in PostgreSQL/TimescaleDB:
- **Expected Session Grid**: Generates expected 1-minute buckets via `generate_series`, excluding weekends and `exchange_holidays`, and respecting `market_sessions` (default `09:15–15:29` IST).
- **Set Difference**: Subtracts existing `candles_1m` buckets using `EXCEPT`, guaranteeing that weekends and market holidays never produce false gaps.
- **Coalescing**: Adjacent missing trading days/sessions and sparse holes within a month are coalesced into `[]Gap` (`From`, `To`, `Reason`) aligned with Upstox's 1-month (30-day) per-call `1m` limit, so even 50%-gappy data converges in `<= 2` vendor requests per missing month.

### 5. Durable Scheduler, In-Flight Deduplication & Circuit Breaker
- **Durable Queue & Startup Resume**: `backfill_jobs` (`db/migrations/0008_backfill_jobs.*.sql`) stores `pending`, `running`, `completed`, and `failed` jobs with `attempts`, `next_run_at`, `bars_fetched`, `bars_expected`, and `last_error`. Two worker goroutines (`Scheduler.Start` / `Close`) claim pending work via `FOR UPDATE SKIP LOCKED` ordered by `(status, next_run_at, priority, created_at)` and resume any jobs left in `running` on startup.
- **In-Flight Deduplication**: A partial unique index (`backfill_jobs_inflight_uniq` on `(stock_id, tf, range_from, range_to) WHERE status IN ('pending', 'running')`) and `EnsureFresh` ensure concurrent callers (e.g. parallel `GET /api/v1/candles/{symbol}` UI loads at `P1UI` or `make backfill`) join the existing in-flight job rather than issuing duplicate vendor fetches.
- **Circuit Breaker (`ErrCircuitOpen`)**: After **5 consecutive Upstox errors** the shared scheduler/provider circuit opens for **60 seconds**, logs, and increments `backfill_circuit_open_total`. `source=auto` reads then degrade to DB-only (`partial=true`, `degraded`) instead of failing; `source=upstox` returns 503.
- **Observability & Surfaces**: Progress is emitted via `ProgressEvent` and metrics (`backfill_jobs_total{status}`, `backfill_gaps_filled_total`, `backfill_bars_written_total`, `backfill_circuit_open_total`). Interactive callers (`GET /api/v1/candles/{symbol}`) receive cached candles immediately alongside `backfill_pending` and `progress`, while operators can trigger targeted runs via `api/cmd/backfill/main.go` (`make backfill --symbol=TCS --tf=5m --from=2024-01-01`).

### 6. DB-First Serving, Vendor Cold Tier & Macro Vendor-Direct (SS-044)
Serving decisions are documented in [ADR 0032](0032-hybrid-db-upstox-serving.md); they do not change the backfill write target:
- **Warm reads** (`source=auto` with complete DB coverage) never consume vendor budget and never write back.
- **Cold/uncovered reads** fetch from the vendor. `persist=1` (backtests) writes 1m synchronously and refreshes CAGGs; charts use the bounded async write-back queue.
- **Cold backtests** over 62 days with incomplete coverage return `202 partial=true` with a `job_id`; a P2 `EnsureFresh` top-up is queued and the engine polls until covered or its 300s data-prep budget expires.
- **Macro timeframes** (`15d`, `1mo`, `6mo`, `1y`) are served from permanent CAGGs when covered; when uncovered, `auto` requests that macro timeframe directly from the vendor instead of fabricating a 1m history.
- **Adjustment** is applied at read time (`adjust=1`); stored 1m bars stay raw.
- **Dataset pinning** (`pin=1`) archives the exact served bars content-addressed and records `dataset_hash`/`dataset_uri` on results.


## Consequences

### Positive
- **Budget & Storage Discipline**: Blocking `1s` backfills prevents wasting 2 RPS capacity on 7-day-retention tick data.
- **Single-Pass Multi-Timeframe Coverage**: Backfilling `candles_1m` automatically populates `3m`..`1d` and hierarchical `15d`..`1y` continuous aggregates without violating `IsWritable()`.
- **Zero False-Positive Gaps**: SQL `generate_series EXCEPT` with `exchange_holidays`, `market_sessions`, and `earliest_available_at` avoids querying closed days and pre-history ranges, while coalescing keeps sparse-month recovery to `<= 2` requests/month.
- **Crash-Safe & Deduplicated Execution**: `FOR UPDATE SKIP LOCKED`, startup `running`-job recovery, `backfill_jobs_inflight_uniq`, and the 5-error / 60s circuit breaker protect both database state and Upstox rate-limit budget.

### Negative / Trade-offs
- **No Historical `1s` Replay**: Backtests or charts requiring `1s` granularity older than the 35-day live retention window are unsupported.
- **Continuous Aggregate Refresh Lag**: Higher timeframes (`3m`..`1y`) depend on TimescaleDB continuous aggregate refresh policies (or explicit refresh) to reflect newly backfilled `candles_1m` rows.
- **Exact-Range Deduplication Key**: `backfill_jobs_inflight_uniq` deduplicates exact `(stock_id, tf, range_from, range_to)` tuples; overlapping but non-identical ranges still rely on `Plan()` / `candles_1m` idempotency to avoid redundant work.
