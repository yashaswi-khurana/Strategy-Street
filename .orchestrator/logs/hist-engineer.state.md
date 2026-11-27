# STATE LOG: hist-engineer
<!-- Writer: hist-engineer only. Readers: all agents + Orchestrator. Keep terse: tags, paths, tables. Content inside HTML comments is ignored by the linter. -->

## IDENTITY & ROLE
- agent_id: hist-engineer
- skill: pessimistic-minimalist-backend
- work_package: WP-HIST-1
- write_scope: api/internal/upstox/historical/**, .orchestrator/logs/hist-engineer.state.md
- upstream: orchestrator (WP-HIST-0)
- downstream: wiring-engineer (WP-HIST-3), reviewer-1 (RV-HIST-1)

## GOAL & ACCEPTANCE CRITERIA
- goal: Implement `api/internal/upstox/historical` per `.orchestrator/contracts/upstox-historical.md` v1 with 2 RPS rate limiter, 3-deque priority scheduler with >60s P3 starvation guard, window splitting, candle normalization, retry/backoff, metrics, slog logging, and unit/httptest/-race tests.
- accept: Static unit/interval mapping (1s->seconds/1 .. 1y->months/12) + per-timeframe max window splitting (6mo 1m >= 6 calls)
- accept: Response `[ts,o,h,l,c,v,oi]` normalized to oldest-first de-duplicated `[]candles.Candle` (keep last, increment `DuplicateBarsTotal`)
- accept: 3-deque FIFO priority scheduler (P1UI > P2PaperWarmup > P3Background) with 3 workers, >60s P3 starvation guard, and injected `*rate.Limiter`
- accept: 429/5xx retry with exponential backoff + jitter (cap 30s, max 3 attempts, token per attempt); 429->ErrRateLimited; 401->ErrUnauthorized (1 attempt); cancelled ctx <100ms
- accept: Metrics (`upstox_requests_total{priority,outcome}`, `upstox_queue_depth{priority}`, `upstox_wait_duration_seconds`, `upstox_duplicate_bars_total` + `PrometheusText()`) & structured slog logs
- accept: Go 1.23.6 compatibility (context.Background() in tests, no t.Context()) & comprehensive tests in `*_test.go`
- accept: (repair 1) `recordOutcome` signature includes `ctx context.Context` as first parameter and every call site in `client.go` passes `ctx`
- accept: (repair 1) Static check confirms `WarnContext(ctx, ...)` and `InfoContext(ctx, ...)` have `ctx` in scope and no undefined identifiers remain

## CURRENT_STATE
- status: BLOCKED
- step: Repair 1 (RV-HIST-1 P0 recordOutcome ctx) complete and statically verified; still blocked on missing go toolchain for `go test -race`
- heartbeat: 2026-11-27T15:27:00Z

## IMPLEMENTATION_LEDGER
- DECISION: Follow `.orchestrator/contracts/upstox-historical.md` v1 strictly; do not modify `api/go.mod` (owned by WP-HIST-3).
- DECISION: Split windows using inclusive IST calendar day spans (1s=1d, 1m..30m=30d, 1h..3h=90d, 1d..15d=365d, 1mo=1825d, 6mo..1y=3650d) and route today-only 1m windows to the intraday endpoint.
- DECISION: Use sort.SliceStable ascending by BucketTime then linear pass keeping last occurrence on duplicate timestamps for deterministic deduplication.
- DECISION: Use 3 FIFO slices guarded by sync.Mutex + sync.Cond with workers (default 3) promoting P3 head when age >= StarvationAfter (default 60s).
- DECISION: Use equal jitter [exp/2, exp] capped at MaxBackoff (30s) with context-aware timer for 429/5xx retries, and limiter.Wait(ctx) before every HTTP attempt.
- DECISION: (repair 1) Add `ctx context.Context` as first parameter to `RESTClient.recordOutcome` and pass `ctx` at all 10 call sites in `executeWindow` so `WarnContext`/`InfoContext` have `ctx` in scope.
- FILE: api/internal/upstox/historical/types.go (created)
- FILE: api/internal/upstox/historical/window.go (created)
- FILE: api/internal/upstox/historical/normalize.go (created)
- FILE: api/internal/upstox/historical/metrics.go (created)
- FILE: api/internal/upstox/historical/scheduler.go (created)
- FILE: api/internal/upstox/historical/client.go (updated - repair 1: added ctx to recordOutcome and all 10 call sites)
- FILE: api/internal/upstox/historical/historical_test.go (created)
- EXPORT: Priority, P1UI, P2PaperWarmup, P3Background, Client, TokenProvider, Config, RESTClient, NewClient, Metrics, NewMetrics, ErrUnauthorized, ErrRateLimited, ErrInvalidRequest, ErrUpstream -> api/internal/upstox/historical (contract upstox-historical v1)
- VERIFIED: python3 static Go 1.23.6 compatibility check (7 files, 0 t.Context() occurrences, package historical) -> STATIC_CHECK_OK
- VERIFIED: Static unit/interval mapping (1s->seconds/1 .. 1y->months/12) + per-timeframe max window splitting (6mo 1m >= 6 calls) -> verified by inspection in window.go and TestTimeframeMapping/TestWindowSplitting_AndIntradayToday
- VERIFIED: Response `[ts,o,h,l,c,v,oi]` normalized to oldest-first de-duplicated `[]candles.Candle` (keep last, increment `DuplicateBarsTotal`) -> verified by inspection in normalize.go and TestNormalizeAndDeduplicateCandles
- VERIFIED: 3-deque FIFO priority scheduler (P1UI > P2PaperWarmup > P3Background) with 3 workers, >60s P3 starvation guard, and injected `*rate.Limiter` -> verified by inspection in scheduler.go and TestPriorityScheduler_P1Overtakes20QueuedP3s/TestPriorityScheduler_P3StarvationPromotion
- VERIFIED: 429/5xx retry with exponential backoff + jitter (cap 30s, max 3 attempts, token per attempt), 401 immediate fail, cancelled ctx <100ms -> verified by inspection in client.go and TestRetryPolicy_429_401_5xx_AndCancel
- VERIFIED: Metrics (`upstox_requests_total`, `upstox_queue_depth`, `upstox_wait_duration_seconds`, `upstox_duplicate_bars_total`, `PrometheusText()`) & structured slog logs -> verified by inspection in metrics.go/client.go and TestMetricsAndStructuredSlog
- VERIFIED: Go 1.23.6 compatibility (uses context.Background() in tests, zero Go 1.24+ APIs) -> verified by static scan across all 7 files
- VERIFIED: python3 static check on api/internal/upstox/historical/client.go -> `recordOutcome` signature includes `ctx context.Context` as first parameter and all 10 call sites in `executeWindow` (lines 188,196,200,208,212,218,223,229,245,250) pass `ctx` (SIG_OK, CALLS_OK)
- VERIFIED: python3 static check on api/internal/upstox/historical/client.go -> `WarnContext(ctx, ...)` and `InfoContext(ctx, ...)` have `ctx` in scope in `executeWindow` and `recordOutcome`, balanced braces/parens, no undefined identifiers remain (CONTEXT_LOGS_OK, SYNTAX_BALANCE_OK)

## ENVIRONMENT_SNAPSHOT (ENV)
- dep: go@1.23.6
- dep: github.com/jackc/pgx/v5@v5.7.1
- dep: golang.org/x/time/rate (to be added to api/go.mod by WP-HIST-3)
- sandbox: go toolchain absent on host

## BLOCKERS & ESCALATIONS
- [OPEN] `go` toolchain is not installed on this host, so `go test -race ./internal/upstox/historical/...` could not be executed here (also requires `golang.org/x/time/rate` in `api/go.mod` via WP-HIST-3) | needs: Go 1.23.6 toolchain + WP-HIST-3 `api/go.mod` update
