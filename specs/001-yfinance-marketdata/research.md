# Phase 0 Research — yfinance Market Data

All `NEEDS CLARIFICATION` items from the Technical Context are resolved below.

---

## D1. What data does yfinance actually offer? (the gap analysis)

**Decision**: Treat yfinance as a fast, shallow-history source and keep TimescaleDB/Upstox as the deep-intraday fallback.

**Evidence** (current `yfinance` `PriceHistory.history` docstring, fetched 2026-12-08):
- Valid periods: `1d, 5d, 1mo, 3mo, 6mo, 1y, 2y, 5y, 10y, ytd, max`
- Valid intervals: `1m, 2m, 5m, 15m, 30m, 60m, 90m, 1h, 1d, 5d, 1wk, 1mo, 3mo`
- "Intraday data cannot extend last 60 days."
- Source note: "Yahoo only returns 1h data for last 730 days now."
- `1m` is additionally restricted to roughly the last 7 days by Yahoo (server-side; widely documented), and the implementation must probe rather than assume.
- Prices are dividend/split-adjusted by default (`auto_adjust=True`).
- `30m` is fetched as `15m` then resampled by yfinance.

**Project currently offers** (`api/internal/store/candles/candle.go`, `web/.../timeframe.store.ts`): `1s, 1m, 3m, 5m, 10m, 15m, 30m, 1h, 3h, 1d, 15d, 1mo, 6mo, 1y`.

**Gap matrix**:

| Project tf | yfinance native | Effective yfinance limit | Verdict |
|---|---|---|---|
| `1s` | none | — | Upstox/DB only |
| `1m` | `1m` | ~7 days | Short windows only |
| `5m` | `5m` | ~60 days | Backtests ≤60 d |
| `10m` | none | — | Resample `5m` ≤60 d |
| `15m` | `15m` | ~60 days | Backtests ≤60 d |
| `30m` | `30m` | ~60 days | Backtests ≤60 d |
| `1h` | `1h` | ~730 days | Backtests ≤~2 y |
| `3h` | none | — | Resample `1h` ≤~2 y |
| `1d` | `1d` | full | Any range |
| `15d` | none | — | Resample `1d`, full |
| `1mo` | `1mo` | full | Any range (verify anchor) |
| `6mo` | none | — | Resample `1mo`, full |
| `1y` | none | — | Resample `1mo`, full |

**Rationale**: The existing product promise is 5 years of 1m (ADR 0032). yfinance cannot meet it. Replacing Upstox/DB outright would silently cap intraday backtests at 60 days (and 1m at 7). The user confirmed: keep DB/Upstox fallback.

**Alternatives considered**:
- Replace all history with yfinance → rejected: loses multi-year 1m, `1s`, and OI.
- yfinance daily-only, Upstox intraday → rejected: gives up the speed win for 5m–1h backtests within 60–730 days, which is most testing.

---

## D2. Where does yfinance run?

**Decision**: A dedicated, stateless **Python service** (`services/yfinance/`) using stdlib `ThreadingHTTPServer` + the `yfinance` package, called by the Go API over HTTP. The Go API remains the single public candle gateway.

**Rationale**:
- The user selected a dedicated service.
- `yfinance` handles Yahoo cookies/crumb/anti-bot internally (it now depends on `curl_cffi`), which a hand-rolled Go client would have to re-implement and maintain.
- Stateless means it can scale horizontally and crash without data loss; the API degrades gracefully.
- Stdlib server mirrors the engine's existing `engine/engine/indicators.py` pattern, avoiding FastAPI/uvicorn as new dependencies.

**Alternatives considered**:
- **Go-native Yahoo chart REST**: fewer moving parts, but fragile to Yahoo's anti-bot changes and diverges from the requested `yfinance` library.
- **Reuse the engine process as a sidecar endpoint**: avoids a new process, but makes chart reads depend on the engine being healthy — an unwanted coupling for a core API path.

**Operational note**: add `services/yfinance` to `deploy/docker-compose.yml`, expose `:9103`, healthcheck `/healthz`, and set `YFINANCE_URL=http://yfinance:9103` for the API.

