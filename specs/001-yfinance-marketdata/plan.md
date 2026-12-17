# Implementation Plan: yfinance-backed Market Data with Dual-Source Routing

**Branch**: `main` (no feature branch auto-created — `.specify/scripts/bash/setup-plan.sh` is absent in this repo)
**Date**: 2026-12-08
**Spec**: User request (no `spec.md` exists; `.specify` is not initialized)
**Input**: "First analyse what timeline of data yfinance offers and change my project accordingly. For backtesting and papertrading use yfinance (faster, 15-min delayed). For live market trades use Upstox (realtime). For chart history older than 1 day use yfinance; for the current day use Upstox to show the latest data. Remove the table that stores the data of each and every stock; other tables stay the same."

> **Scaffolding note**: This repository has no `.specify/` directory, no constitution, and no setup scripts. This plan was produced by applying the speckit-plan structure manually and grounding every decision in the existing codebase + ADRs. The "remove the per-stock candle table" requirement was clarified with the user: **do not drop any tables in this iteration**; switch sources first, keep storage intact and reversible.

---

## Summary

Add a dedicated, stateless **Python yfinance service** and a new **`smart` candle source** in the Go API. The `smart` source serves historical candles from yfinance when the requested window is inside Yahoo's limits, and transparently falls back to the existing TimescaleDB/Upstox path for deep intraday history and for the current trading session.

- **Backtests**: default `data_source=smart` → yfinance-first, DB/Upstox fallback for ranges older than Yahoo's intraday cap, `strict` unchanged (DB-only).
- **Paper warmup**: historical warmup bars come from `smart`; live bar evaluation continues on the Upstox WebSocket feed (realtime).
- **Charts**: historical segment (> current day) from yfinance; current-day tail from Upstox; merged and de-duplicated.
- **Live trading**: unchanged — Upstox WS/REST.
- **Storage**: no tables dropped. yfinance bars are **not** written into canonical `candles_1m` (avoids poisoning the system of record with 15-min-delayed data); determinism is preserved via the existing `pin=1` dataset hashing. Table removal stays a deferred, separately-flagged migration.

The existing 14 timeframes (`1s, 1m, 3m, 5m, 10m, 15m, 30m, 1h, 3h, 1d, 15d, 1mo, 6mo, 1y`) remain the public contract. Yahoo does not cover all of them natively; the service resamples to the project's `Origin2015IST` bucket alignment.

---

## Technical Context

**Language/Version**: Go 1.23 (API), Python 3.12 (engine + new yfinance service), TypeScript / Angular 18 (web)
**Primary Dependencies**:
- New service: `yfinance` (+ `pandas`, already used by the engine). Stdlib `http.server.ThreadingHTTPServer` to match the engine's existing server style — no FastAPI/uvicorn added.
- Go: no new third-party dependencies; reuse `net/http`, `encoding/json`, the existing `provider` package and `candles.Candle`.
**Storage**: TimescaleDB and Redis unchanged. New service is stateless with an in-process TTL cache. Pinned datasets (`datasets/{sha256}.json`) reused for provenance.
**Testing**: `go test ./...` (Go provider/API), `pytest` (new service + engine loader), contract test against a mocked yfinance `Ticker.history`, plus the quickstart manual scenarios.
**Target Platform**: Linux containers, local `make up` stack; new service added to `deploy/`.
**Project Type**: multi-service web platform (Go API + Python engine + Angular UI + TimescaleDB + Redis).
**Performance Goals**:
- Historical chart load (≤60 days of 5m) P95 < 1.5 s end-to-end.
- Backtest data preparation no longer bottlenecked by the shared 2 RPS Upstox limiter for ranges inside Yahoo coverage.
- yfinance service bounded concurrency (default 8 workers) with per-ticker TTL cache to avoid Yahoo throttling.
**Constraints**:
- Yahoo data is **~15 minutes delayed**; intraday history is capped at **~60 days** (`1m` ~7 days, `1h` ~730 days); daily+ is effectively unlimited.
- No options OI from Yahoo; `oi=0` for equity bars.
- Yahoo returns adjusted prices by default (`auto_adjust=True`).
- NSE tickers require the `.NS` suffix (BSE `.BO`).
- Bucket times must align to `candles.Origin2015IST`; the API validates alignment.
- Must preserve ADR 0008 (single 2 RPS Upstox limiter), ADR 0032 (hybrid serving), ADR 0028 (determinism), ADR 0031 (dataset pinning), ADR 0006 (adjustment).
**Scale/Scope**: 50 seeded NSE stocks today, designed for 500+. yfinance service horizontally scalable but stateless; backtest fan-out unchanged.

### Key technical finding (the gap)

