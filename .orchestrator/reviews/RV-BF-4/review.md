# Code Review (Re-review: WP-BF-4 repair 1)

## 1. Executive Summary & Change Stack Digest
- **New Features:** `api/internal/httpx/candles.go` (`GET /api/v1/candles/{symbol}`), `api/cmd/backfill/main.go` (synchronous backfill CLI), `Makefile` (`backfill` target).
- **API Contract:** `api/internal/httpx/router.go` adds `WithBackfill(...)` option while preserving `NewRouter(logger, checker, opts...)` backwards compatibility.
- **Infra & Config:** `api/cmd/api/main.go` wires `backfill.Scheduler` startup, shutdown ordering, and `httpx.WithBackfill` with an untyped `nil` `backfill.Service` when `backfillSvc == nil` (P1 typed-nil defect fixed).
- **Tests:** `api/internal/httpx/candles_test.go` adds 6 unit tests covering cached reads, `backfill_pending` + `progress`, 400/404/503 responses, and `EnsureFresh` failure degradation.
_Reviewed: 6 files across 4 stacks (re-verified `api/cmd/api/main.go:195-199`). Skipped: none (note: `go` toolchain is absent on this host, so `go test -race` was not executed)._

## 2. Reviewer's Guide

### Blast-Radius & File Risk Table
| File | Change Stack | Blast Radius / Affected Callers | Risk Level |
|---|---|---|---|
| `api/cmd/api/main.go` | Infra & Config | `var bfService backfill.Service` assigned only when `backfillSvc != nil`; `httpx.WithBackfill` receives untyped `nil` when Upstox is disabled | Low |
| `api/internal/httpx/candles.go` | API Contract | `CandlesHandler` called by `GET /api/v1/candles/{symbol}`; assumes `backfillSvc != nil` implies non-nil concrete receiver | Medium |
| `api/internal/httpx/router.go` | API Contract | `NewRouter` called by `cmd/api/main.go`, `httpx_test.go`, `upstox_test.go`, `candles_test.go`; backwards-compatible | Low |
| `api/cmd/backfill/main.go` | Core Business Logic | Standalone CLI calling `metadata.Store.GetStockBySymbol` and `backfill.Scheduler.{Plan,Run}` | Low |
| `Makefile` | Infra & Config | `backfill` target mirrors `ca-recompute`/`ca-detect` `MAKECMDGOALS` forwarding | Low |
| `api/internal/httpx/candles_test.go` | Tests | Unit tests using `context.Background()` (Go 1.23.6 compatible) | Low |

### AST Metrics Table
| Function | Length | Cognitive Complexity | Working Memory | Quality Score | Verdict |
|---|---|---|---|---|---|
| `CandlesHandler` | ~96 | ~27 | ~8 | ~20% | Refactor |
| `main` (`cmd/backfill`) | ~175 | ~24 | ~9 | ~15% | Watch |
| `parseCandleTimeParam` | ~15 | ~3 | ~3 | ~100% | OK |
| `parsePriority` | ~11 | ~1 | ~1 | ~100% | OK |
| `WithBackfill` | ~11 | ~0 | ~3 | ~100% | OK |
(`~` prefix = hand-estimated; `gocognit` and `go` toolchain are absent on host.)

## 3. Merge Gate
> **APPROVED WITH SUGGESTIONS** (0 Critical, 0 High, 1 Medium)

## 4. Findings

### 1. Medium — `CandlesHandler` exceeds cognitive complexity and length budgets
`[api/internal/httpx/candles.go | L67-103 | CandlesHandler | Maintainability / Complexity | Metrics]`

**Cause** `CandlesHandler` inlines query parsing (`tf`, `from`, `to`, `from.After(to)`), stock lookup, candle read, and backfill triggering in one ~96-line handler (~27 cognitive complexity, ~20% Quality Score). **Consequence** Query-validation branches obscure the core read-and-backfill flow. **Blast Radius** Local to `api/internal/httpx/candles.go`. **Fix** Extract `parseCandleTimeRange(r *http.Request) (time.Time, time.Time, string, string, any)` to reduce `CandlesHandler` length to ~64 lines and cognitive complexity to ~19 (and keep validation behavior identical).

```suggestion
		from, to, errCode, errMsg, errDetails := parseCandleTimeRange(r)
		if errCode != "" {
			WriteError(w, r, http.StatusBadRequest, errCode, errMsg, errDetails)
			return
		}
```

**Verify:** `cd api && go test -race ./internal/httpx/...`