---

## D3. How is the source exposed?

**Decision**: Add **two** additive source values:
- `source=yfinance` — yfinance only, no fallback (diagnostics/direct use).
- `source=smart` — yfinance-first with automatic fallback, used by backtests, paper warmup, and charts.

Existing `db`, `auto`, `upstox` semantics are untouched.

**Rationale**: Redefining `auto` to call yfinance would change behavior for every existing client and make rollback harder. A new mode is explicit, testable, and reversible by config/flag.

**Alternatives considered**:
- Rename/redefine `auto` → rejected: breaks ADR 0032 semantics and existing tests.
- New provider behind `auto` with a feature flag → rejected: implicit behavior, harder to reason about.

---

## D4. Do yfinance bars get written to TimescaleDB?

**Decision**: **No write-back** to `candles_1m`/CAGGs for yfinance-served bars. Determinism/provenance uses the existing `pin=1` dataset hash. A separate opt-in flag (`YFINANCE_WRITEBACK=false` by default) may be added later, never enabled by default.

**Rationale**:
- Yahoo data is delayed ~15 minutes. Persisting it into the canonical 1m store would collide with realtime Upstox bars (same `(stock_id, bucket_time)` primary key) and could overwrite/corrupt the system of record.
- ADR 0032 defines DB as the system of record; mixing unlicensed, delayed vendor data into it breaks provenance and replay determinism.
- Pinning still captures the exact served bars (`datasets/{sha256}.json`), so a backtest stays reproducible.

**Alternatives considered**:
- Write yfinance 1m with `is_adjusted=true` and a separate table → rejected: storage growth and the user deferred table changes.
- Merge yfinance into `candles_1m` when the bucket is missing → rejected: delayed bars would masquerade as authoritative.

---

## D5. Timeframe mapping and resampling

**Decision**: The service maps each project timeframe to the best Yahoo interval and resamples unsupported ones with the project's `Origin2015IST` (`2015-01-01 09:15:00+05:30`) as the anchor.

| Project tf | Yahoo interval | Post-processing |
|---|---|---|
| `1m` | `1m` | passthrough |
| `3m` | `1m` | resample `1m→3m` |
| `5m` | `5m` | passthrough |
| `10m` | `5m` | resample `5m→10m` |
| `15m` | `15m` | passthrough |
| `30m` | `30m` | passthrough |
| `1h` | `1h` | passthrough |
| `3h` | `1h` | resample `1h→3h` |
| `1d` | `1d` | passthrough |
| `15d` | `1d` | resample `1d→15d` (origin-anchored, NSE sessions only) |
| `1mo` | `1mo` | passthrough (verify anchor; else resample `1d`) |
| `6mo` | `1mo` | resample `1mo→6mo` |
| `1y` | `1mo` | resample `1mo→1y` |
| `1s` | — | unsupported → fallback |

Aggregation rules mirror the CAGGs in `db/migrations/0003_continuous_aggregates.up.sql`: `first(open)`, `max(high)`, `min(low)`, `last(close)`, `sum(volume)`, `oi=0`, `is_adjusted=true`.

**Rationale**: The API validates bucket alignment against `Origin2015IST`; resampling elsewhere would drift. 15-day buckets anchored to 09:15 IST match the CAGG origin.

**Alternatives considered**:
- Return native intervals and let the Go rollup handle it → rejected: `provider.Rollup1m` only rolls 1m; extending it duplicates logic.
- Return raw daily and let the engine resample → rejected: the chart path also consumes the API.

---

## D6. NSE/BSE ticker mapping

**Decision**: Map `stocks.symbol` + `stocks.exchange` to a Yahoo ticker: NSE → `<SYMBOL>.NS`, BSE → `<SYMBOL>.BO`. Map back to the internal `symbol` on the response. Unknown exchanges are rejected.

**Rationale**: Yahoo's symbol namespace uses suffixes; the internal `stocks` table stores the bare NSE symbol plus `exchange`.

