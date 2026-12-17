# Tasks — yfinance Market Data (`source=smart`)

Dependency-ordered implementation tasks derived from `plan.md` + `research.md`.
Each task names the exact files so an agent can execute it without re-deciding
architecture. `[P]` = safe to run in parallel with its phase peers.

**Locked decisions**: Python service on `:9103`; additive `smart`/`yfinance`
sources; yfinance-first with DB/Upstox fallback; Upstox current-day tail; no
write-back; no table drops; resample to `Origin2015IST`; `YFINANCE_ENABLED`
default off.

**Do NOT**: drop/alter candle tables or CAGGs; bypass the 2 RPS Upstox limiter;
redefine `auto`; persist yfinance bars into `candles_1m`; double-adjust prices;
return 5xx because yfinance failed.

---

## Phase 1 — Setup

- [ ] **T001** Create `services/yfinance/` scaffold: `pyproject.toml`
  (`yfinance`, `pandas`; pytest dev), `app.py`, `provider.py`, `tests/`.
- [ ] **T002 [P]** Add config keys in `api/internal/config/config.go`:
  `YFinanceEnabled` (default false), `YFinanceURL` (`http://localhost:9103`),
  `YFinanceTimeout` (10s), per-tf lookbacks (`1m/3m`=7d, `5m/10m/15m/30m`=60d,
  `1h/3h`=730d, `1d`+=unlimited). Mirror in `.env.example`.
- [ ] **T003 [P]** Update root `contracts/openapi.yaml`: add `smart`/`yfinance`
  to the candle `source` enum and the `422 unsupported_by_source` response.

## Phase 2 — Python yfinance service (foundational)

- [ ] **T004** `services/yfinance/provider.py`: interval map
  (`1m,5m,15m,30m,1h,1d,1mo` native; `3m←1m`, `10m←5m`, `3h←1h`, `15d←1d`, `6mo←1mo`,
  `1y←1mo`) and lookback clipping; `1s` → unsupported.
- [ ] **T005** `services/yfinance/provider.py`: resample to `Origin2015IST`
  (2015-01-01 09:15 +05:30) using CAGG rules
  (`first open`, `max high`, `min low`, `last close`, `sum volume`, `oi=0`).
- [ ] **T006** `services/yfinance/provider.py`: `yfinance.Ticker(...).history`
  fetch with `auto_adjust`, NSE→`.NS` / BSE→`.BO`, bounded thread pool (8),
  retry/backoff, per-ticker TTL cache.
- [ ] **T007** `services/yfinance/app.py`: stdlib `ThreadingHTTPServer`;
  `GET /healthz` (startup probe) and `GET /candles` per
  `contracts/yfinance-service.openapi.yaml` (validate, clip→`partial`, errors).
- [ ] **T008** `services/yfinance/tests/`: mapping, resample/alignment, clip→
  `partial`, `1s`→422, unknown symbol→404, rate-limit→`upstream_rate_limited`,
  NSE/BSE mapping. **Blocks T010.**

## Phase 3 — Go provider

- [ ] **T009** `api/internal/marketdata/provider/provider.go`: add `SourceSmart`,
  `SourceYFinance`, extend `ParseSource`; add `Exchange string` to `Request`.
- [ ] **T010** `api/internal/marketdata/provider/yfinance.go`: `Provider` that
  calls the service (`GET /candles`), maps bars to `candles.Candle`
  (`is_adjusted=true`, `oi=0`), handles timeout/429/5xx, no fallback here.
- [ ] **T011** `api/internal/marketdata/provider/yfinance_test.go`: httptest
  service; mapping, timeout/error, no double-adjust. **Blocks T012.**

## Phase 4 — Smart router

- [ ] **T012** `api/internal/marketdata/provider/router.go`: add
  `YFinance Provider` + `YFinanceEnabled` to `RouterConfig`; implement
  `fetchSmart` (contract `candles-smart-source.md`): lookback split, current-IST-day
  split (Upstox tail wins overlap), merge/dedupe, fallback to `auto` with
  `partial`/`degraded`.
