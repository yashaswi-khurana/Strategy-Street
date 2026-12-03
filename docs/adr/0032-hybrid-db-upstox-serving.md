# ADR 0032: Hybrid TimescaleDB + Upstox Candle Serving

## Status
Accepted (SS-036–SS-044)

> **Numbering note:** SS-044 requested `ADR 0029`, but `0029-frontend-state.md`
> already occupies that number. To avoid duplicate ADRs this decision is filed
> as **0032**. All references point here.

## Context
Candles are requested by three different consumers with different latency and
completeness needs:

1. **Charts** scroll backwards window by window; repeated windows are common.
2. **Backtests** need up to five years of adjusted 1m history, including warmup.
3. **Paper/live** consumers need the newest session quickly and tolerate a
   bounded stale tail.

TimescaleDB is the system of record and already derives 5m–1y continuous
aggregates from `candles_1m`. Upstox remains the only source for history that
the database does not yet hold. Serving everything from the vendor would burn
the 2 RPS budget (ADR 0008); serving everything from the DB would return empty
or stale ranges for cold windows. The system therefore needs an explicit hybrid
policy rather than an implicit provider preference.

## Decision

### 1. Four source modes
`GET /api/v1/candles/{symbol}` accepts `source`:

| Mode | Behaviour | Status |
|---|---|---|
| `db` | TimescaleDB only. Empty windows return `previous_bucket_time`; no vendor call. | Implemented |
| `auto` (default) | DB-first; vendor only for ranges the DB cannot cover. Degrades to DB-only when the shared circuit is open. | Implemented |
| `upstox` | Vendor only; `persist=1` writes 1m bars back synchronously. | Implemented |
| `pin` | Read a content-addressed pinned dataset (`source=pin&hash=...`). | **Design only** (ADR 0031); not accepted by the current parser |

`adjust=1` applies corporate-action factors to the served bars. `persist=1`
requests durability; chart calls use the bounded async write-back queue.

### 2. Request flow

```mermaid
flowchart TD
  C["Client: chart / backtest"] --> H["GET /api/v1/candles/:symbol"]
  H --> V{"validate source / tf / range / pin"}
  V -->|invalid| E["400 / 404 / 503"]
  V --> CACHE["TTL window cache<br/>(symbol, tf, from, to, source, adjust, persist)<br/>LRU + single-flight"]
  CACHE -->|hit| R["200 cached bars"]
  CACHE -->|miss| S{"source"}
  S -->|db| DB["TimescaleDB range"]
  S -->|upstox| VEND["Upstox historical client<br/>(2 RPS shared)"]
  S -->|auto| HOT{"inside hot tail?"}
  HOT -->|yes| COV{"DB coverage complete?"}
  COV -->|yes| DB
  COV -->|no| VEND
  HOT -->|no, cold| COLD{"DB coverage complete?"}
  COLD -->|yes| DB
  COLD -->|no| VEND
  VEND --> WB["persist=1: sync upsert 1m<br/>else async write-back queue"]
  WB --> REF["explicit CAGG refresh<br/>5m → 1y"]
  DB --> RESP["200 bars + source/data_as_of"]
  VEND --> RESP
  VEND -->|failure| CB{"shared circuit"}
  CB -->|open| DEG["auto: DB-only<br/>partial=true, degraded"]
  CB -->|closed| ERR["502/503"]
  DEG --> RESP
```

- **Initial chart load:** usually falls inside the hot tail; the DB serves it and
  the frontend subscribes to `/ws/market-stream` for live bars.
- **Scroll-back:** `auto` serves covered windows from the DB. Uncovered windows
  go to the vendor and are written back. The cache coalesces repeats.
- **Backtest:** the engine requests `source=auto|db`, `persist=1`, `adjust=1`,
  `pin=1`. Cold ranges over 62 days that the DB does not cover return **202**
  with `job_id`/`partial=true`; a P2 backfill is queued and the engine polls
  with backoff until covered or its data-prep budget expires (300s).
