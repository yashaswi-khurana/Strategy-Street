# ADR 0008: Upstox Historical REST Rate-Limit Budget, Priority Queue & Nightly Backfill Math

## Status
Accepted

## Amendment History
- **2026-12-03 (SS-044):** Amended by [ADR 0032](0032-hybrid-db-upstox-serving.md) (SS-044 requested ADR 0029; renumbered to avoid collision). The 2 RPS limiter is unchanged, but its consumers now include DB-first `source=auto` reads, macro vendor-direct reads, synchronous/asynchronous write-back, 202 cold-backtest preparation, and the three backfill priorities. The read-through provider shares the backfill circuit breaker. DB-first reads reduce vendor consumption; only uncovered cold windows consume tokens.

## Context
Strategy Street ingests historical OHLCV candles from the Upstox v2 Historical Candle REST API across multiple concurrent callers: interactive chart/UI queries, paper-trading warmup jobs, and multi-year background backfills. Upstox enforces strict per-application rate limits and caps the date-range window returned by each historical request (for example, `1m` candles are capped at 1 month / 30 days per call).

Without a centralized rate-limit budget, priority scheduler, and deterministic normalization:
1. Uncoordinated callers (`net/http` clients scattered across packages) burst past Upstox's rate limit, triggering `429 Too Many Requests` storms and wasting capacity on redundant retries.
2. Large background backfills (hundreds of stocks × multi-year `1m` history) saturate the API connection and starve latency-sensitive UI chart loads or paper-trading warmups.
3. Conversely, strict priority without a starvation guard can indefinitely block background backfill jobs during busy market hours.
4. Retrying `401 Unauthorized` responses burns rate-limit tokens against an expired daily OAuth2 token (see [ADR 0007](0007-token-storage.md)).
5. Overlapping date-range windows or combining historical and intraday endpoints can emit duplicate candle timestamps, corrupting downstream indicators and storage.

## Decisions

### 1. Single Process-Wide 2 RPS Token Bucket (`rate.Limiter`)
- **Single REST Gateway**: `api/internal/upstox/historical` (`RESTClient`) is the sole package permitted to issue Upstox historical REST requests; no other package calls `net/http` for historical candles.
- **Process-Wide Limiter**: `api/cmd/api/main.go` wires a single `golang.org/x/time/rate.Limiter` configured at **2 requests per second** with burst `1` (`rate.NewLimiter(rate.Limit(2), 1)`). `time.Sleep`-based rate limiting is prohibited.
- **Budget Ceiling**:
  - **120 requests/minute** ($2 \times 60$)
  - **7,200 requests/hour** ($2 \times 3,600$)
  - **~43,200 requests per 6-hour overnight window** ($6 \times 7,200$, e.g. `21:00–03:00 IST` ahead of the `03:15 IST` daily token staleness check in ADR 0007)
  - **~172,800 requests per 24-hour day** ($24 \times 7,200$)

### 2. Nightly Backfill Math & Incremental Sync (SS-009)
Upstox constrains each historical API call by timeframe:

| Timeframe | Upstox `{unit}/{interval}` | Max Window per Call | Calls per 1 Year | Calls per 5 Years |
|---|---|---|---|---|
| `1s` | `seconds/1` | 1 day | ~252 trading days | ~1,260 trading days |
| `1m`–`30m` | `minutes/{1,5,10,15,30}` | 1 month (30 days) | 12 | 60 |
| `1h`, `3h` | `hours/{1,3}` | 3 months | 4 | 20 |
| `1d`, `15d` | `days/{1,15}` | 1 year | 1 | 5 |
| `1mo` | `months/1` | 5 years | 1 | 1 |
| `6mo`, `1y` | `months/{6,12}` | 10 years | 1 | 1 |

Because `1m` data is capped at **1 month (30 days) per request**, fetching $M$ months of `1m` history for $N$ stocks requires at least $N \times M$ requests (before retries, `1s` fills, or UI/paper traffic):
- **500 stocks × 12 months (1 year) of `1m`**: $500 \times 12 = 6,000$ requests ($\approx 50$ minutes at full 2 RPS).
- **500 stocks × 60 months (5 years) of `1m`**: $500 \times 60 = 30,000$ requests ($\approx 4.17$ hours at full 2 RPS — fits in a single 43,200-request overnight window only with minimal retries and no competing traffic).
- **500 stocks × 120 months (10 years) of `1m`**: $500 \times 120 = 60,000$ requests ($\approx 8.33$ hours at 2 RPS — **exceeds** the 43,200-request 6-hour overnight window and requires **multiple nights**).
- **Larger universes or `1s` backfills** (e.g. 2,000 NSE stocks × 36 months of `1m` = 72,000 requests, or `1s` history at ~252 calls/stock-year) also span multiple nights.

**Consequence for SS-008 vs. SS-009**: `RESTClient` (SS-008) performs **no database writes** and returns normalized `[]candles.Candle`. Because multi-year `1m` backfills across 500+ stocks exceed a single 6-hour overnight budget, **SS-009** must implement **incremental and resumable sync** (persisting per-instrument watermarks/progress so interrupted or multi-night backfills resume without re-fetching completed windows).

