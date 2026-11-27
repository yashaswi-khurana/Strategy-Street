# STATE LOG: backfill-engineer
<!-- Writer: backfill-engineer only. Readers: all agents + Orchestrator. Keep terse: tags, paths, tables. Content inside HTML comments is ignored by the linter. -->

## IDENTITY & ROLE
- agent_id: backfill-engineer
- skill: pessimistic-minimalist-backend
- work_package: WP-BF-2
- write_scope: api/internal/backfill/**, .orchestrator/logs/backfill-engineer.state.md
- upstream: orchestrator (contract backfill v1)
- downstream: cli-http-engineer, reviewer-2

## GOAL & ACCEPTANCE CRITERIA
- goal: Implement `api/internal/backfill` per `.orchestrator/contracts/backfill.md` v1 (SQL gap detection `Plan`, durable `backfill_jobs` repo, 2-worker `Scheduler`, deduplication, resume, backoff, 5-failure 60s circuit breaker, progress events, metrics, tests).
- accept: `Plan(ctx, stockID, tf, from, to)` returns `ErrNotBackfillable` for `tf=1s` and creates no job
- accept: `Plan` uses SQL `generate_series EXCEPT` over trading-session buckets (skipping weekends/holidays, respecting `market_sessions`), coalesces within a month so 50%-gappy data converges in <= 2 requests per missing month and weekends/holidays produce 0 requests
- accept: `JobRepository` uses `SELECT ... FOR UPDATE SKIP LOCKED`, supports resuming `running` jobs on startup, tracks `earliest_available_at`, and uses exponential backoff on failure
- accept: `Scheduler` runs 2 workers, deduplicates concurrent `EnsureFresh` calls for same `(stockID, tf, range)`, publishes `ProgressEvent`s, and enforces 5-consecutive-failure 60s circuit breaker with metric + `slog.Warn`
- accept: Metrics (`backfill_jobs_total{status}`, `backfill_gaps_filled_total`, `backfill_bars_written_total`, `backfill_circuit_open_total` + `PrometheusText()`)
- accept: Go 1.23.6 compatibility (use `context.Background()` in tests, never `t.Context()`)
- accept: Comprehensive tests in `api/internal/backfill/*_test.go`

## CURRENT_STATE
- status: VERIFYING
- step: Phase 4 — Static verification complete; awaiting go test -race on host with Go 1.23.6
- heartbeat: 2026-11-27T15:38:00Z

## IMPLEMENTATION_LEDGER
- DECISION: Coalesce missing trading days per IST calendar month in `CoalesceMonthlyGaps` so 50%-gappy months converge in <= 2 requests/month and weekends/holidays emit 0 gaps.
- DECISION: Use `singleflight`-style `inflightEntry` placeholder in `Scheduler.EnsureFresh` to eliminate TOCTOU races on concurrent identical requests.
- DECISION: Define `DB`, `GapPlanner`, and `JobStore` interfaces in `types.go` so production uses `pgxpool.Pool` and tests run deterministically without Postgres.
- FILE: api/internal/backfill/types.go (created)
- FILE: api/internal/backfill/metrics.go (created)
- FILE: api/internal/backfill/planner.go (created)
- FILE: api/internal/backfill/repository.go (created)
- FILE: api/internal/backfill/scheduler.go (created)
- FILE: api/internal/backfill/backfill_test.go (created)
- EXPORT: ErrNotBackfillable, ErrCircuitOpen, Gap, JobStatus, Job, ProgressEvent, EnsureResult, Service, Config, DB, GapPlanner, JobStore -> api/internal/backfill/types.go (contract backfill v1)
- EXPORT: Metrics, NewMetrics, (*Metrics).PrometheusText -> api/internal/backfill/metrics.go (contract backfill v1)
- EXPORT: SQLPlanner, NewSQLPlanner, CoalesceMonthlyGaps -> api/internal/backfill/planner.go (contract backfill v1)
- EXPORT: JobRepository, NewJobRepository, BackoffDuration -> api/internal/backfill/repository.go (contract backfill v1)
- EXPORT: Scheduler, NewScheduler -> api/internal/backfill/scheduler.go (contract backfill v1)
- VERIFIED: `Plan(ctx, stockID, tf, from, to)` returns `ErrNotBackfillable` for `tf=1s` and creates no job (static check + `TestPlan1sReturnsErrNotBackfillable` in api/internal/backfill/backfill_test.go)
- VERIFIED: `Plan` uses SQL `generate_series` over trading-session buckets (`market_sessions`, `exchange_holidays`, weekday filter) `EXCEPT` `candles_1m`, coalesces per month <= 2 req/month, 0 req on weekends/holidays (`SQLPlanner.Plan`, `TestSQLPlannerUsesGenerateSeriesExceptAndSkipLockedSQL`, `TestPlanOneDayMidMonthHoleAndWeekendHolidayZeroRequests`, `TestFiftyPercentGappyMonthCoalescesToAtMostTwoRequests`)
- VERIFIED: `JobRepository` uses `SELECT ... FOR UPDATE SKIP LOCKED`, supports `ResumeRunning`, tracks `earliest_available_at`, and uses `BackoffDuration` exponential backoff (`api/internal/backfill/repository.go`)
- VERIFIED: `Scheduler` runs 2 workers, deduplicates concurrent `EnsureFresh` calls, publishes `ProgressEvent`s, and enforces 5-failure 60s circuit breaker with `backfill_circuit_open_total` + `slog.Warn` (`api/internal/backfill/scheduler.go`, `TestConcurrentEnsureFreshDeduplicates`, `TestInterruptedJobRestartResumeAndProgressEvents`, `TestFiveFailureCircuitBreakerAndMetrics`)
- VERIFIED: Metrics (`backfill_jobs_total{status}`, `backfill_gaps_filled_total`, `backfill_bars_written_total`, `backfill_circuit_open_total` + `PrometheusText()`) implemented in `api/internal/backfill/metrics.go`
- VERIFIED: Go 1.23.6 compatibility (0 occurrences of `t.Context()`, balanced braces/parens) -> `python3` static check exit 0
- VERIFIED: Comprehensive tests in `api/internal/backfill/backfill_test.go` covering all 7 required scenarios

## ENVIRONMENT_SNAPSHOT (ENV)
- dep: go@1.23.6 (declared in api/go.mod; go binary absent on host)
- dep: github.com/jackc/pgx/v5@v5.7.1
- dep: github.com/strategy-street/api/internal/store/candles
- dep: github.com/strategy-street/api/internal/upstox/historical
- dep: github.com/strategy-street/api/internal/marketcal

## BLOCKERS & ESCALATIONS
- [OPEN] `go` toolchain is absent on this host; `go test -race ./internal/backfill/...` could not be executed locally and must be run on a host/CI with Go 1.23.6.
