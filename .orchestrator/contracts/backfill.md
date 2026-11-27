# CONTRACT: backfill v1   status: FROZEN
- producer: db-engineer, backfill-engineer   consumers: cli-http-engineer, docs-engineer
- shared paths: `db/migrations/0008_backfill_jobs.*.sql`, `api/internal/backfill/**`, `api/internal/httpx/**`, `api/cmd/backfill/**`, `api/cmd/api/main.go`, `Makefile`

## 1. Database Schema (`backfill_jobs`)
```sql
CREATE TABLE IF NOT EXISTS backfill_jobs (
  id                    BIGSERIAL PRIMARY KEY,
  stock_id              INT NOT NULL REFERENCES stocks(id) ON DELETE CASCADE,
  tf                    TEXT NOT NULL,
  range_from            TIMESTAMPTZ NOT NULL,
  range_to              TIMESTAMPTZ NOT NULL,
  priority              SMALLINT NOT NULL DEFAULT 2,
  status                TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'running', 'completed', 'failed')),
  attempts              INT NOT NULL DEFAULT 0,
  next_run_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
  last_error            TEXT,
  bars_fetched          BIGINT NOT NULL DEFAULT 0,
  bars_expected         BIGINT NOT NULL DEFAULT 0,
  earliest_available_at TIMESTAMPTZ,
  created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at            TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS backfill_jobs_claim_idx
  ON backfill_jobs (status, next_run_at, priority, created_at)
  WHERE status = 'pending';

CREATE UNIQUE INDEX IF NOT EXISTS backfill_jobs_inflight_uniq
  ON backfill_jobs (stock_id, tf, range_from, range_to)
  WHERE status IN ('pending', 'running');
```

## 2. Go Package `github.com/strategy-street/api/internal/backfill`
### Types & Errors
- `var ErrNotBackfillable = errors.New("timeframe is not backfillable (1s is live-only)")`
- `var ErrCircuitOpen = errors.New("backfill circuit breaker open")`
- `type Gap struct { From time.Time; To time.Time; Reason string }`
- `type JobStatus string` (`pending`, `running`, `completed`, `failed`)
- `type Job struct { ID int64; StockID int; InstrumentKey string; Timeframe candles.Timeframe; From time.Time; To time.Time; Priority historical.Priority; Status JobStatus; Attempts int; NextRunAt time.Time; LastError string; BarsFetched int64; BarsExpected int64; EarliestAvailableAt *time.Time; CreatedAt time.Time; UpdatedAt time.Time }`
- `type ProgressEvent struct { JobID int64; StockID int; Timeframe candles.Timeframe; BarsFetched int64; BarsExpected int64; Status JobStatus }`

### SQL Gap Detection (`Plan`)
- `Plan(ctx context.Context, stockID int, tf candles.Timeframe, from, to time.Time) ([]Gap, error)`:
  - If `tf == candles.Timeframe1s`, returns `ErrNotBackfillable` immediately.
  - Uses a SQL `generate_series` query over expected trading-session buckets (excluding weekends and `exchange_holidays`, respecting `market_sessions` or default `09:15-15:29` IST) `EXCEPT` stored `candles_1m` buckets, then coalesces contiguous missing trading days/sessions into `[]Gap` (never emitting gaps on weekends/holidays, and coalescing sparse holes within a month so 50%-gappy data converges in <= 2 vendor requests per missing month).

### Scheduler & Circuit Breaker
- `type Service interface` / `*Scheduler`:
  - `Plan(ctx context.Context, stockID int, tf candles.Timeframe, from, to time.Time) ([]Gap, error)`
  - `Run(ctx context.Context, stockID int, instrumentKey string, tf candles.Timeframe, gaps []Gap, p historical.Priority) error`
  - `EnsureFresh(ctx context.Context, stockID int, instrumentKey string, tf candles.Timeframe, from, to time.Time, p historical.Priority) (EnsureResult, error)`
  - `Start(ctx context.Context)` / `Close() error`: 2 worker goroutines, `FOR UPDATE SKIP LOCKED` job claiming, resume `running` jobs on startup, in-flight deduplication on `(stockID, tf, from, to)` so concurrent callers join the existing job, circuit breaker (5 consecutive Upstox errors -> pause 60s, log + metric), progress event channel/callback.
- Metrics: `backfill_jobs_total{status}`, `backfill_gaps_filled_total`, `backfill_bars_written_total`, `backfill_circuit_open_total`.

## 3. HTTP & CLI
- `GET /api/v1/candles/{symbol}?tf=1m&from=...&to=...`:
  - Looks up stock by symbol, reads cached candles via `CandleStore.Range`, triggers `EnsureFresh(..., historical.P1UI)` when gaps exist, and returns JSON `{ "candles": [...], "backfill_pending": bool, "progress": { "bars_fetched": ..., "bars_expected": ... } }` immediately.
- `api/cmd/backfill/main.go` + `Makefile` target `backfill`:
  - `make backfill --symbol=TCS --tf=5m --from=2024-01-01`

## 4. Change rule
Only the Orchestrator edits this file.
