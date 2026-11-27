# MASTER BOARD
<!-- owner: orchestrator. Workers read only. Status columns are mirrors of worker logs; logs are the truth for agent state. -->
- updated: 2026-11-27T15:03:00Z
- stale_after_minutes: 15

## OBJECTIVE
Milestone 1 / SS-007: Implement Upstox OAuth2 Daily Token Lifecycle Service in `api/internal/upstox/auth`, `db/migrations/0007_upstox_tokens.*.sql`, `api/internal/httpx`, `api/internal/config`, `api/cmd/api`, `.env.example`, and `docs/adr/0007-token-storage.md`.

## REQUIREMENTS
| id | requirement | acceptance | covered_by | status |
|---|---|---|---|---|
| R1 | Migration 0007 `upstox_tokens` & `.env.example` | `0007_upstox_tokens.up.sql` creates single-account table; `down.sql` rolls back; `.env.example` has 4 env vars | WP-AUTH-1 | VERIFIED (static; live `psql` auth failed on host) |
| R2 | AES-256-GCM Encryption & Log Redaction | Round-trip + corruption tests pass; grep-based log test asserts no token substring logged | WP-AUTH-2 | OPEN (`go test` unverified: no `go` on host) |
| R3 | Upstox OAuth2 `URL()` & `Exchange()` | `URL()` builds dialog URL; `Exchange()` handles success/401/500/timeout; parses JWT `exp`; upsert keeps single row | WP-AUTH-2 | OPEN (`go test` unverified: no `go` on host) |
| R4 | Thread-safe `TokenSource` & `Status()` | `Token(ctx)` refreshes from DB, returns `ErrTokenExpired` when stale/expired; 100-goroutine `-race` test passes | WP-AUTH-2 | OPEN (`go test -race` unverified: no `go` on host) |
| R5 | Admin Endpoints, `RequireUpstoxToken`, `/readyz`, Config & Scheduler | 503 with `details.login_url`; bad code returns 400; `/readyz` non-fatal warning; 03:15 IST scheduler marks stale | WP-AUTH-3 | OPEN (`go test` unverified: no `go` on host) |
| R6 | ADR 0007 Token Storage | `docs/adr/0007-token-storage.md` documents storage, encryption, UTC/IST, and SS-034 operational flow | WP-AUTH-4 | VERIFIED |

## CONSTRAINTS
| rule | source | effect on plan |
|---|---|---|
| Single Account Only | SS-007 Scope | `upstox_tokens` enforces single row (`id = 1`); no multi-tenant broker accounts |
| No Market Data Calls | SS-007 Scope | Only OAuth2 token lifecycle; no market-data calls |
| Never Log Token | SS-007 Architecture | Plaintext token never logged; `Redact` helper + grep test required |
| UTC Storage / IST Display | SS-007 Architecture | DB stores UTC; scheduler runs at 03:15 IST; expiry derived from JWT `exp` |
| Ponytail Minimalism | `AGENTS.md` | Smallest complete change; no unrequested abstractions or dependencies |

## CAPABILITY MATRIX
| WP | needed capability | assigned skill/agent | fit (OK / ADHOC / GAP) | reason if generic over specialist |
|---|---|---|---|---|
| WP-AUTH-0 | Contract Freeze | orchestrator | OK | Orchestrator-owned contract |
| WP-AUTH-1 | Migration 0007 & `.env.example` | `self` + `pessimistic-minimalist-backend` | OK | Top backend/DB skill in index |
| WP-AUTH-2 | Go `internal/upstox/auth` | `self` + `pessimistic-minimalist-backend` | OK | Top Go/security/concurrency skill in index |
| WP-AUTH-3 | HTTP, Middleware, Readyz, Scheduler | `self` + `pessimistic-minimalist-backend` | OK | Top Go backend skill in index |
| WP-AUTH-4 | ADR 0007 | `self` + `project-manager` | OK | Architecture/ADR skill (top match was frontend-engineer on "decision,record" keyword only) |
| RV-AUTH-1..4 | Independent Review | `self` + `precision-code-reviewer` | OK | Top code/security review skill (`score=9.39`) |