- [ ] **T013** `api/internal/marketdata/provider/router_test.go`: (a) history→
  yfinance, (b) current-day→split+Upstox-wins, (c) beyond lookback→auto,
  (d) service down→auto+partial, (e) `1s`→auto, (f) flag off→auto.

## Phase 5 — Wiring

- [ ] **T014** `api/cmd/api/main.go`: construct `yfinance` provider, add to
  `RouterConfig` (guarded by `YFinanceEnabled`).
- [ ] **T015** `api/internal/httpx/candles.go`: populate `Request.Exchange` from
  `stock.Exchange`; update invalid-source message; map service 422 to
  `422 unsupported_by_source`.
- [ ] **T016 [P]** `deploy/docker-compose.yml` (service `:9103`, healthcheck
  `/healthz`), `Makefile` (`yfinance` run/test), `.env.example`.

## Phase 6 — Backtest path

- [ ] **T017** `api/internal/backtest/types.go`: `DataSourceSmart`;
  `NormalizeDataSource` accepts `smart`.
- [ ] **T018** `api/internal/backtest/preflight.go`: for `smart`, treat ranges
  inside Yahoo lookback as covered (no P2 backfill); deep-intraday gap enqueue
  unchanged.
- [ ] **T019** `api/internal/backtest/orchestrator.go`: default `smart`, pass
  through params/preflight; update expectations in `orchestrator_test.go`.
- [ ] **T020** `engine/worker/executor.py`: `build_api_data_loader` maps
  `auto`→`source=smart`, `strict`→`source=db`.
- [ ] **T021** Update `engine/tests/test_data_loader.py` to assert `source=smart`;
  add `smart` accepted test in backtest package.

## Phase 7 — Paper path

- [ ] **T022** `api/internal/paper/engine/engine.go`: add optional
  `HistoryProvider` + `StockLookup` (stock_id→symbol, exchange) to `Config`.
- [ ] **T023** `loadWarmup` fetches via `HistoryProvider` (`source=smart`),
  DB `Candles.Range` fallback; live `OnBarClosed` unchanged.
- [ ] **T024** Paper tests: warmup without recent DB rows; nil provider falls
  back to DB.

## Phase 8 — Web

- [ ] **T025** `web/src/app/features/backtests/**`: expose/default
  `data_source=smart` in the run request model + UI.
- [ ] **T026** `web/src/app/features/chart/chart-data.service.ts`: request
  `source=smart` for historical loads.
- [ ] **T027** Regenerate the Angular API client if `source`/`dataSource` are
  typed enums; fix compile errors.

## Phase 9 — Docs & validation

- [ ] **T028 [P]** `docs/adr/0032-hybrid-db-upstox-serving.md`: amendment for
  `smart`; update `README.md` data-flow notes.
- [ ] **T029** Run `quickstart.md` sections 1–9; fix failures.
- [ ] **T030** Full suites: `go test ./api/...`; `(cd engine && pytest)`;
  `(cd services/yfinance && pytest)`.

---

## Dependencies

```
T001 → T004,T005,T006 → T007 → T008 → T010 → T011 → T012 → T013
T002 ────────────────────────────────────────────┘   (config for T010/T012)
T009 ────────────────────────────────────────────┘
T012,T013 → T014,T015 → T016
T013 → T017 → T018 → T019 → T020 → T021
T012 → T022 → T023 → T024
T013,T015 → T026 → T027
T030 needs all
```

## MVP cut (ship first, then extend)

MVP = T001, T002, T004–T015, T017–T020, T029, T030:
daily/5m–1h backtests + charts via `smart`, current-day Upstox tail, fallback.
Defer T016 (compose polish), T022–T024 (paper warmup), T025–T027 (web) if
needed; but T020 alone already routes backtests through `smart`.

## Acceptance

Per `quickstart.md` sections 1–9: service probe, capability clipping, alignment,
resample, `source=smart` merge, backtest provenance, paper warmup, outage
fallback, and no tables dropped / `db|auto|upstox` regressions.
