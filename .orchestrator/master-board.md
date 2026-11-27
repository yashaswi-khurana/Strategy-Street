# MASTER BOARD
<!-- owner: orchestrator. Workers read only. Status columns are mirrors of worker logs; logs are the truth for agent state. -->
- updated: 2026-11-27T15:32:00Z
- stale_after_minutes: 15

## OBJECTIVE
Milestone 1 / SS-008: Implement Upstox Historical REST Client + 2 RPS Token Bucket + 3-Deque Priority Queue (`api/internal/upstox/historical`), wire single global limiter/client in `api/cmd/api/main.go`, and author `docs/adr/0008-rate-limit-budget.md`.

## REQUIREMENTS
| id | requirement | acceptance | covered_by | status |
|---|---|---|---|---|
| R1 | Timeframe Mapping & Window Splitting | Static table unit-tested; 6-month 1m fetch splits into >=6 calls | WP-HIST-1 | OPEN (`go test` unverified: no `go` on host) |
| R2 | Upstox REST & Candle Normalization | Normalizes `[ts,o,h,l,c,v,oi]` to oldest-first de-duplicated `[]candles.Candle` | WP-HIST-1 | OPEN (`go test` unverified: no `go` on host) |
| R3 | 2 RPS Limiter & 3-Deque Priority Queue | 10 concurrent >=4s & <=2 req/s; P1 > P3; >60s starvation guard; `-race` | WP-HIST-1 | OPEN (`go test -race` unverified: no `go` on host) |
| R4 | Retry Policy, Errors & Cancellation | 429 retries 3x -> `ErrRateLimited`; 401 -> `ErrUnauthorized` (1x); cancel <100ms | WP-HIST-1 | OPEN (`go test` unverified: no `go` on host) |
| R5 | Metrics, Logs & `main.go` Wiring | `upstox_requests_total`, queue depth, wait duration, slog; single limiter+client in `main.go` | WP-HIST-1, WP-HIST-3 | OPEN (`go mod tidy` / `go build` unverified: no `go` on host) |
| R6 | ADR 0008 Rate Limit Budget | `docs/adr/0008-rate-limit-budget.md` with nightly 2 RPS fetch math | WP-HIST-2 | VERIFIED |

## CONSTRAINTS
| rule | source | effect on plan |
|---|---|---|
| Single REST Gateway | SS-008 Scope | No other package calls `net/http` for Upstox historical REST |
| No DB Writes | SS-008 Scope | Returns `[]candles.Candle`; DB persistence is SS-009 |
| No Sleep Rate Limiting | SS-008 AI Prompt | Must use `golang.org/x/time/rate.Limiter` |
| Go 1.23.6 Compatibility | `api/go.mod` | No Go 1.24+ APIs (e.g. `t.Context()`); use `context.Background()` |

## CAPABILITY MATRIX
| WP | needed capability | assigned skill/agent | fit (OK / ADHOC / GAP) | reason if generic over specialist |
|---|---|---|---|---|
| WP-HIST-0 | Contract Freeze | orchestrator | OK | Orchestrator-owned contract |
| WP-HIST-1 | Go Historical Client, Limiter & Queue | `self` + `pessimistic-minimalist-backend` | OK | Top Go/concurrency backend skill |
| WP-HIST-2 | ADR 0008 | `self` + `project-manager` | OK | Architecture/ADR skill |
| WP-HIST-3 | `go.mod` & `main.go` Wiring | `self` + `pessimistic-minimalist-backend` | OK | Top Go backend skill |
| RV-HIST-1..3 | Independent Review | `self` + `precision-code-reviewer` | OK | Top code/security review skill |

## WAVES AND WORK PACKAGES
| wave | WP | agent-id | depends_on | write_scope | state (mirror) | synced |
|---|---|---|---|---|---|---|
| 0 | WP-HIST-0 | orchestrator | none | `.orchestrator/contracts/upstox-historical.md` | COMPLETED | yes |
| 1 | WP-HIST-1 | hist-engineer | WP-HIST-0 | `api/internal/upstox/historical/**` | BLOCKED (no `go` binary on host) | yes |
| 1 | WP-HIST-2 | docs-engineer | WP-HIST-0 | `docs/adr/0008-rate-limit-budget.md` | COMPLETED | yes |
| 2 | RV-HIST-1 | reviewer-1 | WP-HIST-1 | `.orchestrator/reviews/RV-HIST-1/**` | COMPLETED (PASS after repair 1) | yes |
| 2 | RV-HIST-2 | reviewer-2 | WP-HIST-2 | `.orchestrator/reviews/RV-HIST-2/**` | COMPLETED (PASS) | yes |
| 3 | WP-HIST-3 | wiring-engineer | WP-HIST-1, RV-HIST-1 | `api/go.mod`, `api/cmd/api/main.go` | BLOCKED (no `go` binary on host) | yes |
| 4 | RV-HIST-3 | reviewer-1 | WP-HIST-3 | `.orchestrator/reviews/RV-HIST-3/**` | COMPLETED (PASS) | yes |
| 5 | WP-HIST-4 | orchestrator | RV-HIST-1, RV-HIST-2, RV-HIST-3 | `.orchestrator/master-board.md` | PARTIAL (awaiting `go test -race`) | yes |

## CONTRACTS
| name | version | path | status (DRAFT / FROZEN) |
|---|---|---|---|
| upstox-auth | 1 | `.orchestrator/contracts/upstox-auth.md` | FROZEN |
| upstox-historical | 1 | `.orchestrator/contracts/upstox-historical.md` | FROZEN |

## RESOURCE REGISTRY
| resource (port, db, env key) | value or name | owner |
|---|---|---|
| Go Package | `api/internal/upstox/historical` | hist-engineer |
| Global Limiter | `rate.NewLimiter(rate.Limit(2), 1)` in `api/cmd/api/main.go` | wiring-engineer |

## DIRECTIVES
| id | target agent | directive (HALT / RESUME / CHANGE) | detail | issued |
|---|---|---|---|---|
| DIR-06 | hist-engineer | CHANGE | RV-HIST-1 repair 1: add `ctx context.Context` to `recordOutcome` and update all 10 call sites in `client.go` | 2026-11-27T15:26:25Z |

## ARBITRATION LOG
<!-- append-only -->
- 2026-11-27T15:26:25Z A2 | conflict: `recordOutcome` in `WP-HIST-1` omitted `ctx` param | evidence: `RV-HIST-1` P0 finding at `client.go:324-343` | decision: add `ctx context.Context` to `recordOutcome` and update all 10 call sites | why: `WarnContext`/`InfoContext` require `ctx` in scope | directives: DIR-06
