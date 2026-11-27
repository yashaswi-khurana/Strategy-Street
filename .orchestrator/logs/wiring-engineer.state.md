# STATE LOG: wiring-engineer
<!-- Writer: wiring-engineer only. Readers: all agents + Orchestrator. Keep terse: tags, paths, tables. Content inside HTML comments is ignored by the linter. -->

## IDENTITY & ROLE
- agent_id: wiring-engineer
- skill: pessimistic-minimalist-backend
- work_package: WP-HIST-3
- write_scope: api/go.mod, api/cmd/api/main.go, .orchestrator/logs/wiring-engineer.state.md
- upstream: hist-engineer (WP-HIST-1), reviewer-1 (RV-HIST-1)
- downstream: reviewer-1 (RV-HIST-3), orchestrator (WP-HIST-4)

## GOAL & ACCEPTANCE CRITERIA
- goal: Add `golang.org/x/time` to `api/go.mod` and wire the single process-wide `rate.NewLimiter(rate.Limit(2), 1)` and single `historical.RESTClient` into `api/cmd/api/main.go` with clean shutdown.
- accept: `api/go.mod` requires `golang.org/x/time` (e.g. `golang.org/x/time v0.8.0`)
- accept: `api/cmd/api/main.go` creates exactly one `rate.NewLimiter(rate.Limit(2), 1)` and one `historical.NewClient(historical.Config{Limiter: ..., Tokens: tokenSource, Logger: logger})` when `tokenSource != nil` (Upstox enabled), and calls `historicalClient.Close()` during shutdown
- accept: No other file in `api/` creates a `historical.RESTClient` or `rate.Limiter` for Upstox REST

## CURRENT_STATE
- status: BLOCKED
- step: Static verification complete; blocked on missing go toolchain for `go mod tidy` and `go build`
- heartbeat: 2026-11-27T15:29:45Z

## IMPLEMENTATION_LEDGER
- DECISION: Record planning, self-critique, and hardening passes in this state log (only .orchestrator/logs/wiring-engineer.state.md, api/go.mod, and api/cmd/api/main.go are in write_scope).
- DECISION: Pin `golang.org/x/time v0.8.0` in `api/go.mod` direct `require` block (pure stdlib package matching existing `golang.org/x/*` v0.8/v0.18/v0.25/v0.27 era).
- DECISION: Initialize `historicalClient` inside `if cfg.UpstoxEnabled()` guarded by `if tokenSource != nil` BEFORE `tokenSource.Start(appCtx)` and `startUpstoxStaleScheduler`, so `historical.NewClient` failure exits cleanly without leaking background goroutines.
- DECISION: Extract `closeUpstox` closure in `main.go` to close `historicalClient` (logging any error via `logger.Warn`, never swallowing it) before `tokenSource.Close()` on both `serverErr` and `shutdownSig` paths.
- FILE: api/go.mod (updated - added `golang.org/x/time v0.8.0` to direct require block)
- FILE: api/cmd/api/main.go (updated - wired single `rate.NewLimiter(rate.Limit(2), 1)` and `historical.NewClient` when `tokenSource != nil`, plus `historicalClient.Close()` in `closeUpstox`)
- FILE: .orchestrator/logs/wiring-engineer.state.md (created/updated)
- VERIFIED: python3 static check on api/go.mod -> `golang.org/x/time v0.8.0` present in direct require block (STATIC_CHECKS_OK)
- VERIFIED: python3 static check on api/cmd/api/main.go -> exactly 1 `rate.NewLimiter(rate.Limit(2), 1)`, 1 `historical.NewClient(...)` guarded by `tokenSource != nil`, `historicalClient.Close()` called in `closeUpstox()` on both `serverErr` and `shutdownSig` paths, balanced braces/parens (STATIC_CHECKS_OK)
- VERIFIED: python3 static scan across all non-test `.go` files in `api/` -> no other file creates `historical.RESTClient`, `historical.NewClient`, or `rate.NewLimiter` (STATIC_CHECKS_OK)

## ENVIRONMENT_SNAPSHOT (ENV)
- dep: go@1.23.6
- dep: golang.org/x/time@v0.8.0
- sandbox: go toolchain absent on host

## BLOCKERS & ESCALATIONS
- [OPEN] `go` toolchain is not installed on this host, so `go mod tidy` (to update `api/go.sum`) and `go build ./...` could not be executed | needs: Go 1.23.6 toolchain
