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

## 7. Postgres Disk Full (> 80%) {#postgres-disk-full}

**Alert:** `DatabaseDiskHigh` (`db_disk_usage_ratio > 0.80`)

### Symptoms
- `db_disk_usage_ratio > 0.80`; writes slow down or fail with `No space left on device`.

### Diagnosis
```bash
df -h /mnt/harddrive/strategystreet-pgdata
psql "$DATABASE_URL" -c "SELECT hypertable_name, pg_size_pretty(hypertable_size(format('%I', hypertable_name))) FROM timescaledb_information.hypertables;"
```

### Remediation
1. Verify TimescaleDB compression & retention jobs ran (see [Compression Job Failure](#compression-job-failure)).
2. Manually compress uncompressed chunks older than 7 days:
   ```bash
   psql "$DATABASE_URL" -c "SELECT compress_chunk(c) FROM show_chunks('candles_1m', older_than => INTERVAL '7 days') c;"
   ```
3. Reclaim dead tuple space if needed (`VACUUM ANALYZE`).

### Verification
```bash
curl -s http://localhost:8080/metrics | grep db_disk_usage_ratio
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
