# SS-055 — SEBI Algo Compliance & Live Execution Guardrails
**Date:** 2026-12-04 | **Status:** Done (paper-only) | **Footprint:** Small

## Goal & Done Criteria
Document every SEBI retail-algo requirement with sources and owners, add a
single `BrokerExecutor` boundary whose only wired implementation is paper, and
prove live execution is unreachable without an explicit flag, credentials and a
kill switch.

## Non-Goals (YAGNI Fence)
- No live broker adapter, no live orders, no paper-engine changes.
- No secrets in code, logs or the audit ledger.
- No claim that compliance is complete: this is a checklist plus guardrails.

## Data / Type Design
- `OrderIntent`, `OrderResult`, `Executor`, `PaperExecutor`.
- `LiveConfig` (`AllowLive`, `Credentials`, `KillSwitch`).
- `AuditEntry`, `AuditLedger`, `InMemoryLedger`.
- Postgres `order_audit` migration.

## Approach & Trade-offs
`NewLiveExecutor` checks all gates and still returns `ErrLiveDisabled` because
no vendor adapter ships. This is deliberately fail-closed. The paper executor
records `paper_acknowledged` and never leaves the process. A process-local kill
switch is enough for the guardrail; production must make it durable (documented
open question).

## Edge Cases & Failure Modes
| # | Scenario | Expected Behaviour | Test |
|---|----------|--------------------|------|
| 1 | default config | `ErrLiveDisabled` | `TestLiveExecutorIsDisabledByDefault` |
| 2 | flag on, no credentials | `ErrMissingCredentials` | `TestLiveExecutorRequiresCredentials` |
| 3 | all gates open | still `ErrLiveDisabled` (no adapter) | `TestLiveExecutorNeverShipsVendorAdapter` |
| 4 | kill switch engaged | `ErrKillSwitchEngaged` | `TestKillSwitchBlocksLiveAndCanBeReset` |
| 5 | paper order | audited paper ack only | `TestPaperExecutorWritesOnlyPaperAcknowledgements` |
| 6 | invalid intent | `ErrInvalidOrder`, no order | `TestPaperExecutorRejectsInvalidIntent` |

## Principles Check
| Principle | Applies? | Decision |
|-----------|----------|----------|
| DRY | yes | One executor boundary; one audit schema |
| Worst case | yes | Fail closed; kill switch; no adapter |
| Scalability | yes | Interface only; no hot path |
| Performance | no | Order path not exercised live |
| Async | no | Synchronous intent/ack interface |
| Fault tolerance | yes | Rejected intents audited with reason |
| Degradation | yes | Paper-only mode by default |
| CAP | no | No live distributed order path |
| Checks | yes | `go test`, `go build`, doc review |

## Task Breakdown
- [x] T1: Compliance doc with sources/owners/open questions.
- [x] T2: `BrokerExecutor` boundary + paper-only wiring.
- [x] T3: Kill switch + order audit migration.
- [x] T4: Terms/disclaimer copy.
- [x] T5: Tests + docs.

## Requirement Traceability
| Requirement | Verification |
|-------------|--------------|
| Checklist with source/owner | compliance doc |
| Executor boundary | `api/internal/broker` |
| Live unreachable by default | Go tests |
| Audit ledger | migration + in-memory test |
| Terms | compliance doc draft |
| Live disabled test | `TestLiveExecutorIsDisabledByDefault` |

## Blast Radius, Risks & Rollback
- **Risk:** accidentally wiring live -> **Mitigation:** no adapter, constructor
  always returns disabled, test enforces it.
- **Risk:** secrets leak -> **Mitigation:** credentials are never logged/stored.
- **Rollback:** additive package and migration; paper engine untouched.

## Council Outcome
Mini-council: the breaker's red line is any live path; the design ships none and
makes the live constructor a permanent rejection until a future compliance
issue. The maintainer accepted the docs-heavy scope because that is the issue.
