# Metrics Catalogue

All services expose Prometheus text-format metrics on `GET /metrics`:
- **Go API (`api`)**: `:8080/metrics` (includes Go runtime, HTTP, DB pool, Upstox feed/historical, aggregator, writer, backfill, queue, WebSocket, and paper trading metrics)
- **Python Engine (`engine`)**: `:9101/metrics` (configurable via `ENGINE_METRICS_PORT`)

Candle serving modes, caching, circuit breaking and retention are described in
[ADR 0032](../adr/0032-hybrid-db-upstox-serving.md).

## Ingestion & Market Data

| Metric | Type | Labels | Service | Description | Alert / Threshold |
|---|---|---|---|---|---|
| `upstox_token_valid` | gauge | — | `api` | Whether Upstox OAuth token is valid (`1`) or expired/missing (`0`) | `== 0` -> `UpstoxTokenExpired` |
| `upstox_feed_connected` | gauge | — | `api` | Live Upstox market feed WebSocket state (`1=up`, `0=down`) | `== 0` for >2m in session -> `FeedDisconnectedInSession` |
| `upstox_feed_reconnects_total` | counter | — | `api` | Total feed WebSocket reconnect attempts | Spike indicates upstream instability |
| `upstox_feed_malformed_frames_total` | counter | — | `api` | Malformed protobuf frames received from feed | >0/min |
| `upstox_feed_ticks_total` | counter | `mode` | `api` | Total ticks received by feed mode | Drop to 0 in session |
| `upstox_feed_lag_ms` | histogram | `le` | `api` | Tick arrival lag in milliseconds (p50/p95) | p95 > 500 ms |
| `agg_ticks_in_total` | counter | — | `api` | Ticks ingested by the bar aggregator | — |
| `agg_dropped_ticks_total` | counter | — | `api` | Ticks dropped outside NSE market hours | — |
| `agg_late_dropped_total` | counter | — | `api` | Late ticks dropped after bucket close | — |
| `agg_bars_closed_total` | counter | `tf` | `api` | Closed bars emitted per timeframe | Missing >5% vs expected -> `BarsMissingHigh` |
| `marketdata_bars_expected_total` | counter | `tf` | `api` | Expected closed bars per timeframe in active NSE sessions | Denominator for missing-bar ratio |
| `writer_queue_depth` | gauge | `tf` | `api` | Queued closed bars waiting to flush | Sustained > 1000 |
| `writer_dropped_1s_total` | counter | — | `api` | 1s bars dropped due to writer backpressure | >0 |
| `writer_bars_written_total` | counter | `tf` | `api` | Total bars persisted to TimescaleDB | — |
| `writer_flush_errors_total` | counter | — | `api` | Failed batch flushes to TimescaleDB | >0 |
| `writer_flush_latency_ms` | histogram | `le` | `api` | Batch flush latency in milliseconds | p95 > 250 ms |
| `candles_write_duration_seconds` | histogram | `le` | `api` | Candle batch write latency in seconds | p95 > 0.25 s |
| `candles_rollup_mismatch_total` | counter | — | `api` | Go rollup/adjustment parity mismatches vs TimescaleDB CAGGs/`adjusted_candles()` | `> 0` |
| `candles_writeback_bars_total` | counter | — | `api` | 1m vendor bars persisted by read-through write-back | — |
| `candles_writeback_refresh_seconds` | histogram | `le` | `api` | Explicit CAGG refresh latency after write-back | p95 > 5 s |
| `candles_writeback_skipped_total` | counter | — | `api` | Write-back attempts skipped by retention/queue/shutdown | `> 0` |
| `candles_requests_total` | counter | `source`, `outcome` | `api` | Candle endpoint requests by source and outcome (`success`, `partial`, `degraded`, `preparing`, `error`, `circuit_open`) | Degraded/error ratio >5% -> `CandleVendorErrorRateHigh` |
| `candles_fetch_seconds` | histogram | `source`, `tf`, `le` | `api` | Provider/cache fetch latency per source and timeframe | p95 > 2s -> `CandleFetchLatencyHigh` |
| `candles_partial_total` | counter | — | `api` | Candle responses served with `partial=true` | >10% -> `CandlePartialRateHigh` |
| `candles_cache_hits_total` | counter | — | `api` | Short-lived window cache hits | Hit rate <20% -> `CandleCacheHitRateLow` |
| `dataset_pin_total` | counter | — | `api` | Candle datasets pinned to content-addressed blob storage | — |
| `candles_cagg_refresh_lag_seconds` | gauge | — | `api` | Newest 1m bar minus newest 5m CAGG bar, sampled every 30s | >300s -> `CAGGCRefreshLagHigh` |

## Historical Backfill

