# STATE LOG: cli-http-engineer
<!-- Writer: cli-http-engineer only. Readers: all agents + Orchestrator. Keep terse: tags, paths, tables. Content inside HTML comments is ignored by the linter. -->

## IDENTITY & ROLE
- agent_id: cli-http-engineer
- skill: pessimistic-minimalist-backend
- work_package: WP-BF-4 (repair 1)
- write_scope: api/internal/httpx/**, api/cmd/backfill/**, api/cmd/api/main.go, Makefile, .orchestrator/logs/cli-http-engineer.state.md
- upstream: backfill-engineer (WP-BF-2), reviewer-2 (RV-BF-2)
- downstream: reviewer-2 (RV-BF-4)

## GOAL & ACCEPTANCE CRITERIA
- goal: Implement `GET /api/v1/candles/{symbol}` in `api/internal/httpx`, CLI `api/cmd/backfill/main.go`, `Makefile` `backfill` target, and wire `backfill.Scheduler` into `api/cmd/api/main.go`; fix RV-BF-4 P1 typed-nil `backfill.Service` finding.
- accept: `GET /api/v1/candles/{symbol}?tf=...&from=...&to=...` looks up stock via metadata store, returns cached candles immediately via `CandleStore.Range`, calls `backfill.Service.EnsureFresh` (with `historical.P1UI`) when needed, and returns JSON `{ "candles": [...], "backfill_pending": bool, "progress": { "bars_fetched": ..., "bars_expected": ... } }` (returns `400` on invalid `tf`/`from`/`to` or `404` on unknown symbol; keeps `NewRouter(logger, checker, opts...)` backwards-compatible via `WithBackfill(...)`)
- accept: `api/cmd/backfill/main.go` accepts `--symbol`, `--tf`, `--from` (and optional `--to`, `--priority`), resolves stock via `metadata.Store`, runs `backfill.Plan` + `backfill.Run` synchronously, and logs summary
- accept: `Makefile` adds `.PHONY` `backfill` target supporting `make backfill --symbol=TCS --tf=5m --from=2024-01-01` (matching `ca-recompute`/`ca-detect` style)
- accept: `api/cmd/api/main.go` wires `backfill.NewSQLPlanner`, `backfill.NewJobRepository`, `backfill.NewScheduler` (started with `appCtx` and closed cleanly on shutdown) and passes `WithBackfill(...)` to `httpx.NewRouter`
- accept: `api/cmd/api/main.go` passes an untyped `nil` `backfill.Service` to `httpx.WithBackfill` when `backfillSvc == nil` (no typed-nil `*backfill.Scheduler` interface value)
- accept: Static check confirms `backfillSvc` is only assigned to `backfill.Service` when non-nil
- accept: Go 1.23.6 compatibility (use `context.Background()` in tests, never `t.Context()`)
- accept: Unit tests in `api/internal/httpx/candles_test.go` covering cached response, `backfill_pending: true` + `progress`, invalid `tf`, and unknown symbol

## CURRENT_STATE
- status: VERIFYING
- step: WP-BF-4 (repair 1) — RV-BF-4 P1 typed-nil fix applied and statically verified; awaiting go test -race on host with Go 1.23.6
- heartbeat: 2026-11-27T15:46:30Z

## IMPLEMENTATION_LEDGER
- DECISION: Read upstream logs (backfill-engineer.state.md, reviewer-2.state.md) and frozen contract (.orchestrator/contracts/backfill.md v1); RV-BF-2 PASS confirmed.
- DECISION: Define minimal `StockLookup` interface in `api/internal/httpx` (satisfied by `*metadata.Store`) so handler stays decoupled and testable.
- DECISION: Return cached candles with `backfill_pending: false` if `tf == 1s` (`ErrNotBackfillable`) or if `EnsureFresh` fails (with `slog.Warn`), so transient backfill errors never break cached chart reads.
- DECISION: Close `backfillSvc.Close()` before `historicalClient.Close()` and `tokenSource.Close()` in `api/cmd/api/main.go` shutdown to prevent in-flight worker fetches hitting closed clients.
- DECISION: Fix RV-BF-4 P1 by declaring `var bfService backfill.Service` and assigning `bfService = backfillSvc` only when `backfillSvc != nil`, preventing boxed typed-nil `(*backfill.Scheduler)(nil)` in `httpx.WithBackfill`.
- FILE: api/internal/httpx/candles.go (created)
- FILE: api/internal/httpx/candles_test.go (created)
- FILE: api/internal/httpx/router.go (modified)
- FILE: api/cmd/backfill/main.go (created)
- FILE: api/cmd/api/main.go (modified)
- FILE: Makefile (modified)
- EXPORT: DefaultCandlesPath, StockLookup, CandleProgress, CandlesResponse, CandlesHandler -> api/internal/httpx/candles.go (contract backfill v1)
- EXPORT: WithBackfill -> api/internal/httpx/router.go (contract backfill v1)
- VERIFIED: `GET /api/v1/candles/{symbol}?tf=...&from=...&to=...` implemented in `api/internal/httpx/candles.go` + `router.go` (`WithBackfill`, `StockLookup`, `CandleStore.Range`, `EnsureFresh` with `historical.P1UI`, JSON `{candles, backfill_pending, progress}`, 400/404 handling)
- VERIFIED: `api/cmd/backfill/main.go` accepts `--symbol`, `--tf`, `--from`, `--to`, `--priority`, resolves stock via `metadata.Store.GetStockBySymbol`, runs `backfill.Plan` + `backfill.Run` synchronously, and logs structured summary
- VERIFIED: `Makefile` adds `.PHONY` `backfill` target and `BACKFILL_ARGS` forwarding matching `ca-recompute`/`ca-detect` style
- VERIFIED: `api/cmd/api/main.go` wires `backfill.NewSQLPlanner`, `backfill.NewJobRepository`, `backfill.NewScheduler`, starts with `appCtx`, closes cleanly before `historicalClient.Close()`, and passes `httpx.WithBackfill(...)`
- VERIFIED: `api/cmd/api/main.go` passes untyped `nil` `backfill.Service` (`var bfService backfill.Service`) to `httpx.WithBackfill` when `backfillSvc == nil` -> `python3` static check exit 0 (`STATIC_CHECK_OK`)
- VERIFIED: Static check confirms `backfillSvc` is only assigned to `bfService` (`backfill.Service`) inside `if backfillSvc != nil` and never passed directly to `httpx.WithBackfill` -> `python3` static check exit 0 (`STATIC_CHECK_OK`)
- VERIFIED: Go 1.23.6 compatibility static check (0 `t.Context()`, balanced delimiters across all 5 Go files) -> python3 exit 0
- VERIFIED: Unit tests in `api/internal/httpx/candles_test.go` covering cached response, `backfill_pending: true` + `progress`, invalid `tf`/range, unknown symbol, graceful degradation, and 503 unconfigured

## ENVIRONMENT_SNAPSHOT (ENV)
- dep: go@1.23.6 (declared in api/go.mod; go binary absent on host)
- dep: github.com/go-chi/chi/v5@v5.1.0
- dep: github.com/jackc/pgx/v5@v5.7.1
- dep: github.com/strategy-street/api/internal/backfill
- dep: github.com/strategy-street/api/internal/store/candles
- dep: github.com/strategy-street/api/internal/store/metadata
- dep: github.com/strategy-street/api/internal/upstox/historical
- sandbox: go toolchain absent on host

## BLOCKERS & ESCALATIONS
- [OPEN] `go` toolchain is absent on this host; `go test -race ./...` could not be executed locally and must be run on a host/CI with Go 1.23.6.
