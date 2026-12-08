# Quickstart & Validation Guide — yfinance Market Data

Runnable scenarios that prove each requirement end-to-end. This is a validation
guide; implementation lives in `tasks.md` / the code.

---

## Prerequisites

- Python 3.12, `pip`
- Go 1.23
- The existing stack: `make up` (TimescaleDB, Redis, API, Engine)
- Network access to Yahoo Finance
- A few seeded symbols (`RELIANCE`, `TCS`) from `db/seeds/02_stocks.sql`

```bash
# Install the new service (isolated venv recommended)
cd services/yfinance
python -m venv .venv && . .venv/bin/activate
pip install yfinance pandas pytest
```

---

## 1. Service smoke test

```bash
# Start the service on :9103 (from services/yfinance)
python app.py                    # or: make yfinance

curl -s localhost:9103/healthz | jq
# expected: {"status":"ok","yfinance_version":"...","probe":{"ticker":"RELIANCE.NS","ok":true,...}}
```

## 2. yfinance capability checks (the gap)

```bash
# Daily history — full range
curl -s 'localhost:9103/candles?symbol=RELIANCE&exchange=NSE&tf=1d&from=2020-01-01T00:00:00Z&to=2020-12-31T00:00:00Z' | jq '.bars | length, .[0], .[-1]'
# expected: >200 bars, is_adjusted=true, oi=0

# 5m inside the 60-day window
curl -s "localhost:9103/candles?symbol=RELIANCE&exchange=NSE&tf=5m&from=$(date -u -d '30 days ago' +%Y-%m-%dT%H:%M:%SZ)&to=$(date -u +%Y-%m-%dT%H:%M:%SZ)" | jq '{n:(.bars|length), partial}'
# expected: partial=false, n>0

# 5m beyond the 60-day window — must clip, not lie
curl -s "localhost:9103/candles?symbol=RELIANCE&exchange=NSE&tf=5m&from=$(date -u -d '120 days ago' +%Y-%m-%dT%H:%M:%SZ)&to=$(date -u +%Y-%m-%dT%H:%M:%SZ)" | jq '{n:(.bars|length), partial, coverage}'
# expected: partial=true, only ~60 days of bars, coverage.from ≈ now-60d

# 1m beyond ~7 days — must clip
curl -s "localhost:9103/candles?symbol=RELIANCE&exchange=NSE&tf=1m&from=$(date -u -d '10 days ago' +%Y-%m-%dT%H:%M:%SZ)&to=$(date -u +%Y-%m-%dT%H:%M:%SZ)" | jq '{n:(.bars|length), partial}'
# expected: partial=true

# 1s is unsupported by yfinance
curl -s -o /dev/null -w '%{http_code}\n' 'localhost:9103/candles?symbol=RELIANCE&exchange=NSE&tf=1s&from=2026-12-01T00:00:00Z&to=2026-12-02T00:00:00Z'
# expected: 422
```

## 3. Bucket alignment

```bash
curl -s 'localhost:9103/candles?symbol=RELIANCE&exchange=NSE&tf=5m&from=2026-12-01T00:00:00Z&to=2026-12-02T00:00:00Z' \
  | jq -r '.bars[].bucket_time' | head
# expected: 5-minute-aligned timestamps; first NSE bar at 03:45Z (09:15 IST)
```

## 4. Resampled timeframes

```bash
for tf in 10m 3h 15d 6mo 1y; do
  echo "== $tf =="
  curl -s "localhost:9103/candles?symbol=RELIANCE&exchange=NSE&tf=$tf&from=2024-01-01T00:00:00Z&to=2026-12-01T00:00:00Z" | jq '{n:(.bars|length), partial}'
done
# expected: each returns bars; no 500s
```

---

## 5. API integration (`source=smart`)

