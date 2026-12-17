# Strategy Street Operations Runbook

This runbook covers incident response for every Prometheus alert in `deploy/observability/prometheus/alerts.yml` plus operational maintenance drills.

Every playbook follows: **Symptoms -> Diagnosis -> Remediation -> Verification**.

---

## 1. Token Re-Auth at 03:30 IST {#token-expired}

**Alert:** `UpstoxTokenExpired` (`upstox_token_valid == 0` for >1m)

### Symptoms
- Alert `UpstoxTokenExpired` fires after 03:30 IST daily Upstox token expiry.
- `/status` UI shows `Upstox Auth: degraded (expired)`.
- Live feed and historical backfill fail with `401 Unauthorized`.

### Diagnosis
```bash
make doctor
curl -s http://localhost:8080/readyz | jq .
```

### Remediation
1. Open the Settings UI (`/settings`) or navigate directly to `http://localhost:8080/auth/upstox/login` in a browser.
2. Complete the Upstox OAuth2 login flow; the callback stores the encrypted token in `upstox_tokens`.
3. Restart `api` only if `TokenSource` does not pick up the refreshed token within 15s:
   ```bash
   docker compose -f deploy/docker-compose.yml restart api
   ```

### Verification
```bash
curl -s http://localhost:8080/readyz | jq .upstox   # expects "valid"
curl -s http://localhost:8080/metrics | grep upstox_token_valid  # expects 1
```

---

## 2. Live Feed Outage {#feed-outage}

**Alert:** `FeedDisconnectedInSession` (`upstox_feed_connected == 0` for >2m)

### Symptoms
- `/status` or chart header shows `WS: degraded`.
- `upstox_feed_connected` is `0` during NSE session (09:15–15:30 IST).

### Diagnosis
```bash
curl -s http://localhost:8080/metrics | grep -E "upstox_feed|upstox_token_valid"
docker compose -f deploy/docker-compose.yml logs --tail=100 api | grep -i feed
```

