# STATE LOG: docs-engineer
<!-- Writer: docs-engineer only. Readers: all agents + Orchestrator. Keep terse: tags, paths, tables. Content inside HTML comments is ignored by the linter. -->

## IDENTITY & ROLE
- agent_id: docs-engineer
- skill: project-manager
- work_package: WP-HIST-2
- write_scope: docs/adr/0008-rate-limit-budget.md, .orchestrator/logs/docs-engineer.state.md
- upstream: orchestrator (WP-HIST-0)
- downstream: reviewer-2 (RV-HIST-2)

## GOAL & ACCEPTANCE CRITERIA
- goal: Author `docs/adr/0008-rate-limit-budget.md` documenting the 2 RPS Upstox historical REST rate-limit budget, priority queue, and nightly backfill math.
- accept: Follows the repo's ADR format (`docs/adr/0006-adjustment-method.md`, `docs/adr/0007-token-storage.md`).
- accept: Documents the 2 RPS ceiling (7,200 requests/hour, ~172,800 requests/24h, ~43,200 requests in a 6-hour overnight window) and how many stocks/months of 1m data fit per night (e.g. 500 stocks x 1m history takes multiple days -> incremental & resumable sync in SS-009).
- accept: Documents the 3-priority deque design (P1 UI > P2 paper warmup > P3 background) and >60s starvation guard.
- accept: Documents retry/401/429 budget consumption (each attempt consumes a token) and duplicate-bar de-duplication.

## CURRENT_STATE
- status: COMPLETED
- step: Verified ADR 0008 against all acceptance criteria and linted state log
- heartbeat: 2026-11-27T15:22:30Z

## IMPLEMENTATION_LEDGER
- DECISION: (WP-AUTH-4) Created `docs/adr/0007-token-storage.md` and matched `docs/adr/0006-adjustment-method.md` section structure (Status, Context, Decisions, Consequences).
- VERIFIED: (WP-AUTH-4) grep/structure check against docs/adr/0006-adjustment-method.md -> Status, Context, Decisions, Consequences sections match ADR format
- DECISION: (WP-HIST-2) Ground all types, queue/worker parameters, window limits, retry policy, and metrics in `.orchestrator/contracts/upstox-historical.md` v1 and reference ADR 0007 for the 03:15 IST token staleness boundary.
- FILE: docs/adr/0008-rate-limit-budget.md
- VERIFIED: python3 structure check on docs/adr/0008-rate-limit-budget.md -> ALL_CHECKS_PASSED 79 lines (Status, Context, Decisions, Consequences sections match ADR 0006/0007)
- VERIFIED: python3 content check on docs/adr/0008-rate-limit-budget.md -> 2 RPS ceiling (7,200/hr, 172,800/24h, 43,200/6h overnight) and 500-stock multi-night 1m backfill math + SS-009 incremental/resumable sync documented
- VERIFIED: python3 content check on docs/adr/0008-rate-limit-budget.md -> 3-priority deque (P1UI > P2PaperWarmup > P3Background) and >60s starvation guard documented
- VERIFIED: python3 content check on docs/adr/0008-rate-limit-budget.md -> retry/401/429 limiter.Wait token consumption and DuplicateBarsTotal (upstox_duplicate_bars_total) de-duplication documented

## ENVIRONMENT_SNAPSHOT (ENV)
- env: TOKEN_ENC_KEY (string, 32-byte key in 64-char hex, 44-char base64, or raw 32-byte form)
- env: UPSTOX_CLIENT_ID (string)
- env: UPSTOX_CLIENT_SECRET (string)
- env: UPSTOX_REDIRECT_URI (string)
- env: UPSTOX_FRONTEND_SETTINGS_URL (string, defaults to /settings)

## BLOCKERS & ESCALATIONS