| Metric | Type | Labels | Service | Description | Alert / Threshold |
|---|---|---|---|---|---|
| `backfill_queue_depth` | gauge | — | `api` | Pending/running backfill jobs | >0 with 0 progress -> `BackfillStalled` |
| `backfill_rate_limit_utilisation` | gauge | — | `api` | Utilisation ratio (`0..1`) of the 2 RPS Upstox historical limiter | Sustained 1.0 |
| `backfill_jobs_total` | counter | `status` | `api` | Backfill jobs by outcome (`pending`, `running`, `completed`, `failed`) | — |
| `backfill_gaps_filled_total` | counter | — | `api` | Total candle gaps filled | — |
| `backfill_bars_written_total` | counter | — | `api` | Total bars written by backfill | — |
| `backfill_circuit_open_total` | counter | — | `api` | Times the backfill circuit breaker opened | >0 |
| `upstox_historical_queue_depth` | gauge | `priority` | `api` | Priority scheduler queue depth (`p1`, `p2`, `p3`) | — |
| `upstox_historical_requests_total` | counter | `priority`, `outcome` | `api` | Historical REST calls by priority & outcome | — |
| `upstox_historical_duplicate_bars_total` | counter | — | `api` | Duplicate bars deduplicated during normalization | — |

## Backtest Queue & Python Engine

| Metric | Type | Labels | Service | Description | Alert / Threshold |
|---|---|---|---|---|---|
| `strategy_street_queue_depth` | gauge | — | `api` | Pending jobs in Redis `jobs:backtest` stream | Sustained growth |
| `strategy_street_queue_in_flight` | gauge | — | `api` | In-flight backtest jobs across workers | — |
| `strategy_street_queue_failures_total` | counter | — | `api` | Failed / dead-lettered backtest jobs | Failure rate >10% -> `JobFailureRateHigh` |
| `strategy_street_queue_job_duration_seconds` | histogram | `le` | `api` | End-to-end job execution duration | p95 > 10 s |
| `engine_up` | gauge | — | `engine` | Python engine worker liveness (`1=up`, `0=down`) | `== 0` |
| `engine_jobs_in_flight` | gauge | — | `engine` | Jobs currently executing in this worker | — |
| `engine_jobs_completed_total` | counter | — | `engine` | Backtest jobs completed by this worker | — |
| `engine_jobs_failed_total` | counter | — | `engine` | Backtest jobs failed in this worker | Failure rate >10% -> `JobFailureRateHigh` |
| `engine_job_duration_avg_seconds` | gauge | — | `engine` | Rolling average job duration in seconds | — |
| `engine_sandbox_timeouts_total` | counter | — | `engine` | Strategy sandbox execution timeouts | >0 |
| `engine_queue_depth` | gauge | — | `engine` | Redis stream depth observed by worker | — |

## Paper Trading & Risk

| Metric | Type | Labels | Service | Description | Alert / Threshold |
|---|---|---|---|---|---|
| `paper_fills_total` | counter | — | `api` | Simulated paper trading fills executed | — |
| `paper_skips_total` | counter | — | `api` | Bars skipped (warmup/market closed) | — |
| `paper_timeouts_total` | counter | — | `api` | Strategy evaluation timeouts | >0 |
| `paper_risk_breaches_total` | counter | — | `api` | Risk guard breaches triggered | Any breach triggers review |
| `paper_bar_to_ledger_duration_seconds` | histogram | `le` | `api` | Latency from bar close to ledger persistence | p95 < 0.4 s (CI budget) |
| `paper_determinism_replay_failures_total` | counter | — | `api` | Determinism replay mismatches detected | `> 0` -> `PaperDeterminismReplayFailure` (PAGING) |

## WebSocket Fan-Out, API & Database Pool

| Metric | Type | Labels | Service | Description | Alert / Threshold |
|---|---|---|---|---|---|
| `ws_clients_connected` | gauge | — | `api` | Active `/ws/market-stream` clients | — |
| `ws_dropped_frames_total` | counter | `type` | `api` | Frames dropped due to slow WS clients | >0 in load test |
| `ws_broadcast_duration_seconds` | histogram | `le` | `api` | WS fan-out broadcast latency | p95 < 0.05 s (CI budget) |
| `http_requests_total` | counter | `method`, `route`, `status` | `api` | Total HTTP requests | 5xx rate > 1% |
| `http_request_duration_seconds` | histogram | `method`, `route`, `le` | `api` | HTTP request latency | p95 < 0.15 s at 50 rps |
| `db_pool_acquired_conns` | gauge | — | `api` | Acquired `pgxpool` connections | `acquired / max > 0.85` |
| `db_pool_idle_conns` | gauge | — | `api` | Idle `pgxpool` connections | — |
| `db_pool_max_conns` | gauge | — | `api` | Maximum configured `pgxpool` connections | — |
| `db_pool_total_conns` | gauge | — | `api` | Total `pgxpool` connections | — |
| `db_pool_acquire_wait_seconds_total` | counter | — | `api` | Cumulative wait time acquiring DB connections | Rising rate |
| `db_disk_usage_ratio` | gauge | — | `api` | Database volume disk usage ratio (`0..1`) | `> 0.80` -> `DatabaseDiskHigh` |

## Candle Cache

The API keeps a short-lived in-process LRU for candle windows keyed by
`(symbol, tf, from, to, source, adjust, persist)`, with per-key single-flight.
- `CANDLE_CACHE_TTL` default `30s` (`0` disables the cache).
- `CANDLE_CACHE_MAX_ENTRIES` default `512`.
- Repeated scrolls over the same window produce zero vendor calls and increment
  `candles_cache_hits_total`.