### Remediation
1. Verify `upstox_token_valid == 1`. If `0`, follow [Token Re-Auth](#token-expired).
2. Check upstream Upstox WebSocket reachability and restart `api` if the reconnect loop is stuck:
   ```bash
   docker compose -f deploy/docker-compose.yml restart api
   ```
3. Once reconnected, trigger gap backfill for the outage window (see [Bars Missing](#bars-missing)).

### Verification
```bash
curl -s http://localhost:8080/metrics | grep upstox_feed_connected  # expects 1
```

---

## 3. Missing Bars > 5% in Last 15m {#bars-missing}

**Alert:** `BarsMissingHigh`

### Symptoms
- `agg_bars_closed_total{tf="1m"}` trails `marketdata_bars_expected_total{tf="1m"}` by >5%.

### Diagnosis
```bash
curl -s http://localhost:8080/metrics | grep -E "agg_bars_closed_total|marketdata_bars_expected_total|writer_flush_errors_total"
```

### Remediation
1. Check `writer_flush_errors_total` and TimescaleDB health.
2. Backfill the affected date/symbol range:
   ```bash
   make backfill --all --tf=1m --from=$(date +%Y-%m-%d)
   ```

### Verification
```bash
make tf-verify
```

---

## 4. Backfill Stall {#backfill-stalled}

**Alert:** `BackfillStalled` (`backfill_queue_depth > 0` and `increase(backfill_bars_written_total[10m]) == 0`)

### Symptoms
- Historical chart gaps remain unfilled; `backfill_circuit_open_total` may be >0.

### Diagnosis
```bash
curl -s http://localhost:8080/metrics | grep -E "backfill_|upstox_historical_"
psql "$DATABASE_URL" -c "SELECT status, count(*) FROM backfill_jobs GROUP BY status;"
```

### Remediation
1. Verify Upstox token validity (`upstox_token_valid == 1`).
2. If circuit breaker tripped due to transient 429/5xx, wait 60s or restart `api` to reset the circuit breaker.
3. Re-queue failed jobs if needed:
   ```bash
   psql "$DATABASE_URL" -c "UPDATE backfill_jobs SET status='PENDING' WHERE status='FAILED';"
   ```

### Verification
```bash
curl -s http://localhost:8080/metrics | grep backfill_bars_written_total
```

---

## 5. Backtest Job Failure Rate > 10% {#job-failure-rate-high}

**Alert:** `JobFailureRateHigh`

### Symptoms
- Backtest runs finish with `COMPLETED_WITH_ERRORS` or `FAILED`.
- `strategy_street_queue_failures_total` or `engine_jobs_failed_total` rises.

### Diagnosis
```bash
docker compose -f deploy/docker-compose.yml logs --tail=100 engine
redis-cli -u "$REDIS_URL" XLEN jobs:dead
```

### Remediation
1. Inspect dead-lettered payloads in `jobs:dead` (`redis-cli XRANGE jobs:dead - + COUNT 5`).
2. If caused by sandbox image or OOM, rebuild sandbox image (`make sandbox-image`) and restart `engine`:
   ```bash
   docker compose -f deploy/docker-compose.yml restart engine
   ```

### Verification
```bash
curl -s http://localhost:9101/metrics | grep engine_
```

---

## 6. Paper Trading Determinism Divergence (PAGING) {#paper-divergence}

**Alert:** `PaperDeterminismReplayFailure` (`increase(paper_determinism_replay_failures_total[15m]) > 0`)

### Symptoms
- **PAGING alert**: Live paper ledger diverged from deterministic replay; displayed paper PnL is untrusted.

### Diagnosis & Response (Freeze -> Replay -> Diff)
1. **Freeze** all active paper deployments immediately:
   ```bash
   for id in $(psql "$DATABASE_URL" -tAc "SELECT id FROM paper_deployments WHERE status='ACTIVE';"); do
     curl -s -X POST "http://localhost:8080/api/v1/paper-trading/deployments/$id/pause"
   done
   ```
2. **Replay** the deterministic fixture and deployment ledger:
   ```bash
   make replay-fixtures
   ```
3. **Diff** `paper_ledger_events` (`seq`, `event_hash`, `payload`) against the replay output:
   ```bash
   psql "$DATABASE_URL" -c "SELECT deployment_id, seq, event_type, event_hash FROM paper_ledger_events ORDER BY deployment_id, seq DESC LIMIT 20;"
   ```

### Remediation
1. Identify the non-deterministic input (clock, floating-point rounding, out-of-order bar).
2. Fix the root cause, verify `make replay-fixtures` passes, then resume deployments.

### Verification
```bash
make replay-fixtures
```

---

## 7. Postgres Disk Full (> 80% of budget) {#postgres-disk-full}

**Alert:** `DatabaseDiskHigh` (`db_disk_usage_ratio > 0.80` for 5m)

`db_disk_usage_ratio` is `pg_database_size(current_database()) / DB_DISK_BUDGET_BYTES`. `DB_DISK_BUDGET_BYTES` is read by the API at startup and defaults to **50 GiB** (`53687091200`) when unset. Set it to the Postgres volume size or quota (not the total size of a shared host disk); the alert threshold is **80% of that budget for 5 minutes**, so the default budget alerts at ~40 GiB.

### Symptoms
- `db_disk_usage_ratio > 0.80` for 5 minutes; writes slow down or fail with `No space left on device`.
- The ratio can be high because the database grew, or because `DB_DISK_BUDGET_BYTES` is set lower than the real volume size.

### Diagnosis
```bash
df -h /mnt/harddrive/strategystreet-pgdata
docker compose -f deploy/docker-compose.yml exec api printenv DB_DISK_BUDGET_BYTES || echo "unset -> default 50 GiB"
psql "$DATABASE_URL" -c "SELECT hypertable_name, pg_size_pretty(hypertable_size(format('%I', hypertable_name))) FROM timescaledb_information.hypertables ORDER BY hypertable_size(format('%I', hypertable_name)) DESC;"
du -sh "${ARTIFACT_DIR:-/tmp/strategy-street-artifacts}/datasets" 2>/dev/null || true
```
Pinned datasets are content-addressed and deduped; a large `datasets/` directory is expected after many distinct backtest windows.
Confirm the raw retention jobs carry the SS-035 horizons:
```bash
psql "$DATABASE_URL" -c "SELECT job_id, application_name, config->>'drop_after' AS drop_after FROM timescaledb_information.jobs WHERE proc_name = 'policy_retention' ORDER BY application_name;"
# expects candles_1m = 1825 days, candles_1s = 35 days
```

### Remediation
1. Verify TimescaleDB compression & retention jobs ran (see [Compression Job Failure](#compression-job-failure)). Do **not** shorten the 1m/1s retention as a disk fix: 1825 days / 35 days are required for 5-year backtests and corporate-action write-back.
2. Manually compress uncompressed chunks older than the 30-day policy:
   ```bash
   psql "$DATABASE_URL" -c "SELECT compress_chunk(c, if_not_compressed => true) FROM show_chunks('candles_1m', older_than => INTERVAL '30 days') c;"
   ```
3. Reclaim dead tuple space if needed (`VACUUM ANALYZE`).
4. If the volume is genuinely undersized, expand it or correct `DB_DISK_BUDGET_BYTES` to the real quota and restart `api`. Never raise the budget just to silence the alert without adding capacity.

### Verification
```bash
curl -s http://localhost:8080/metrics | grep db_disk_usage_ratio   # expects < 0.80
psql "$DATABASE_URL" -c "SELECT application_name, config->>'drop_after' FROM timescaledb_information.jobs WHERE proc_name = 'policy_retention' ORDER BY application_name;"
```

---

## 8. Timescale Compression Job Failure {#compression-job-failure}

### Symptoms
- Uncompressed chunks accumulate on `candles_1m` / `candles_1s`; disk usage grows faster than expected.

### Diagnosis
```bash
psql "$DATABASE_URL" -c "SELECT job_id, application_name, last_run_status, total_failures FROM timescaledb_information.job_stats;"
```

### Remediation
```bash
psql "$DATABASE_URL" -c "CALL run_job(<job_id>);"
```

### Verification
```bash
psql "$DATABASE_URL" -c "SELECT job_id, last_run_status FROM timescaledb_information.job_stats WHERE job_id = <job_id>;"
```

---

## 9. Migration Rollback {#migration-rollback}

### Symptoms
- A newly applied migration causes API startup failure or dirty `schema_migrations`.

### Diagnosis
```bash
make migrate-status
```

### Remediation
1. Roll back 1 migration step:
   ```bash
   make migrate-down
   ```
2. If `schema_migrations` is marked `dirty`, fix the partial DDL manually, force the previous clean version, and re-run:
   ```bash
   migrate -path db/migrations -database "$DATABASE_URL" force <previous_version>
   ```

### Verification
```bash
make migrate-status
make doctor
```

---

## 10. Kill-Switch Incident {#kill-switch-incident}

### Symptoms
- A paper deployment transitioned to `KILLED` unexpectedly (`paper_risk_breaches_total` incremented).

### Diagnosis
```bash
psql "$DATABASE_URL" -c "SELECT id, status, kill_reason, killed_at FROM paper_deployments WHERE status='KILLED' ORDER BY killed_at DESC LIMIT 10;"
psql "$DATABASE_URL" -c "SELECT deployment_id, rule_name, detail, created_at FROM risk_events ORDER BY created_at DESC LIMIT 20;"
```

### Remediation
- `KILLED` is terminal by design (ADR-0025). Create a new deployment after reviewing the risk breach in `risk_events` and adjusting `risk_config`.

### Verification
```bash
curl -s http://localhost:8080/api/v1/paper-trading/summary | jq .
```

---

## 11. On-Call Escalation {#on-call-escalation}

1. **Primary On-Call**: Acknowledge alert in Slack `#strategy-street-alerts` within 10 minutes.
2. **Escalation**: If a `severity: page` alert (`PaperDeterminismReplayFailure`, `DatabaseDiskHigh`) is unresolved after 30 minutes, escalate to the Platform Lead and freeze all `ACTIVE` paper deployments.

---

## 12. Backup & Restore Drill {#backup-and-restore-drill}

Run the automated end-to-end drill quarterly and before every release:

```bash
make restore-drill
```

`scripts/backup-restore-drill.sh` dumps the live database with `pg_dump --format=custom`, boots a fresh `timescale/timescaledb:2.15.3-pg16` container, restores with `pg_restore`, and asserts that `candles_1m` and `paper_ledger_events` counts match exactly.

---

## 13. Continuous Aggregate Repair {#cagg-repair}

### Symptoms
- 5m–1y charts disagree with 1m data or `make tf-verify` reports mismatches.
- `candles_cagg_refresh_lag_seconds > 300` or a bulk 1m import/backfill just finished.
- A CAGG refresh failed or was interrupted.

### Diagnosis
- Check the raw/CAGG max timestamps and the refresh-lag metric (see [CAGG Refresh Lag High](#cagg-refresh-lag)).
- Confirm the affected views with `make tf-verify`.

### Remediation

Run `make cagg-repair` after bulk 1m imports/backfills, after a failed or interrupted CAGG refresh, after applying migration `0025_add_3m_timeframe` to an existing database (`TF=3m`), or before changing raw retention (for example the SS-035 retention migration) so every aggregate is fully materialized first.

The command:
- Refreshes only continuous aggregates; it never writes to a CAGG directly and never deletes or rewrites `candles_1m`.
- Refreshes in hierarchy order: `3m`, `5m`, `10m`, `15m`, `30m`, `1h`, `3h`, `1d`, `15d`, `1mo`, `6mo`, `1y`, one time chunk at a time (`--chunk-days`, default 30) to keep memory bounded.
- Pads each view's refresh window by one bucket on both sides. TimescaleDB will not materialize a partially covered bucket, so macro views may refresh slightly beyond the requested `--from`/`--to` range.
- Is idempotent. If it stops, re-run the **same range** to resume; no checkpoint file is needed.

### Usage

```bash
# Preview the exact CALLs without writing anything
make cagg-repair FROM=2024-01-01 TO=2024-12-31 DRY_RUN=1

# Repair a full year, all active stocks
make cagg-repair FROM=2024-01-01 TO=2024-12-31

# One stock, 7-day chunks
make cagg-repair FROM=2024-01-01 TO=2024-12-31 SYMBOL=TCS CHUNK_DAYS=7

# Only daily and yearly aggregates (1d is added automatically as the parent)
make cagg-repair FROM=2024-01-01 TO=2024-12-31 TF=1d,1y
```

Equivalent direct invocation:

```bash
cd api && go run ./cmd/cagg-repair \
  --from=2024-01-01 --to=2024-12-31 --symbol=TCS --dry-run
```

`--from` defaults to the earliest 1m bar in scope and `--to` defaults to the latest. A date-only `--to` is inclusive (it becomes the next IST midnight); RFC3339 bounds are exact. `--symbol` defaults to all active stocks.

> **Important:** TimescaleDB's `refresh_continuous_aggregate` operates on the whole hypertable for a time window; it has no stock filter. `--symbol` scopes validation and the `rows_before/rows_after` logging to one stock, but every stock's rows in that window are refreshed. Never try to emulate a per-stock refresh by writing to the CAGG directly.

### Verification

```bash
# The command logs rows_before/rows_after for --symbol runs.
# Spot-check that aggregates exist after a repair:
psql "$DATABASE_URL" -c "SELECT count(*) FROM candles_1d WHERE stock_id = (SELECT id FROM stocks WHERE symbol='TCS') AND bucket_time >= '2024-01-01' AND bucket_time < '2025-01-01';"

# Full multi-timeframe correctness check for one stock:
make tf-verify
```

Do **not** put this work in a migration and do not run it as part of the write-back path.

---

## 14. Candle Vendor Error Rate High {#candle-vendor-errors}

**Alert:** `CandleVendorErrorRateHigh`

### Symptoms
- `candles_requests_total{outcome=~"error|degraded|circuit_open"}` rises.
- Charts show partial data; backfills stall.

### Diagnosis
```bash
curl -s http://localhost:8080/metrics | grep -E 'upstox_historical_requests_total|candles_requests_total'
make doctor
```

### Remediation
1. Re-authenticate Upstox if `upstox_token_valid == 0` (see `#token-expired`).
2. Confirm the shared circuit breaker is open via `backfill_circuit_open_total`.
3. Inspect historical client logs for `unauthorized`, `rate_limited`, or `upstream_error`.

### Verification
```bash
curl -s http://localhost:8080/metrics | grep 'upstox_historical_requests_total'
curl -s http://localhost:8080/metrics | grep 'candles_requests_total'
```
Vendor error ratio should fall below 5% for 5m and no `outcome="error"` growth remains.

---

## 15. Candle Fetch Latency High {#candle-fetch-latency}

**Alert:** `CandleFetchLatencyHigh`

### Symptoms
- p95 `candles_fetch_seconds` exceeds 2s; chart scrolling feels slow.

### Diagnosis
```bash
curl -s http://localhost:8080/metrics | grep 'candles_fetch_seconds'
curl -s http://localhost:8080/metrics | grep 'candles_cache_hits_total'
```

### Remediation
1. Raise `CANDLE_CACHE_TTL` if repeated windows miss.
2. Check DB coverage; cold ranges intentionally hit vendor/backfill.
3. Inspect Upstox latency and the 2 RPS limiter queue.

### Verification
```bash
curl -s http://localhost:8080/metrics | grep 'candles_fetch_seconds'
```
p95 should return under 2s for 5m; cache-hit latency should be sub-millisecond.

---

## 16. Candle Partial Rate High {#candle-partial-rate}

**Alert:** `CandlePartialRateHigh`

### Symptoms
- More than 10% of candle responses have `partial=true`.
- `source=auto` is serving DB-only after vendor failures.

### Diagnosis
```bash
curl -s http://localhost:8080/metrics | grep -E 'candles_partial_total|candles_requests_total|backfill_circuit_open_total'
```

### Remediation
1. Fix the vendor/token issue; the circuit closes after a success.
2. Verify DB coverage for the requested ranges.
3. Check the runbook `#candle-vendor-errors`.

### Verification
```bash
curl -s http://localhost:8080/metrics | grep -E 'candles_partial_total|candles_requests_total'
```
Partial rate should fall below 10% over 5m.

---

## 17. CAGG Refresh Lag High {#cagg-refresh-lag}

**Alert:** `CAGGCRefreshLagHigh`

### Symptoms
- `candles_cagg_refresh_lag_seconds > 300`; 5m charts trail live 1m data.

### Diagnosis
```bash
psql "$DATABASE_URL" -c "SELECT max(bucket_time) FROM candles_1m; SELECT max(bucket_time) FROM candles_5m;"
curl -s http://localhost:8080/metrics | grep candles_writeback_refresh_seconds
```

### Remediation
1. Run `make cagg-repair FROM=... TO=...` for the affected window.
2. Check Timescale refresh policy jobs (`timescaledb_information.job_stats`).
3. Verify write-back persistence is not skipping bars.

### Verification
```bash
psql "$DATABASE_URL" -c "SELECT max(bucket_time) FROM candles_1m; SELECT max(bucket_time) FROM candles_5m;"
curl -s http://localhost:8080/metrics | grep candles_cagg_refresh_lag_seconds
```
Lag should fall below 300s; the 5m max should track the 1m max within one bucket.

---

## 18. Candle Cache Hit Rate Low {#candle-cache-hit-low}

**Alert:** `CandleCacheHitRateLow`

### Symptoms
- Repeated identical scroll windows still call the vendor.

### Diagnosis
```bash
curl -s http://localhost:8080/metrics | grep -E 'candles_cache_hits_total|candles_requests_total'
```

### Remediation
1. Confirm `CANDLE_CACHE_TTL` is non-zero (default `30s`).
2. Check `CANDLE_CACHE_MAX_ENTRIES`; LRU pressure evicts hot windows.
3. Verify clients reuse exact `(symbol, tf, from, to)` windows.

### Verification
```bash
curl -s http://localhost:8080/metrics | grep -E 'candles_cache_hits_total|candles_requests_total'
```
Hit rate should rise above 20% during repeated scrolling; see `#cache-miss-stampede` if vendor calls spike.

---

## 19. Candle Rollup Mismatch {#candle-rollup-mismatch}

**Alert:** `CandleRollupMismatch`

### Symptoms
- `candles_rollup_mismatch_total` increases; Go rollups/adjustments differ from CAGGs.

### Diagnosis
```bash
curl -s http://localhost:8080/metrics | grep candles_rollup_mismatch_total
make tf-verify
```

### Remediation
1. Run `make cagg-repair` for the affected range.
2. Run parity tests (`go test ./internal/marketdata/provider -run Parity`).
3. Do not change metric math; compare raw 1m bars against the CAGG outputs.

### Verification
```bash
curl -s http://localhost:8080/metrics | grep candles_rollup_mismatch_total
make tf-verify
```
The counter must stop increasing and `tf-verify` must report zero mismatches.

---

## 20. Candle Circuit Open / Vendor Degraded {#circuit-open}

**Signals:** `backfill_circuit_open_total` increases; `candles_requests_total{outcome="degraded"}` rises; logs contain `serving DB-only` or `circuit open`.

### Symptoms
- `source=auto` responses are `partial=true` and come from the DB only.
- Explicit `source=upstox` returns 503 `candle_source_unavailable`.
- Charts show stale or empty cold windows.

### Diagnosis
```bash
curl -s http://localhost:8080/metrics | grep -E 'backfill_circuit_open_total|candles_requests_total'
make doctor
docker compose -f deploy/docker-compose.yml logs --tail=100 api | grep -Ei 'circuit|serving DB-only|unauthorized'
```

### Remediation
1. Fix the underlying vendor issue (token expiry, rate limiting, upstream 5xx); see `#token-expired`.
2. Wait for the 60s circuit window; the next successful vendor call resets it.
3. Do not restart the API just to clear the breaker; restarting loses the shared state but not the root cause.

### Verification
```bash
curl -s http://localhost:8080/metrics | grep -E 'candles_requests_total|backfill_circuit_open_total'
```
New `outcome="success"` requests should appear and `outcome="degraded"` should stop growing.

---

## 21. Cache Miss / Stampede {#cache-miss-stampede}

**Signals:** `candles_cache_hits_total` flat while identical scroll requests repeat; vendor call counts spike; `candles_fetch_seconds` p95 rises.

### Symptoms
- Repeated scroll-back over the same window still hits the vendor.
- Multiple VUs request the same window and all miss.

### Diagnosis
```bash
curl -s http://localhost:8080/metrics | grep -E 'candles_cache_hits_total|candles_requests_total|candles_fetch_seconds_count'
```
Confirm `CANDLE_CACHE_TTL` is not `0` and `CANDLE_CACHE_MAX_ENTRIES` is not exhausted.

### Remediation
1. Keep `CANDLE_CACHE_TTL` at the default `30s` or raise it for faster repeated scrolling.
2. Raise `CANDLE_CACHE_MAX_ENTRIES` if the working set exceeds 512 windows.
3. Ensure clients request identical `(symbol, tf, from, to)` windows; changing `to=now` every request defeats the cache.
4. Single-flight already coalesces simultaneous misses; a stampede across *different* windows is intentional vendor work.

### Verification
```bash
API_URL=http://localhost:8080 k6 run tests/load/scroll_cache_hit.js
```
`vendor_delta` must be **0** and p95 `cache_scroll_ms` under 150ms.

---

## 22. Write-Back Refresh Lag {#writeback-refresh-lag}

**Signals:** `candles_writeback_refresh_seconds` p95 rises; `candles_cagg_refresh_lag_seconds` exceeds 300s after vendor write-back.

### Symptoms
- Newly fetched 1m bars are visible but 5m–1y views lag.
- `candles_writeback_skipped_total` increases.

### Diagnosis
```bash
curl -s http://localhost:8080/metrics | grep -E 'candles_writeback_(bars|refresh|skipped)_'
psql "$DATABASE_URL" -c "SELECT max(bucket_time) FROM candles_1m; SELECT max(bucket_time) FROM candles_5m;"
```

### Remediation
1. Check `CANDLE_WRITEBACK_WORKERS` / `CANDLE_WRITEBACK_QUEUE_SIZE`; increase workers for backlog.
2. Confirm retention is not dropping the bars (`candles_writeback_skipped_total` reason `retention`).
3. Refresh the affected hierarchy with `make cagg-repair FROM=... TO=...` (see `#cagg-repair`).
4. Verify Timescale refresh policies are scheduled and succeeding.

### Verification
```bash
curl -s http://localhost:8080/metrics | grep -E 'candles_writeback_refresh_seconds|candles_cagg_refresh_lag_seconds'
```
Refresh p95 should return to normal and the 5m lag should fall below 300s.

---

## 23. 202 Partial / "Preparing Data" Responses {#partial-202}

**Signals:** candles API returns HTTP **202** with `partial=true`, `job_id`, `retry_after_seconds`; backtest jobs stay in data preparation; `candles_requests_total{outcome="preparing"}` rises.

### Symptoms
- A cold backtest or `persist=1` range over 62 days is waiting for data.
- Backtest progress shows `PREPARING`.
- Repeated requests return 202 instead of bars.

### Diagnosis
```bash
curl -s "http://localhost:8080/api/v1/candles/TCS?tf=1m&from=2025-12-01&to=2026-12-01&source=auto&persist=1&adjust=1"
psql "$DATABASE_URL" -c "SELECT id, status, attempts, last_error FROM backfill_jobs ORDER BY id DESC LIMIT 5;"
curl -s http://localhost:8080/metrics | grep -E 'candles_requests_total{.*preparing|backfill_queue_depth'
```

### Remediation
1. If the backfill job failed, fix the vendor/token issue (see `#token-expired`) and retry.
2. Wait for the P2 top-up to complete; the engine polls with backoff and has a 300s prep budget (600s job limit).
3. Use `source=db` for strict runs that must not depend on the vendor.
4. Use `make backfill` for an explicit targeted range if the queued job is stuck.

### Verification
```bash
curl -s "http://localhost:8080/api/v1/candles/TCS?tf=1m&from=2025-12-01&to=2026-12-01&source=auto&persist=1&adjust=1" -w '\n%{http_code}\n'
```
Repeat until coverage is complete; expect **200** with `candles` populated and `partial=false`, and the run should leave `PREPARING`.
