# Code Review

## 1. Executive Summary & Change Stack Digest
- **Bug Fixes:** `api/internal/upstox/historical/client.go` (repair 1) adds `ctx context.Context` as the first parameter of `RESTClient.recordOutcome` (L324) and passes `ctx` at all 10 call sites in `RESTClient.executeWindow` (L188, L196, L200, L208, L212, L218, L223, L229, L245, L250), resolving the prior `undefined: ctx` compile failure.
- **New Features (prior pass, unchanged):** `api/internal/upstox/historical` (`types.go`, `window.go`, `normalize.go`, `metrics.go`, `scheduler.go`, `client.go`) implementing the Upstox v2 historical/intraday candle REST client, 2 RPS `rate.Limiter` integration, 3-deque priority scheduler with 60s P3 starvation guard, IST window splitting, candle normalization/deduplication, and Prometheus/slog telemetry.
- **Tests (prior pass, unchanged):** `api/internal/upstox/historical/historical_test.go`.
_Reviewed: 7 files across 3 stacks (re-review of `client.go` repair 1). Skipped: none. Note: `go` toolchain is not installed on this host, so this is a static 5-pass verification; `go test -race` remains unrun._

## 2. Reviewer's Guide

### Blast-Radius & File Risk Table
| File | Change Stack | Blast Radius / Affected Callers | Risk Level |
|---|---|---|---|
| `api/internal/upstox/historical/client.go` | Core Business Logic | `RESTClient.executeWindow` -> all 10 `c.recordOutcome(ctx, ...)` call sites match `recordOutcome(ctx context.Context, ...)` at L324 | Low |
| `api/internal/upstox/historical/scheduler.go` | Core Business Logic | `priorityScheduler` (`enqueueAndWait`, `worker`, `close`) -> internal to `RESTClient` | Low |
| `api/internal/upstox/historical/window.go` | Core Business Logic | `mapTimeframe`, `splitWindows` -> uses `candles.LocationIST` and `candles.Timeframe*` | Low |
| `api/internal/upstox/historical/normalize.go` | Core Business Logic | `decodeCandles`, `normalizeCandles` -> uses `candles.NewCandleFromFloats` | Low |
| `api/internal/upstox/historical/metrics.go` | Core Business Logic | `Metrics`, `PrometheusText` -> exported for `/metrics` wiring in WP-HIST-3 | Low |
| `api/internal/upstox/historical/types.go` | API Contract | Exported contract types/errors (`Client`, `Priority`, `Config`, `TokenProvider`) | Low |
| `api/internal/upstox/historical/historical_test.go` | Tests | Unit and `httptest` suite for `historical` package | Low |

### AST Metrics Table
| Function | Length | Cognitive Complexity | Working Memory | Quality Score | Verdict |
|---|---|---|---|---|---|
| `RESTClient.recordOutcome` | ~19 | ~2 | ~6 | ~100% | OK |
| `RESTClient.executeWindow` | ~72 | ~15 | ~8 | ~55% | OK (unchanged in repair 1) |
| `RESTClient.NewClient` | ~57 | ~11 | ~7 | ~75% | OK |
| `RESTClient.doHTTP` | ~40 | ~8 | ~6 | ~95% | OK |
| `priorityScheduler.enqueueAndWait` | ~28 | ~4 | ~5 | ~100% | OK |
| `priorityScheduler.worker` | ~24 | ~4 | ~4 | ~100% | OK |
| `splitWindows` | ~42 | ~8 | ~7 | ~93% | OK |
| `decodeCandles` | ~54 | ~12 | ~6 | ~75% | OK |
| `normalizeCandles` | ~22 | ~5 | ~4 | ~100% | OK |

_Note: All metrics are hand-estimated (`~`) because `gocognit` / `go` tooling is absent on this host._

## 3. Merge Gate
> **CLEAN PASS**

## 4. Findings
No findings above the confidence threshold.

## 5. Contract & Security Checklist (Static Verification)
- **Repair 1 (`recordOutcome` `ctx` propagation):** Pass (`client.go:324` declares `ctx context.Context` as first parameter; `WarnContext(ctx, ...)` at L339 and `InfoContext(ctx, ...)` at L342 have `ctx` in scope; all 10 call sites in `executeWindow` at L188, L196, L200, L208, L212, L218, L223, L229, L245, L250 pass `ctx`).
- **Go 1.23.6 Compatibility:** Pass (`context.Background()` used in tests; zero `t.Context()` or Go 1.24+ APIs).
- **3-Deque Priority & >60s Starvation Guard:** Pass (`P1UI` > `P2PaperWarmup` > `P3Background` FIFO slices; `popLocked` promotes `P3Background` head when `now.Sub(p3[0].enqueuedAt) >= s.starvationAfter`).
- **Rate Limiter Per Attempt:** Pass (`c.limiter.Wait(ctx)` invoked at the start of every attempt in `executeWindow`).
- **401 / 429 / 5xx / Context Cancellation:** Pass (401 -> `ErrUnauthorized` in 1 attempt; 429 -> 3 attempts with equal-jitter exponential backoff capped at 30s -> `ErrRateLimited`; 5xx -> 3 attempts -> `ErrUpstream`; `ctx.Err()` checked across queue select, limiter wait, HTTP request, and backoff timer).
- **IST Window Splitting & Intraday Routing:** Pass (inclusive IST day spans matching contract; `1m` today-only windows and trailing today segments route to `/v2/historical-candle/intraday/...`).
- **Normalization & Duplicate Counting:** Pass (`[ts,o,h,l,c,v,oi]` -> UTC `BucketTime`, `candles.NewCandleFromFloats`, oldest-first `sort.SliceStable`, keep-last deduplication incrementing `Metrics.DuplicateBarsTotal`).
- **Metrics & No Token Logging:** Pass (`upstox_requests_total`, `upstox_queue_depth`, `upstox_wait_duration_seconds`, `upstox_duplicate_bars_total` + `PrometheusText()`; bearer token only placed in `Authorization` header and never logged or included in errors).