| Project tf | yfinance native | Max yfinance lookback | yfinance usable for backtest? |
|---|---|---|---|
| `1s` | — | — | No — Upstox/DB only |
| `1m` | `1m` | ~7 days | Only very short windows |
| `5m` | `5m` | ~60 days | ≤60 days |
| `10m` | — | — | Resample `5m`; ≤60 days |
| `15m` | `15m` | ~60 days | ≤60 days |
| `30m` | `30m` | ~60 days | ≤60 days |
| `1h` | `1h` | ~730 days | ≤~2 years |
| `3h` | — | — | Resample `1h`; ≤~2 years |
| `1d` | `1d` | full | Yes |
| `15d` | — | — | Resample `1d`; full |
| `1mo` | `1mo` | full | Yes |
| `6mo` | — | — | Resample `1mo`; full |
| `1y` | — | — | Resample `1mo`; full |

**Consequence**: yfinance alone cannot satisfy the current 5-year 1m backtest capability. The `smart` router therefore keeps DB/Upstox as the deep-intraday fallback (user decision).

---

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

No `.specify/memory/constitution.md` exists. The following project-wide invariants are taken from the ADRs and codebase, and this plan is checked against them:

| Invariant (source) | Check | Status |
|---|---|---|
| One process-wide 2 RPS Upstox limiter; no package bypasses `upstox/historical` (ADR 0008) | New yfinance path does not touch the Upstox client; Upstox fallback still routes through the existing `VendorProvider`/limiter | PASS |
| DB-first hybrid serving with `db/auto/upstox` modes (ADR 0032) | New `smart` mode is additive; existing modes unchanged | PASS |
| Determinism + provenance (`dataset_hash`, `data_source`, `data_as_of`) (ADR 0028/0031) | `smart` responses carry `source`, and `pin=1` hashes the served bars regardless of provider; results record `data_source` | PASS |
| Stored 1m bars are raw; `adjust=1` applied at read time (ADR 0006) | yfinance returns adjusted OHLC; service emits `is_adjusted=true` and the router skips re-adjustment for yfinance bars | PASS |
| Candle bucket alignment to `Origin2015IST` | Service resamples to the same origin; Go validates via `tf.ValidateBucketTime` | PASS |
| No silent data corruption / no 500 on vendor failure | `smart` degrades to `auto` (DB/Upstox) and sets `partial=true` | PASS |

**Post-Phase 1 re-check**: PASS — the design adds a provider and a source mode without changing existing contracts or storage.

---

## Project Structure

### Documentation (this feature)

```text
specs/001-yfinance-marketdata/
├── plan.md                     # This file
├── research.md                 # Phase 0 decisions (capability matrix, service choice, routing, resampling)
├── data-model.md               # Entities, mapping tables, validation rules, state transitions
├── quickstart.md               # End-to-end validation scenarios
└── contracts/
    ├── yfinance-service.openapi.yaml   # New Python service HTTP contract
    └── candles-smart-source.md         # Delta to GET /api/v1/candles (source=smart)
```

### Source Code (repository root)

```text
services/yfinance/                     # NEW dedicated Python service
├── app.py                             # stdlib ThreadingHTTPServer; /healthz, /candles
├── provider.py                        # yfinance fetch + interval mapping + resample + cache
├── pyproject.toml                     # yfinance, pandas; pytest dev deps
└── tests/
    ├── test_provider.py               # interval mapping, resample, tz alignment, errors
    └── test_app.py                    # HTTP contract, validation, health

api/internal/marketdata/provider/
├── yfinance.go                        # NEW: Provider calling the Python service
├── yfinance_test.go                   # NEW: httptest-backed provider tests
├── provider.go                        # EDIT: add SourceSmart + SourceYFinance to ParseSource
├── router.go                          # EDIT: fetchSmart (yfinance-first + fallback + current-day split)
├── router_test.go                     # EDIT: smart routing/fallback/split tests
└── cache.go                           # unchanged (caches by source, incl. smart)

api/cmd/api/main.go                    # EDIT: wire yfinance provider + SMART source
api/internal/config/config.go          # EDIT: YFINANCE_ENABLED / YFINANCE_URL / timeout / lookback
api/internal/httpx/candles.go          # EDIT: accept source=smart; pass through provenance
api/internal/backtest/types.go         # EDIT: DataSourceSmart + NormalizeDataSource
api/internal/backtest/preflight.go     # EDIT: yfinance-lookback-aware coverage for smart
api/internal/backtest/orchestrator.go  # EDIT: default smart, params, preflight call

api/internal/paper/engine/engine.go    # EDIT: warmup via HistoryProvider (smart), DB fallback

engine/worker/executor.py              # EDIT: map data_source=auto → source=smart in loader
engine/tests/test_data_loader.py       # EDIT: assert smart source query

web/src/app/features/backtests/**      # EDIT: expose/default data_source=smart
web/src/app/features/chart/chart-data.service.ts # EDIT: request source=smart for historical loads

deploy/docker-compose.yml              # EDIT: add yfinance service
Makefile                               # EDIT: run/test targets for the service
.env.example                           # EDIT: YFINANCE_* settings
```