- **Macro timeframes (`15d`, `1mo`, `6mo`, `1y`):** permanent CAGGs are served
  when covered. When a window is not covered, `auto` asks the vendor directly
  for that macro timeframe rather than rebuilding a synthetic 1m history.
- **Cold backtest top-up:** DB-first; missing cold coverage is fetched from the
  vendor and persisted as 1m, then CAGGs are refreshed explicitly.

### 3. Hot tail
`CANDLE_AUTO_HOT_TAIL` (default `168h` / 7 days) separates the recent DB tail
from cold history. Inside the hot tail, the DB is trusted only when its min/max
coverage satisfies the timeframe tolerance; otherwise the vendor fills the tail.

### 4. Write-back and CAGG refresh
- `persist=1` (backtests) writes 1m bars synchronously and then refreshes the
  CAGG hierarchy; failures are logged and the response is marked not persisted.
- Chart scrolls use the bounded async queue
  (`CANDLE_WRITEBACK_WORKERS=2`, `QUEUE_SIZE=256`, `TIMEOUT=2m`).
- Only `candles_1m` is written. `IsWritable()` forbids direct writes to 5m–1y;
  explicit `refresh_continuous_aggregate` calls materialize the derived views.
- The provider cache is in-process: `CANDLE_CACHE_TTL` default `30s`,
  `CANDLE_CACHE_MAX_ENTRIES` default `512`; identical concurrent misses are
  single-flighted.

### 5. Retention
Raw retention is bounded so storage does not grow without limit:

| Relation | Retention | Notes |
|---|---|---|
| `candles_1m` | **1825 days (5 years)** | Maximum backtest/warmup lookback; write-back source |
| `candles_1s` | **35 days** | Replay/debug only; never backfilled |
| `candles_5m`–`candles_1y` | Permanent | Derived CAGGs; compression policies unchanged |

See ADR 0004 and migration `0019_retention_extend` for the authoritative table.

### 6. Adjustment
Stored 1m bars are raw (`is_adjusted=false`). `adjust=1` applies the cumulative
corporate-action factor at read time, matching `adjusted_candles()` and the Go
`AdjustBars` parity helper. Factors are keyed by ex-date; volume and OI are not
adjusted. This keeps historical backtests comparable across splits/bonuses
without duplicating 1m rows per adjustment version.

### 7. Dataset pinning
When `pin=1`, served bars are hashed canonically over
`bucket_time|open|high|low|close|volume|oi` and stored once at
`datasets/{sha256}.json`. The response carries `dataset_hash`/`dataset_uri`;
backtest results persist `dataset_hash`, `dataset_uri`, `data_as_of`, and
`data_source`. A future `source=pin&hash=...` replay mode is specified in
ADR 0031 but is not enabled.

### 8. Circuit breaker and degradation
The read-through vendor provider and the backfill scheduler share one circuit
breaker (5 consecutive failures → 60s open). When open:

- `source=auto` serves DB-only, sets `partial=true`/`degraded`, logs, and
  increments `candles_requests_total{outcome="degraded"}`.
- `source=upstox` returns 503 `candle_source_unavailable`.
- No path returns 500 for an upstream vendor failure.

## Consequences

### Positive
- Warm charts scroll without vendor traffic; repeated windows are cache hits.
- Cold backtests are DB-first and top up only the gaps they need.
- Vendor spend is bounded by the shared 2 RPS limiter and circuit breaker.
- Five years of 1m history supports adjustment rebuilds and long backtests.
- Pinned datasets make a stored result reproducible from its `dataset_hash`.

### Negative / Trade-offs
- Cold ranges can take multiple poll cycles and a 202/`partial` phase.
- Cache TTLs delay visibility of newly backfilled bars by up to 30s.
- Macro windows may be fetched directly at the macro timeframe, so their vendor
  cost differs from rebuilding from 1m.
- The 5-year 1m retention requires capacity planning; pinned datasets add
  content-addressed blob storage.
- `source=pin` remains a design only until replay is implemented.
