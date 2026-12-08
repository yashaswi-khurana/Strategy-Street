# Contract Delta — `GET /api/v1/candles/{symbol}` with `source=smart`

This document defines the additive change to the existing candle endpoint
(`api/internal/httpx/candles.go`, see also `contracts/openapi.yaml`). Existing
sources (`db`, `auto`, `upstox`) are unchanged.

---

## Request

```http
GET /api/v1/candles/{symbol}?tf=5m&from=2026-11-01T00:00:00Z&to=2026-12-01T00:00:00Z&source=smart&adjust=1&pin=1
```

| Parameter | Change |
|---|---|
| `source` | **New accepted values**: `smart`, `yfinance`. Default remains `db` when omitted. |
| `tf`, `from`, `to`, `adjust`, `persist`, `pin` | Unchanged. |

- `source=yfinance`: yfinance only. If the range/tf is outside Yahoo coverage, returns `422 unsupported_by_source` (no silent fallback).
- `source=smart`: yfinance-first with automatic DB/Upstox fallback (below).

---

## Routing rules for `source=smart`

| Condition | Source used |
|---|---|
| `tf == 1s` | `auto` (DB hot tail → Upstox) |
| Requested range entirely outside Yahoo lookback | `auto` |
| Range within lookback and ends before the current IST session | yfinance |
| Range within lookback and includes the current IST session | yfinance for the historical prefix + Upstox for the current session; merge, Upstox wins overlap |
| Range partially older than lookback | `auto` for the older prefix + yfinance for the covered suffix |
| yfinance service unavailable / 429 / 5xx | `auto`; `partial=true` (and `degraded=true` if the Upstox circuit is open) |

Lookback is per timeframe (`1m`≈7 d, `5m`–`30m`≈60 d, `1h`≈730 d, `1d`+ unlimited), configurable via `YFINANCE_MAX_LOOKBACK_*`.

---

## Response

The envelope is unchanged (`CandlesResponse`). Semantics of affected fields:

| Field | `source=smart` behavior |
|---|---|
| `candles` | Ascending, de-duplicated on `bucket_time`. Upstox bars win over yfinance for the current session. |
| `source` | `"smart"` (the provider may internally use `yfinance`, `db`, or `upstox`). |
| `partial` | `true` when any segment was clipped/fallen back. |
| `degraded` | `true` when the Upstox circuit was open during fallback. |
| `persisted` | `true` only if a DB segment was served; `false` for yfinance-only responses (no write-back). |
| `data_as_of` | Newest merged bar time. |
| `dataset_hash` / `dataset_uri` | Set when `pin=1`, covering exactly the served bars regardless of provider. |
| `previous_bucket_time` | Set when the merged window is empty, as today. |
| `job_id` / `status` / `retry_after_seconds` | Never set for yfinance-covered ranges (no backfill). May be set when the whole range delegates to `auto` and is cold. |

### Example

```json
{
  "candles": [
    {"stock_id": 1, "bucket_time": "2026-11-03T03:45:00Z", "open": 1420.5, "high": 1425.0, "low": 1418.0, "close": 1423.1, "volume": 120345, "oi": 0, "is_adjusted": true, "is_filled": false}
  ],
  "source": "smart",
  "data_as_of": "2026-11-03T03:45:00Z",
  "partial": false,
  "persisted": false,
  "dataset_hash": "9f2c…",
  "dataset_uri": "datasets/9f2c….json"
}
```

---

## Status codes (delta)

| Code | When |
|---|---|
| `200` | Bars served (possibly `partial=true`). |
| `400 invalid_source` | `source` not in `{db,auto,upstox,smart,yfinance}`. |
| `422 unsupported_by_source` | `source=yfinance` and the tf/range is outside Yahoo coverage (e.g. `1s`, >60 d of 5m). |
| `503 candle_source_unavailable` | `source=yfinance` and the service is down; or Upstox unavailable after `smart` fallback. |
| `504 candle_source_timeout` | yfinance service or Upstox timed out. |

`source=smart` must never return `5xx` solely because yfinance failed; it falls back.

---

## Backtest integration

`data_source` gains `smart`:

| `data_source` | Engine sends | Preflight |
|---|---|---|
| `smart` (new default) | `source=smart` | Coverage check treats ranges inside Yahoo lookback as covered; no P2 backfill enqueued for them. Deep intraday gaps under-covered in DB still enqueue. |
| `auto` (legacy) | `source=auto` | Unchanged (DB-first). |
| `strict` | `source=db` | Unchanged (rejects under-covered runs). |

Pages that submit runs should default to `smart`; `auto` remains selectable.

---

## Paper integration

Paper warmup uses `smart` history (yfinance for recent/closed history, DB/Upstox for deep or `1s`). Live bar evaluation is unchanged: bars arrive from the Upstox WebSocket feed via `agg.BarClosed`. No paper table changes.

---

## Chart integration

The Angular chart service requests `source=smart`. For a range ending today, the API returns yfinance history plus an Upstox current-session tail; the client does not merge — the API already did. `merge-candles.ts` remains for live WS overlay and is unaffected.