**Structure decision**: Keep the existing control-plane/data-plane split. The Python service is the only place `yfinance` runs (user decision: dedicated service). The Go API remains the single public candle gateway, so the web app and engine see one `/api/v1/candles` contract with an added `smart` source.

> **No table removal**: `db/migrations/` is untouched. `candles_1s`, `candles_1m`, the 5m–1y CAGGs, backfill, and retention remain. A future, separate migration could drop them once `smart` is proven; that is explicitly out of scope (see research D8).

---

## Phase 0: Research (see `research.md`)

Resolved decisions:

- **D1** yfinance capability matrix and the intraday gap (table above).
- **D2** Dedicated Python service using stdlib HTTP + `yfinance`; alternatives (Go-native Yahoo, engine sidecar) rejected.
- **D3** New `smart` source rather than redefining `auto`, preserving backward compatibility.
- **D4** No write-back of yfinance bars into canonical storage; opt-in pinning only.
- **D5** Interval mapping + resampling to `Origin2015IST` for `10m, 3h, 15d, 6mo, 1y`.
- **D6** NSE/BSE ticker mapping (`.NS` / `.BO`).
- **D7** Fallback + circuit-breaking to the existing `auto` path.
- **D8** Table removal deferred (user-confirmed).
- **D9** Current-day chart tail served by Upstox (realtime) and merged over delayed yfinance bars.
- **D10** Adjustment and OI parity rules.

---

## Phase 1: Design & Contracts

**Prerequisites**: `research.md` complete. ✅

1. **Data model** → `data-model.md`: request/result entities, timeframe mapping table, coverage windows, validation rules, provider state transitions.
2. **Contracts** → `contracts/`:
   - `yfinance-service.openapi.yaml` — new service API.
   - `candles-smart-source.md` — the `GET /api/v1/candles/{symbol}?source=smart` behavior, merge/split semantics, response codes.
3. **Quickstart** → `quickstart.md`: runnable scenarios proving each requirement.

---

## Phase 2+: Implementation Outline (for `/speckit-tasks`)

1. **Service** — `services/yfinance` with capability mapping, resampling, caching, `/healthz`, `/candles`.
2. **Go provider** — `yfinance.go` implementing `provider.Provider`; add `SourceSmart`/`SourceYFinance`.
3. **Router** — `fetchSmart`: range split by lookback + current-day split, merge/de-dupe, fallback.
4. **Wiring/config** — `main.go`, `config.go`, env, compose, Makefile.
5. **Backtest path** — `DataSourceSmart`, preflight lookback awareness, engine loader `source=smart`.
6. **Paper path** — warmup through `HistoryProvider`.
7. **Chart path** — web requests `source=smart`.
8. **Tests** — service unit/contract, Go router/provider, engine loader.
9. **Docs** — ADR amendment (0032 notes `smart`), README, metrics.

---

## Complexity Tracking

| Violation / risk | Why needed | Simpler alternative rejected |
|---|---|---|
| New service/process | User chose a dedicated yfinance service; real `yfinance` handles Yahoo cookies/anti-bot | Go-native Yahoo client is fragile; engine sidecar couples chart reads to the engine |
| `smart` merge/split logic | Requirement: yfinance history + Upstox current-day + DB/Upstox deep fallback | A single provider cannot satisfy all three; a pure yfinance source silently truncates |
| Resampling in the service | Yahoo lacks `10m/3h/15d/6mo/1y` and its month/week anchors differ | Letting the UI/engine resample duplicates logic and breaks bucket alignment |
| No write-back | 15-min-delayed bars must not overwrite/conflict with realtime 1m rows | Writing them back would corrupt the system of record and provenance |

---

## Progress Tracking

- [x] Phase 0: research.md (all NEEDS CLARIFICATION resolved)
- [x] Phase 1: data-model.md, contracts/, quickstart.md
- [ ] Phase 2: tasks.md (`/speckit-tasks`)
- [ ] Phase 3+: implementation (`/speckit-implement`)

---

## Notes / Unresolved at PR time

- Yahoo's exact intraday retention and anti-bot behavior can change without notice; the service must treat limits as configuration and verify at startup with a probe.
- `1mo/1y` month-anchor alignment between Yahoo and `Origin2015IST` must be verified with real data during implementation; if they differ, resample from `1d` instead of using native `1mo`.
- yfinance is unofficial; add it to the dependency-review/compliance note (personal/research use, not an exchange-licensed feed). This does not affect live order routing, which stays on Upstox.
