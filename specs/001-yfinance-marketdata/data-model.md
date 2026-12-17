# Data Model — yfinance Market Data

This feature adds no persisted tables. The entities below are wire/transport models shared between the Go API, the new Python service, and the engine. Storage (`candles_1s`, `candles_1m`, CAGGs, results) is unchanged.

---

## Entity: `YFinanceCandleRequest`

Query to the new service and the logical request the Go provider forwards.

| Field | Type | Required | Rules |
|---|---|---|---|
| `symbol` | string | yes | Internal NSE symbol, e.g. `RELIANCE`. Uppercase, non-empty. |
| `exchange` | string | yes | `NSE` or `BSE`. Determines Yahoo suffix (`.NS` / `.BO`). |
| `tf` | string | yes | One of the project's 14 timeframes. `1s` is rejected by the service (caller must fall back). |
| `from` | RFC3339 timestamp (UTC) | yes | Inclusive bar-open. Must be `< to`. |
| `to` | RFC3339 timestamp (UTC) | yes | Exclusive end. Must be `> from`. |
| `adjust` | bool | no (default `true`) | Yahoo `auto_adjust`. Emitted as `is_adjusted=true`. |

**Derived: `yahoo_ticker`** = `symbol + ".NS"` for NSE, `symbol + ".BO"` for BSE.

---

## Entity: `YFinanceBar`

One OHLCV bar, matching the platform's `candles.Candle` JSON shape so the Go provider can reuse `candles.Candle`.

| Field | Type | Notes |
|---|---|---|
| `stock_id` | int | Filled by the Go API (looked up from `stocks`), not by yfinance. |
| `bucket_time` | RFC3339 timestamp | UTC; aligned to the timeframe and `Origin2015IST`. |
| `open/high/low/close` | number or numeric string | `pgtype.Numeric`-compatible; engine accepts either. |
| `volume` | int64 | ≥ 0. |
| `oi` | int64 | Always `0` for equity bars. |
| `is_adjusted` | bool | `true` when `auto_adjust=true`. |
| `is_filled` | bool | Always `false` (yfinance does not synthesize missing bars). |

**Invariants**: `low ≤ open,close ≤ high`; `volume ≥ 0`; `bucket_time` is a multiple of the tf interval from `Origin2015IST`; no duplicate `bucket_time` after normalization (last wins).

---

## Entity: `YFinanceResult` (service response)

| Field | Type | Notes |
|---|---|---|
| `bars` | `YFinanceBar[]` | Ascending by `bucket_time`, de-duplicated. |
| `source` | string | Always `yfinance`. |
| `data_as_of` | RFC3339 \| null | Newest bar time; null when empty. |
| `coverage` | `CoverageWindow` | The window the service could actually serve. |
| `partial` | bool | `true` when the requested range exceeded Yahoo's lookback or the service clipped it. |
| `error` | `{code, message}` \| null | `unsupported_timeframe`, `symbol_not_found`, `upstream_rate_limited`, `upstream_unavailable`, `invalid_request`. |

---

## Entity: `CoverageWindow` / lookback policy

| Timeframe | Yahoo interval | `max_lookback` (from now) | Resample from |
|---|---|---|---|
| `1s` | — | unsupported | — |
| `1m` | `1m` | 7 days | — |
| `5m` | `5m` | 60 days | — |
| `10m` | `5m` | 60 days | `5m` |
| `15m` | `15m` | 60 days | — |
| `30m` | `30m` | 60 days | — |
| `1h` | `1h` | 730 days | — |
| `3h` | `1h` | 730 days | `1h` |
| `1d` | `1d` | unlimited | — |
| `15d` | `1d` | unlimited | `1d` |
| `1mo` | `1mo` | unlimited | `1mo` (verify anchor) |
| `6mo` | `1mo` | unlimited | `1mo` |
| `1y` | `1mo` | unlimited | `1mo` |