```bash
# Stack must be running (make up)
curl -s 'localhost:8080/api/v1/candles/RELIANCE?tf=1d&from=2024-01-01T00:00:00Z&to=2026-12-01T00:00:00Z&source=smart&adjust=1' \
  | jq '{source, partial, persisted, n:(.candles|length)}'
# expected: source="smart", persisted=false, n>0

# source=yfinance is direct and must not fall back
curl -s -o /dev/null -w '%{http_code}\n' \
  'localhost:8080/api/v1/candles/RELIANCE?tf=1s&from=2026-12-01T00:00:00Z&to=2026-12-02T00:00:00Z&source=yfinance'
# expected: 422

# Existing modes unchanged (regression)
curl -s 'localhost:8080/api/v1/candles/RELIANCE?tf=5m&from=2026-11-01T00:00:00Z&to=2026-11-02T00:00:00Z&source=db' | jq '.source'
# expected: "db"
```

### Current-day tail (the 15-minute-delay requirement)

Run during/after market hours on a trading day:

```bash
curl -s "localhost:8080/api/v1/candles/RELIANCE?tf=5m&from=$(date -u -d '5 days ago' +%Y-%m-%dT%H:%M:%SZ)&to=$(date -u +%Y-%m-%dT%H:%M:%SZ)&source=smart" \
  | jq '{source, newest:(.candles[-1].bucket_time), n:(.candles|length)}'
# expected: newest bar is within the last few minutes (Upstox tail), not ~15 min stale
```

---

## 6. Backtest end-to-end

```bash
# Submit a run defaulting to smart
curl -s -X POST localhost:8080/api/v1/backtests/run \
  -H 'Content-Type: application/json' \
  -H "Authorization: Bearer $TOKEN" \
  -d '{
    "strategy_version_id": "'"$VERSION_ID"'",
    "timeframe": "15m",
    "from": "2026-09-01T00:00:00Z",
    "to": "2026-12-01T00:00:00Z",
    "symbols": ["RELIANCE"],
    "data_source": "smart",
    "reuse_completed": false
  }' | jq '{run_id, status, data_source}'
# expected: 202, data_source="smart"

# Poll until COMPLETED, then inspect provenance
curl -s "localhost:8080/api/v1/backtests/$RUN_ID/results/RELIANCE" | jq '.data_source, .data_as_of'
# expected: data_source reflects the served source(s), data_as_of set
```

**Provenance spot-check**: a `pin=1` backtest writes `datasets/{sha256}.json`;
re-running the same range must produce the same `dataset_hash` for the
yfinance-served window.

---

## 7. Paper warmup

1. Deploy a paper strategy on `RELIANCE` `5m` via `POST /api/v1/paper/deployments`.
2. Check engine logs for warmup loading via `smart` (not a DB miss).
3. Confirm the deployment reaches `warmedUp=true` and evaluates live bars from
   the Upstox feed.

Expected: warmup succeeds even when `candles_1m` has no recent rows for the
symbol; live evaluation is unchanged.

---

## 8. Fallback / resilience

```bash
# Stop the yfinance service, then repeat a smart request
docker compose stop yfinance   # or kill the local process
curl -s 'localhost:8080/api/v1/candles/RELIANCE?tf=1d&from=2024-01-01T00:00:00Z&to=2026-12-01T00:00:00Z&source=smart' \
  | jq '{source, partial, degraded, n:(.candles|length)}'
# expected: HTTP 200, partial=true, data served by db/auto (or empty+previous_bucket_time)
```

No 500 from a Yahoo outage.

---

## 9. Non-regression: no tables removed

```bash
psql "$DATABASE_URL" -c "\dt" | grep -E 'candles_(1s|1m)|candles_(5m|1h|1d|1y)'
# expected: all candle tables and CAGGs still present

# Existing backtest/paper/analytics tests
go test ./api/...
(cd engine && pytest)
(cd services/yfinance && pytest)
```

---

## Acceptance checklist

- [ ] Service `/healthz` ok, probe passes.
- [ ] `1d/1mo` full history; `5m` ≤60 d; `1m` ≤7 d; clipping sets `partial=true`.
- [ ] `1s` rejected by `source=yfinance`; `smart` delegates to `auto`.
- [ ] `source=smart` returns `source="smart"`, merges history + current-day Upstox tail.
- [ ] Backtest `data_source=smart` completes and records provenance.
- [ ] Paper warmup works without recent DB rows; live evaluation still Upstox.
- [ ] yfinance outage → `200 partial=true`, never `5xx`.
- [ ] No candle table/CAGG dropped; existing `db/auto/upstox` behavior unchanged.