**Alternatives considered**:
- Store a `yahoo_symbol` column on `stocks` → rejected: schema change not needed; the mapping is deterministic. (Could be revisited if names diverge.)

---

## D7. Fallback and failure isolation

**Decision**: `smart` falls back to the existing `auto` path (DB hot tail → Upstox) when:
- the service is unavailable/timeout,
- Yahoo returns 429/5xx after retries,
- the requested intraday range exceeds yfinance's lookback,
- the timeframe is `1s`.
Fallback sets `partial=true` (and `degraded=true` when the Upstox circuit is also open). A per-service circuit breaker after 5 consecutive failures for 60 s mirrors the existing vendor breaker. yfinance failures never return 500.

**Rationale**: Matches ADR 0032's degradation contract and keeps charts/backtests usable during Yahoo outages.

**Alternatives considered**:
- Hard-fail on yfinance → rejected: Yahoo is unofficial and rate-limits; availability must not regress.

---

## D8. Removing the per-stock data table

**Decision**: **Deferred.** No migration drops `candles_1s`, `candles_1m`, or any CAGG in this iteration. (User selected "No drop yet".)

**Rationale**:
- The CAGGs derive from `candles_1m`; dropping it breaks them and the backfill/CAGG refresh machinery that `smart` still relies on for deep intraday.
- Source switching must be proven first. A later, separate change can drop raw storage once fallback and validation show yfinance coverage is sufficient.
- "Other tables stay the same" is honored trivially.

**Alternatives considered**:
- Drop all candle storage now → rejected by the user; would remove the warehousing core and multi-year intraday support.
- Drop only `candles_1s` → plausible later; not required for this feature.

---

## D9. Current-day chart behavior (the 15-minute delay)

**Decision**: For `smart`, split a chart range at the start of the **current IST trading session**. The historical segment is served by yfinance; the current-session segment is served by **Upstox** (vendor) so the latest bars are realtime. Merge with `bucket_time` de-duplication where **Upstox wins** for overlapping timestamps. If the market is closed and today has no bars, the split collapses to yfinance-only.

**Rationale**: Directly implements the requirement "older dates → yfinance, current day → Upstox for latest". It also ensures the chart's right edge is not 15 minutes stale.

**Alternatives considered**:
- Serve the whole range from Upstox when it includes today → rejected: burns the 2 RPS budget for history yfinance can serve.
- Serve the whole range from yfinance → rejected: visibly stale chart tail.

---

## D10. Adjustment and OI parity

**Decision**: yfinance OHLC is adjusted by default; the service emits `is_adjusted=true`. The Go router must **not** apply corporate-action adjustment again to yfinance bars (avoid double adjustment). `oi=0` for equity bars. Volume is kept as Yahoo provides it; corporate-action volume is not adjusted (same as the current Upstox contract).

**Rationale**: Existing `adjust=1` applies the DB corporate-action factors (`AdjustBars`). Applying them to already-adjusted Yahoo bars would double-count splits/bonuses.

**Alternatives considered**:
- Set `auto_adjust=False` and apply the project's factors → rejected: Yahoo's raw history is less reliable/consistent; the project's factors are keyed to internal corporate actions and would require a second pass. Revisit if exact parity testing exposes drift.

**Validation required during implementation**: compare yfinance-adjusted vs Upstox-adjusted OHLC for a split/bonus window; if they diverge, prefer `auto_adjust=False` + project factors for consistency in backtests.

---

## Resolved clarifications

| Question | Resolution |
|---|---|
| yfinance timeframe gap | D1 matrix; intraday ≤60 d, 1m ~7 d, 1h ~730 d, 1d+ full |
| Deep intraday backtests | Keep DB/Upstox fallback (user) |
| Where yfinance runs | Dedicated Python service (user) |
| Remove which table | None now; deferred (user) |
| Source contract | Add `smart` + `yfinance`, keep `db/auto/upstox` (D3) |
| Write-back | No (D4) |
| Current-day chart | Upstox tail, yfinance history, Upstox wins overlap (D9) |
