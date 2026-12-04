# Summary: SS-054 — F&O Derivatives Data Foundation

- **Outcome:** Added F&O contract parsing/resolution, expiry calendar, lot/tick
  sizing and an indicative margin model in both Python (`backtest.fno`) and Go
  (`api/internal/derivatives`), plus SQL tables and F&O cost segments.
- **Key decisions:** deterministic resolution by sorted instrument key; margin
  is explicitly indicative, not exchange SPAN; expired-contract history and live
  vendor ingestion remain plan-gated.
- **Verification:**
  - `cd engine && .venv/bin/ruff check .` -> All checks passed.
  - `cd engine && .venv/bin/mypy .` -> no issues (105 files).
  - `cd engine && .venv/bin/pytest -q` -> 222 passed, 2 skipped.
  - `cd api && go test ./internal/derivatives/ ./internal/broker/ ./internal/backtest/` -> ok.
  - `cd api && go build ./...` -> ok.
  - Migration SQL `UNVERIFIED IN RUNTIME` (no Postgres/migrate available).
- **Assumptions / gaps:** no live Upstox instruments/option-chain fetch; no
  expired-contract data; margin rates are placeholders to be replaced with
  broker/SPAN before live use. Equity behavior is unchanged.
- **Follow-ups (out of scope):** live instrument ingestion, option-chain/greeks
  polling, expired-contract plan integration, F&O backtest execution wiring.
