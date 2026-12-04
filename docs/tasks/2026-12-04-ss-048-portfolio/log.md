# Implementation Log: SS-048 — Capital-Aware Portfolio Backtest

## T1: Portfolio types and schema
- Added `engine/backtest/portfolio.py` with `PortfolioConfig`,
  `PortfolioTrade`, `SymbolAttribution`, `PortfolioResult`,
  `PORTFOLIO_RESULT_SCHEMA` and validator.

## T2: Shared-cash event loop
- Aligned timestamp union, per-symbol positions, shared Decimal cash, hard
  `max_positions`, exposure and affordability checks. Intraday margin is
  `notional / mis_leverage`; cash is debited by margin + entry charges.
- Invariants: no open positions at end, cash >= 0.

## T3: Modes and allocations
- Intraday: square off at the last bar of each IST session, discard overnight
  signals. Long-term: hold across sessions, optional holding period.
- Allocations: equal, inverse volatility, confidence (all normalized).

## T4: Metrics, attribution, artifact
- Reuses `metrics.compute`; emits equity, drawdown, cash, exposure, trades,
  per-symbol attribution and JSON schema.

## T5: API plumbing
- `StartRunRequest` accepts `mode`, `capital`, `max_positions`, `allocation`.
  `NormalizePortfolioParams` validates and merges them into run params.
- Go package test added.

## T6: Verification
- `cd engine && .venv/bin/ruff check .` -> All checks passed.
- `cd engine && .venv/bin/mypy .` -> no issues (87 files).
- `cd engine && .venv/bin/pytest -q` -> 170 passed, 2 skipped.
- `cd api && go test ./internal/backtest/` -> ok.
- `cd api && go build ./...` -> ok.
- Full `go test ./...` is environment-blocked: Docker/testcontainers is not
  available for `internal/store/metadata` integration tests (pre-existing).

## Plan check
Matches plan. Deviation: DCA is recorded as not modeled (optional in the
issue). The Go orchestrator validates/forwards portfolio params; the shared-cash
simulation itself runs in the Python engine module.
