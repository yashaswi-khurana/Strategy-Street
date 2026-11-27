# Code Review

## 1. Executive Summary & Change Stack Digest
- **New Features:** Added optional Upstox OAuth2 and encryption settings (`LoadFromEnv`, `UpstoxEnabled`) in `api/internal/config/config.go`; added `GET /api/v1/admin/upstox/login`, `GET /api/v1/admin/upstox/callback`, and `RequireUpstoxToken` middleware in `api/internal/httpx/upstox.go`; added non-fatal `Upstox` status reporting in `api/internal/httpx/health.go`; added daily 03:15 IST stale-marker scheduler in `api/cmd/api/scheduler.go` and wired lifecycle/shutdown in `api/cmd/api/main.go`.
- **Refactoring:** Added variadic `RouterOption` / `WithUpstox` to `httpx.NewRouter` in `api/internal/httpx/router.go` and `ReadyzHandlerWithUpstox` in `api/internal/httpx/health.go` while preserving existing signatures.
- **Tests:** Added unit tests in `api/internal/config/config_test.go`, `api/internal/httpx/upstox_test.go`, and `api/cmd/api/scheduler_test.go` using `context.Background()` (Go 1.23.6 compatible).
_Reviewed: 9 files across 4 stacks (`api/internal/config/**`, `api/internal/httpx/**`, `api/cmd/api/**`). Skipped: none (note: `go` toolchain is absent on host, so audit is static)._

## 2. Reviewer's Guide

### Blast-Radius & File Risk Table
| File | Change Stack | Blast Radius / Affected Callers | Risk Level |
|---|---|---|---|
| `api/internal/httpx/upstox.go` | API Contract | `router.go:63-70` registers login/callback; `RequireUpstoxToken` ready for protected routes | Medium |
| `api/internal/httpx/router.go` | API Contract | `NewRouter(logger, checker, opts...)` -> `main.go:155`, `httpx_test.go` (4 callers), `upstox_test.go` (3 callers); 2-arg signature preserved | Low |
| `api/internal/httpx/health.go` | API Contract | `ReadyzHandler` -> `ReadyzHandlerWithUpstox(checker, nil)`; `ReadyResponse.Upstox` uses `omitempty`, non-fatal on `expired`/`missing` | Low |
| `api/internal/config/config.go` | Infra & Config | `Load()` -> `LoadFromEnv()`; Upstox vars optional unless `UpstoxEnabled()` is checked | Low |
| `api/cmd/api/scheduler.go` | Core Business Logic | `main.go:142` (`startUpstoxStaleScheduler`); `Asia/Kolkata` with IST `FixedZone` fallback, `timer.Stop()` on `ctx.Done()` | Low |
| `api/cmd/api/main.go` | Infra & Config | Wires `PGStore`, `Client`, `TokenSource.Start`, `startUpstoxStaleScheduler`, `WithUpstox`, and ordered shutdown | Low |

### AST Metrics Table
| Function | Length | Cognitive Complexity | Working Memory | Quality Score | Verdict |
|---|---|---|---|---|---|
| `UpstoxEnabled` | ~7 | ~1 | ~1 | ~99% | OK |
| `UpstoxLoginHandler` | ~9 | ~2 | ~2 | ~99% | OK |
| `UpstoxCallbackHandler` | ~46 | ~15 | ~6 | ~74% | Watch |
| `RequireUpstoxToken` | ~24 | ~5 | ~4 | ~99% | OK |
| `buildConnectedRedirectURL` | ~14 | ~2 | ~3 | ~99% | OK |
| `ReadyzHandlerWithUpstox` | ~44 | ~7 | ~6 | ~91% | OK |
| `NewRouter` | ~33 | ~3 | ~3 | ~99% | OK |
| `nextDailyISTRun` | ~10 | ~2 | ~3 | ~99% | OK |
| `runUpstoxStaleTrigger` | ~23 | ~3 | ~4 | ~99% | OK |
| `startUpstoxStaleScheduler` | ~25 | ~7 | ~5 | ~99% | OK |

## 3. Merge Gate
> **CLEAN PASS** (0 Critical, 0 High, 0 Medium, 0 Nit — static audit; runtime `go test -race ./...` and `go vet ./...` pending Go toolchain)

## 4. Findings
No findings above the confidence threshold.