`max_lookback` is configuration (`YFINANCE_MAX_LOOKBACK_*`), not hard-coded, because Yahoo's retention changes.

---

## Entity: `SmartRequest` (Go router)

Extends the existing `provider.Request` with routing inputs.

| Field | Type | Notes |
|---|---|---|
| `StockID` | int | Existing. |
| `Symbol` | string | Existing; used for the Yahoo ticker. |
| `Exchange` | string | **New**: `NSE`/`BSE` (from `stocks.exchange`). |
| `Timeframe` | `candles.Timeframe` | Existing. |
| `From`, `To` | time.Time (UTC) | Existing. |
| `Adjust` | bool | Existing; routed to yfinance `auto_adjust`. |
| `Now` | func() time.Time | Injected for testability (session split). |

---

## Entity: `SmartResult` (Go router response)

Wraps the existing `provider.Result`; no new public fields are required beyond `Source`/`Partial`/`Degraded`/`Persisted`/`DataAsOf`.

| Field | Notes |
|---|---|
| `Candles` | Merged, ascending, de-duplicated. |
| `Source` | `smart`. |
| `Partial` | `true` if any segment fell back or was clipped. |
| `Degraded` | `true` if the Upstox circuit was open during fallback. |
| `Persisted` | `false` for yfinance-only segments; `true` if a DB segment was served. |
| `DataAsOf` | Newest merged bar time. |

---

## Routing state machine (`source=smart`)

```
             ┌──────────────────────────────┐
             │ normalize from/to (UTC), tf  │
             └──────────────┬───────────────┘
                            ▼
                 tf == 1s ? ──yes──▶ delegate auto (DB→Upstox)
                            │no
                            ▼
        range within Yahoo lookback? ──no──▶ fetch [from,to) via auto
                            │yes                    │
                            ▼                       ▼
              split at current IST session    merge results (partial=true)
                            │
          ┌─────────────────┴──────────────────┐
          ▼                                    ▼
  historical segment                    current-session segment
  (to <= session_start)                 (from >= session_start)
          │                                    │
          ▼                                    ▼
     yfinance provider                    Upstox vendor
          │                                    │
          └───────────────┬────────────────────┘
                          ▼
             merge + dedupe (Upstox wins overlap)
                          ▼
              result{source=smart, partial?, degraded?}
```

**Transitions**
- `yfinance unavailable` → `auto` fallback, `partial=true`.
- `yfinance covers only part of range` → DB/Upstox for the uncovered prefix, `partial=true`.
- `range includes today` → split; Upstox tail; `partial=false` if both succeed.
- `tf=1s` → `auto`; never calls yfinance.
- `range entirely older than lookback` → `auto`; `partial=true` only if `auto` itself is partial.

---

## Validation rules

- `from < to`, both non-zero; reject inverted/empty ranges (existing behavior).
- `tf` parsed via `candles.ParseTimeframe`; `1s` → no yfinance.
- `exchange` ∈ {NSE, BSE}; otherwise `symbol_not_found` at the service / fallback at the router.
- Service rejects `to - from` windows exceeding the provider's own request cap with `invalid_request`; the Go router pre-splits by `max_lookback` so this is a safety net.
- Every returned bar must pass `tf.ValidateBucketTime` in Go before merging.
- Reject bars with `high < low`, negative volume, or non-finite prices; drop and count them.
- De-duplicate on `bucket_time`, keeping the winner per source priority: `upstox > yfinance > db` for the current session; `yfinance > db` for history (unless `strict`).

---

## Provenance

- API response `source` = `smart`; per-segment provenance is summarized in `partial`/`degraded` and logs.
- Backtest `data_source` is recorded as `smart` in run params; pinned datasets retain the exact served bars.
- Log counters: `yfinance_requests_total{outcome,interval}`, `yfinance_bars_returned_total`, `yfinance_fallback_total{reason}`, `smart_segments_total{source}`.
