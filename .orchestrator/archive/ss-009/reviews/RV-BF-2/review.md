# Code Review

## 1. Executive Summary & Change Stack Digest
- **New Features:** `api/internal/backfill/types.go`, `api/internal/backfill/metrics.go`, `api/internal/backfill/planner.go`, `api/internal/backfill/repository.go`, `api/internal/backfill/scheduler.go` implement durable `backfill_jobs` queueing, SQL `generate_series EXCEPT` gap detection, 2-worker scheduling with in-flight deduplication, crash-resume, exponential backoff, 5-failure/60s circuit breaker, progress events, and Prometheus metrics per `.orchestrator/contracts/backfill.md` v1.
- **Tests:** `api/internal/backfill/backfill_test.go` covers `1s` rejection (`ErrNotBackfillable`), SQL `generate_series EXCEPT` / `FOR UPDATE SKIP LOCKED` query shapes, mid-month gap + weekend/holiday zero-request behavior, <=2-request/month coalescing on 50%-gappy months, concurrent `EnsureFresh` deduplication, crash-resume + `ProgressEvent`, 5-failure circuit breaker + metrics, and `BackoffDuration`.
_Reviewed: 6 files across 4 stacks (API Contract, Data Layer, Core Business Logic, Tests). Skipped: none (note: `go` toolchain absent on host; `go test -race` not executed)._

## 2. Reviewer's Guide

### Control-flow diagram
```mermaid
sequenceDiagram
    participant C as Caller
    participant S as Scheduler
    participant P as SQLPlanner
    participant R as JobRepository
    participant W as WorkerLoop
    participant U as HistoricalClient
    C->>S: EnsureFresh(stockID, tf, from, to)
    S->>S: inflight[key] singleflight check
    S->>P: Plan(stockID, tf, from, to)
    P-->>S: []Gap (monthly coalesced)
    S->>R: Enqueue (ON CONFLICT DO UPDATE)
    S-->>C: EnsureResult(BackfillPending=true)
    W->>R: ClaimNext (FOR UPDATE SKIP LOCKED)
    W->>U: Fetch(1m, gap.From, gap.To)
    alt 5 consecutive failures
        W->>W: Open circuit 60s + slog.Warn + metric
    else success
        W->>R: MarkCompleted + ProgressEvent
    end
```

### Blast-Radius & File Risk Table
| File | Change Stack | Blast Radius / Affected Callers | Risk Level |
|---|---|---|---|
| `api/internal/backfill/types.go` | API Contract | Defines `Service`, `Job`, `Gap`, `EnsureResult`, `ProgressEvent`, `ErrNotBackfillable`, `ErrCircuitOpen` (no in-repo callers yet) | Low |
| `api/internal/backfill/planner.go` | Data Layer | Queries `stocks`, `market_sessions`, `exchange_holidays`, `candles_1m` (`0001_metadata.up.sql`, `0002_candles.up.sql`) | Medium |
| `api/internal/backfill/repository.go` | Data Layer | Reads/writes `backfill_jobs` (`0008_backfill_jobs.up.sql`) with `ON CONFLICT` and `FOR UPDATE SKIP LOCKED` | Low |
| `api/internal/backfill/scheduler.go` | Core Business Logic | Coordinates `GapPlanner`, `JobStore`, `candles.CandleStore`, `historical.Client`, `marketcal.Calendar` | Medium |
| `api/internal/backfill/metrics.go` | Core Business Logic | Exposes `backfill_jobs_total{status}`, `backfill_gaps_filled_total`, `backfill_bars_written_total`, `backfill_circuit_open_total` | Low |
| `api/internal/backfill/backfill_test.go` | Tests | Unit tests using in-memory fakes and `sqlCaptureDB` | Low |

### AST Metrics Table
| Function | Length | Cognitive Complexity | Working Memory | Quality Score | Verdict |
|---|---|---|---|---|---|
| `Scheduler.processJob` | ~97 | ~21 | ~9 | 32% | Refactor |
| `Scheduler.EnsureFresh` | ~95 | ~14 | ~8 | 58% | Refactor |
| `SQLPlanner.Plan` | ~38 | ~9 | ~6 | 97% | OK |
| `CoalesceMonthlyGaps` | ~42 | ~10 | ~7 | 93% | OK |
| `Scheduler.fetchAndStoreGap` | ~36 | ~7 | ~7 | 99% | OK |
| `JobRepository.Enqueue` | ~55 | ~3 | ~6 | 80% | OK |
| `JobRepository.ClaimNext` | ~17 | ~3 | ~3 | 100% | OK |
| `JobRepository.ResumeRunning` | ~25 | ~4 | ~4 | 100% | OK |
| `BackoffDuration` | ~23 | ~7 | ~4 | 100% | OK |

_Note: All metrics are hand-estimated (`~`) because `go` / `gocognit` are not installed on this host._

## 3. Merge Gate
> **APPROVED WITH SUGGESTIONS** (0 Critical, 0 High, 1 Medium)

## 4. Findings

### 1. Medium — Unaligned `from` timestamp causes false-positive missing minute in `EXCEPT`
`[api/internal/backfill/planner.go | L64-68 | gapDetectionQuery | Data Layer / Off-by-one | CWE-193]`

**Cause** `expected_buckets` truncates `s.win_from` via `date_trunc('minute', s.win_from)` (producing e.g. `09:15:00` when `from` is `09:15:30`), while the `candles_1m` subtrahend filters `bucket_time >= $2` (`09:15:30`). **Consequence** An already-stored `09:15:00` candle is excluded from the `EXCEPT` right-hand side and falsely reported as a missing bucket when `from` has non-zero seconds. **Blast Radius** Affects `SQLPlanner.Plan` and any `Scheduler.EnsureFresh` caller passing unaligned `from` timestamps. **Fix** Truncate `$2` to the minute in the `candles_1m` filter so both sides of `EXCEPT` align on minute boundaries.

```suggestion
	SELECT bucket_time FROM expected_buckets
	EXCEPT
	SELECT bucket_time FROM candles_1m
	WHERE stock_id = $1 AND bucket_time >= date_trunc('minute', $2::timestamptz) AND bucket_time <= $3
```

**Verify:** `Agent: add a test or SQL integration check with from=09:15:30 IST and 09:15:00 present in candles_1m, asserting 09:15:00 is not returned as missing.`
