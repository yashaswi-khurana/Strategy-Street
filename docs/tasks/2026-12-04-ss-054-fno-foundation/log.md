# Implementation Log: SS-054 — F&O Data Foundation

## T1: Instrument parser + schema
- Added `engine/backtest/fno.py` and `api/internal/derivatives/contracts.go` for
  Upstox-style record parsing (equity rows ignored).
- Added `db/migrations/0023_derivatives.{up,down}.sql` for contracts, expiry
  calendar, option-chain snapshots and margin rules.

## T2: Resolution
- `ContractMaster`/`Master` resolve by underlying, expiry, strike and option
  type; deterministic tie-break by instrument key.

## T3: Sizing + margin
- `round_to_lot`, `round_to_tick`, `affordable_lots`, `floor_quantity`.
- `MarginModel` futures/options margin with enforcement and leverage.
- Added `Segment.FNO_FUTURES_INTRADAY`/`FNO_OPTIONS_INTRADAY` and indicative
  rates in `engine/costs/config.yaml`.

## T4: Verification
- `cd engine && .venv/bin/ruff check .` -> All checks passed.
- `cd engine && .venv/bin/mypy .` -> no issues (105 files).
- `cd engine && .venv/bin/pytest -q` -> 222 passed, 2 skipped.
- `cd api && go test ./internal/derivatives/ ./internal/broker/ ./internal/backtest/` -> ok.
- `cd api && go build ./...` -> ok.
- Migration SQL: `UNVERIFIED IN RUNTIME` (no Postgres/migrate here).

## Plan check
Matches plan. Limitation documented: expired-contract history is Upstox-plan
gated; no live vendor ingestion or execution.
