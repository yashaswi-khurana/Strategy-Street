# Implementation Log: SS-055 — SEBI Compliance & Live Guardrails

## T1: Compliance doc
- Added `docs/compliance/sebi-algo-compliance.md` with SEBI/NSE source links,
  a 10-item checklist with owners/status, threat model, open questions and terms.

## T2: Executor boundary
- Added `api/internal/broker`: `Executor`, `PaperExecutor`, `OrderIntent`,
  `OrderResult`, `LiveConfig`, `KillSwitch`, `AuditLedger`.
- `NewLiveExecutor` requires flag + credentials + disengaged kill switch and
  still returns `ErrLiveDisabled` because no vendor adapter ships.

## T3: Audit + kill switch
- Added `db/migrations/0022_order_audit.up.sql` / `.down.sql`.
- In-memory ledger records intent/result/allowed/reason.

## T4: Verification
- `cd api && gofmt -w internal/broker` -> clean.
- `cd api && go test ./internal/broker/` -> ok (6 tests).
- `cd api && go build ./...` -> ok.
- Migration SQL: `UNVERIFIED IN RUNTIME` (no Postgres/migrate here).

## Plan check
Matches plan. No live adapter, no paper-engine changes, no secrets.
