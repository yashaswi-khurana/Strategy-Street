# MASTER BOARD
<!-- owner: orchestrator. Workers read only. Status columns are mirrors of worker logs; logs are the truth for agent state. -->
- updated: 2026-11-27T15:48:00Z
- stale_after_minutes: 15

## OBJECTIVE
Milestone 1 / SS-009: Implement Gap Detection & Smart Backfill Worker (`db/migrations/0008_backfill_jobs.*.sql`, `api/internal/backfill/**`, `GET /api/v1/candles/{symbol}`, `api/cmd/backfill`, `Makefile`, `docs/adr/0009-backfill-scope.md`).

## REQUIREMENTS
| id | requirement | acceptance | covered_by | status |
|---|---|---|---|---|
| R1 | Migration 0008 `backfill_jobs` | `0008_backfill_jobs.up.sql` creates table + claim/dedupe indexes; `down.sql` rolls back | WP-BF-1 | VERIFIED (static; live `psql` not running) |
| R2 | SQL Gap Detection `Plan()` | `generate_series EXCEPT`; skips weekends/holidays; coalesces <=2 req/mo; `1s` -> `ErrNotBackfillable` | WP-BF-2 | OPEN (`go test` unverified: no `go` on host) |
| R3 | Durable Scheduler, Dedupe, Resume & Events | `FOR UPDATE SKIP LOCKED`, 2 workers, dedupe, restart/resume, progress events | WP-BF-2 | OPEN (`go test -race` unverified: no `go` on host) |
| R4 | Circuit Breaker & Metrics | 5 consecutive errors -> 60s pause; `backfill_jobs_total{status}`, gaps filled, bars written | WP-BF-2 | OPEN (`go test -race` unverified: no `go` on host) |
| R5 | HTTP Endpoint, CLI & `Makefile` | `GET /api/v1/candles/{symbol}`, `cmd/backfill`, `make backfill`, `main.go` wiring | WP-BF-4 | OPEN (`go test -race` unverified: no `go` on host) |
| R6 | ADR 0009 Backfill Scope | `docs/adr/0009-backfill-scope.md` documents 1s live-only, `candles_1m` target, depth | WP-BF-3 | VERIFIED |

## CONSTRAINTS
| rule | source | effect on plan |
|---|---|---|
| No Direct Upstox HTTP | SS-009 Scope | All vendor fetches go through SS-008 `historical.Client` |
| SQL-Side Gap Query | SS-009 Architecture | `Plan` uses SQL `generate_series EXCEPT`, not Go-side diffing |
| 1s Live-Only | SS-009 Architecture | `tf=1s` returns `ErrNotBackfillable` and creates no job |
| Go 1.23.6 Compatibility | `api/go.mod` | No Go 1.24+ APIs (e.g. `t.Context()`); use `context.Background()` |

## CAPABILITY MATRIX
| WP | needed capability | assigned skill/agent | fit (OK / ADHOC / GAP) | reason if generic over specialist |
|---|---|---|---|---|
| WP-BF-0 | Contract Freeze | orchestrator | OK | Orchestrator-owned contract |
| WP-BF-1 | Migration 0008 | `self` + `pessimistic-minimalist-backend` | OK | Top DB/backend skill |
| WP-BF-2 | `internal/backfill` | `self` + `pessimistic-minimalist-backend` | OK | Top Go/SQL/concurrency skill |
| WP-BF-3 | ADR 0009 | `self` + `project-manager` | OK | Architecture/ADR skill |
| WP-BF-4 | HTTP, CLI, `main.go`, `Makefile` | `self` + `pessimistic-minimalist-backend` | OK | Top Go backend skill |
| RV-BF-1..4 | Independent Review | `self` + `precision-code-reviewer` | OK | Top code/security review skill |

## WAVES AND WORK PACKAGES
| wave | WP | agent-id | depends_on | write_scope | state (mirror) | synced |
|---|---|---|---|---|---|---|
| 0 | WP-BF-0 | orchestrator | none | `.orchestrator/contracts/backfill.md` | COMPLETED | yes |
| 1 | WP-BF-1 | db-engineer | WP-BF-0 | `db/migrations/0008_backfill_jobs.up.sql`, `db/migrations/0008_backfill_jobs.down.sql` | COMPLETED | yes |
| 1 | WP-BF-2 | backfill-engineer | WP-BF-0 | `api/internal/backfill/**` | VERIFYING (no `go` binary on host) | yes |
| 1 | WP-BF-3 | docs-engineer | WP-BF-0 | `docs/adr/0009-backfill-scope.md` | COMPLETED | yes |
| 2 | RV-BF-1 | reviewer-1 | WP-BF-1 | `.orchestrator/reviews/RV-BF-1/**` | COMPLETED (PASS) | yes |
| 2 | RV-BF-2 | reviewer-2 | WP-BF-2 | `.orchestrator/reviews/RV-BF-2/**` | COMPLETED (PASS) | yes |
| 2 | RV-BF-3 | reviewer-3 | WP-BF-3 | `.orchestrator/reviews/RV-BF-3/**` | COMPLETED (PASS) | yes |
| 3 | WP-BF-4 | cli-http-engineer | WP-BF-2, RV-BF-2 | `api/internal/httpx/**`, `api/cmd/backfill/**`, `api/cmd/api/main.go`, `Makefile` | VERIFYING (no `go` binary on host) | yes |
| 4 | RV-BF-4 | reviewer-2 | WP-BF-4 | `.orchestrator/reviews/RV-BF-4/**` | COMPLETED (PASS after repair 1) | yes |
| 5 | WP-BF-5 | orchestrator | RV-BF-1, RV-BF-2, RV-BF-3, RV-BF-4 | `.orchestrator/master-board.md` | PARTIAL (awaiting `go test -race`) | yes |

## CONTRACTS
| name | version | path | status (DRAFT / FROZEN) |
|---|---|---|---|
| upstox-auth | 1 | `.orchestrator/contracts/upstox-auth.md` | FROZEN |
| upstox-historical | 1 | `.orchestrator/contracts/upstox-historical.md` | FROZEN |
| backfill | 1 | `.orchestrator/contracts/backfill.md` | FROZEN |

## RESOURCE REGISTRY
| resource (port, db, env key) | value or name | owner |
|---|---|---|
| Table | `backfill_jobs` | db-engineer |
| Go Package | `api/internal/backfill` | backfill-engineer |
| Route | `GET /api/v1/candles/{symbol}` | cli-http-engineer |
| CLI & Make | `api/cmd/backfill`, `make backfill` | cli-http-engineer |

## DIRECTIVES
| id | target agent | directive (HALT / RESUME / CHANGE) | detail | issued |
|---|---|---|---|---|
| DIR-07 | cli-http-engineer | CHANGE | RV-BF-4 repair 1: pass untyped `nil` `backfill.Service` in `api/cmd/api/main.go` when `backfillSvc == nil` | 2026-11-27T15:45:30Z |

## ARBITRATION LOG
<!-- append-only -->
- 2026-11-27T15:45:30Z A3 | conflict: typed-nil `*backfill.Scheduler` passed to `httpx.WithBackfill` | evidence: `RV-BF-4` P1 finding at `api/cmd/api/main.go:195` | decision: use `var bfService backfill.Service` assigned only when `backfillSvc != nil` | why: avoids nil-pointer panic in `CandlesHandler` when Upstox is disabled | directives: DIR-07