## WAVES AND WORK PACKAGES
| wave | WP | agent-id | depends_on | write_scope | state (mirror) | synced |
|---|---|---|---|---|---|---|
| 0 | WP-AUTH-0 | orchestrator | none | `.orchestrator/contracts/upstox-auth.md` | COMPLETED | yes |
| 1 | WP-AUTH-1 | db-engineer | WP-AUTH-0 | `db/migrations/0007_upstox_tokens.up.sql`, `db/migrations/0007_upstox_tokens.down.sql`, `.env.example` | COMPLETED | yes |
| 1 | WP-AUTH-2 | auth-engineer | WP-AUTH-0 | `api/internal/upstox/auth/**` | BLOCKED (no `go` binary on host) | yes |
| 1 | WP-AUTH-4 | docs-engineer | WP-AUTH-0 | `docs/adr/0007-token-storage.md` | COMPLETED | yes |
| 2 | RV-AUTH-1 | reviewer-1 | WP-AUTH-1 | `.orchestrator/reviews/RV-AUTH-1/**` | COMPLETED (PASS) | yes |
| 2 | RV-AUTH-2 | reviewer-2 | WP-AUTH-2 | `.orchestrator/reviews/RV-AUTH-2/**` | COMPLETED (PASS after repair 1) | yes |
| 2 | RV-AUTH-4 | reviewer-1 | WP-AUTH-4 | `.orchestrator/reviews/RV-AUTH-4/**` | COMPLETED (PASS) | yes |
| 3 | WP-AUTH-3 | http-engineer | WP-AUTH-2, RV-AUTH-2 | `api/internal/config/**`, `api/internal/httpx/**`, `api/cmd/api/**` | BLOCKED (no `go` binary on host) | yes |
| 4 | RV-AUTH-3 | reviewer-2 | WP-AUTH-3 | `.orchestrator/reviews/RV-AUTH-3/**` | COMPLETED (PASS) | yes |
| 5 | WP-AUTH-5 | orchestrator | RV-AUTH-1, RV-AUTH-2, RV-AUTH-3, RV-AUTH-4 | `.orchestrator/master-board.md` | PARTIAL (awaiting `go test -race`) | yes |

## CONTRACTS
| name | version | path | status (DRAFT / FROZEN) |
|---|---|---|---|
| metadata-schema | 1 | `.orchestrator/contracts/metadata-schema.md` | FROZEN |
| candle-store | 1 | `.orchestrator/contracts/candle-store.md` | FROZEN |
| candle-aggregates | 1 | `.orchestrator/contracts/candle-aggregates.md` | FROZEN |
| session-filter | 1 | `.orchestrator/contracts/session-filter.md` | FROZEN |
| corporate-actions | 1 | `.orchestrator/contracts/corporate-actions.md` | FROZEN |
| upstox-auth | 1 | `.orchestrator/contracts/upstox-auth.md` | FROZEN |

## RESOURCE REGISTRY
| resource (port, db, env key) | value or name | owner |
|---|---|---|
| Table | `upstox_tokens` | db-engineer |
| Env Vars | `UPSTOX_CLIENT_ID`, `UPSTOX_CLIENT_SECRET`, `UPSTOX_REDIRECT_URI`, `TOKEN_ENC_KEY`, `UPSTOX_FRONTEND_SETTINGS_URL` | http-engineer / db-engineer |
| Routes | `GET /api/v1/admin/upstox/login`, `GET /api/v1/admin/upstox/callback` | http-engineer |
| Go Package | `api/internal/upstox/auth` | auth-engineer |

## DIRECTIVES
| id | target agent | directive (HALT / RESUME / CHANGE) | detail | issued |
|---|---|---|---|---|
| DIR-05 | auth-engineer | CHANGE | RV-AUTH-2 repair 1: replace Go 1.24 `t.Context()` with `context.Background()` for Go 1.23.6 compatibility | 2026-11-27T14:55:40Z |

## ARBITRATION LOG
<!-- append-only -->
- 2026-11-27T14:55:40Z A1 | conflict: Go 1.24 `t.Context()` in `WP-AUTH-2` tests vs `api/go.mod` `go 1.23.6` | evidence: `RV-AUTH-2` P1 finding + `api/go.mod:3` | decision: repair `*_test.go` to use `context.Background()` | why: `api/go.mod` pins Go 1.23.6 | directives: DIR-05