### 3. 3-Priority Deque & Starvation Guard
`NewClient` starts **3 worker goroutines** (`Config.Workers`, default `3`) draining **3 FIFO priority deques**:
1. **`P1UI`** (`p1_ui`): Interactive UI candle/chart requests — highest priority.
2. **`P2PaperWarmup`** (`p2_paper_warmup`): Paper-trading strategy warmup requests — medium priority.
3. **`P3Background`** (`p3_background`): Overnight and background historical backfills — lowest priority.

- **Strict Ordering**: Workers always dequeue from `P1UI` before `P2PaperWarmup`, and `P2PaperWarmup` before `P3Background`, ensuring interactive users and paper warmup are not blocked behind bulk backfills.
- **>60s Starvation Guard**: Before prioritizing `P1UI`/`P2PaperWarmup`, workers inspect the head of `P3Background`. If the oldest queued `P3Background` job has waited longer than `Config.StarvationAfter` (default **`60s`**), it is promoted and dispatched immediately so background jobs cannot starve indefinitely under continuous `P1UI`/`P2PaperWarmup` load.
- **Observability**: Queue depth (`upstox_queue_depth{priority}`), request outcomes (`upstox_requests_total{priority,outcome}`), and wait duration (`upstox_wait_duration_seconds`) are exported via `Metrics.PrometheusText()`.

### 4. Rate-Limit Consumers (Amended by ADR 0032)
Every vendor call still passes through the single `rate.Limiter(2, 1)`. The
consumers are:

| Consumer | Priority | When it consumes tokens |
|---|---|---|
| Chart `source=auto` hot/cold miss | `P1UI` | DB coverage incomplete for the requested window |
| Macro (`15d`–`1y`) vendor-direct | `P1UI` | DB CAGG coverage incomplete |
| Paper warmup / auto top-up | `P2PaperWarmup` | Strategy warmup or under-covered auto run |
| Cold backtest 202 preparation | `P2PaperWarmup` | `persist=1` range >62 days with incomplete DB coverage |
| Background backfill | `P3Background` | Scheduled gap fill (`make backfill`, auto top-up) |
| Cache hit | — | Never; the in-process window cache returns first |

DB-first serving is the primary budget protection: warm chart scrolls and warm
reruns issue **zero** vendor calls. The circuit breaker is shared with the
read-through provider, so a failing vendor pauses both paths after 5
consecutive errors for 60 seconds.

### 5. Retry Budget Consumption & Duplicate-Bar De-duplication
- **Every Attempt Consumes a Token**: Every HTTP attempt calls `limiter.Wait(ctx)` *before* sending the request. Retries are not free—each retry consumes 1 token from the 2 RPS budget.
- **Status-Specific Handling**:
  - **`401 Unauthorized`**: Fail fast on attempt 1 and return `ErrUnauthorized` immediately (1 token consumed, **0 retries**). Retrying a `401` wastes rate-limit budget until the daily token is refreshed via `/api/v1/admin/upstox/login` (ADR 0007).
  - **`429 Too Many Requests`**: Retry with exponential backoff (`BaseBackoff` default `500ms`) + jitter, capped at `MaxBackoff` (`30s`), up to `MaxAttempts` (`3`). After 3 failed attempts, return `ErrRateLimited` (consuming up to 3 tokens).
  - **`5xx` Upstream Errors**: Same exponential backoff + jitter up to `MaxAttempts` (`3`), returning `ErrUpstream` after 3 failed attempts.
  - **Context Cancellation**: When `ctx.Err() != nil`, return `ctx.Err()` immediately without consuming a retry token.
- **Duplicate-Bar De-duplication**:
  - Upstox candle arrays (`[timestamp, open, high, low, close, volume, oi]`) are normalized to UTC `BucketTime` with `Numeric` OHLC (`candles.Float64ToNumeric`), sorted **oldest-first**, and deterministically de-duplicated on `BucketTime` (**keeping the last** bar seen for a given timestamp).
  - Every de-duplicated bar increments `Metrics.DuplicateBarsTotal` (`upstox_duplicate_bars_total`), making overlapping window boundaries or intraday/historical merges observable without corrupting downstream series.

## Consequences

### Positive
- **Zero Rate-Limit Thrashing**: A single process-wide `rate.Limiter(2, 1)` guarantees the process never exceeds Upstox's 2 RPS ceiling regardless of caller concurrency.
- **Bounded Latency for Interactive & Paper Workloads**: `P1UI` and `P2PaperWarmup` preempt bulk backfills while the `>60s` starvation guard prevents indefinite `P3Background` starvation.
- **Budget Protection on Auth Expiry**: Fail-fast `401` handling avoids burning overnight/intraday tokens when the daily Upstox session expires.
- **Deterministic Candle Output**: Oldest-first sorting and last-wins `BucketTime` de-duplication insulate downstream persistence (SS-009) and charting from Upstox window-boundary overlaps.

### Negative / Trade-offs
- **Multi-Night Initial Backfills**: At 2 RPS (~43,200 requests per 6-hour overnight window), large multi-year `1m` universes (e.g., 500 stocks × 10 years = 60,000 requests, or broader NSE universes) cannot complete in a single night and depend on SS-009's incremental, resumable sync.
- **Shared Retry Cost**: Heavy `429` or `5xx` bursts consume up to 3× tokens per logical request, temporarily reducing effective backfill throughput.
- **Single-Process Scope**: The `rate.Limiter` is process-wide (`api/cmd/api/main.go`); running multiple API replicas against the same Upstox app key would exceed 2 RPS unless coordinated externally.
