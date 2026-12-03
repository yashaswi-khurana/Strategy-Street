import http from 'k6/http';
import { check, sleep } from 'k6';
import { Counter, Gauge, Trend } from 'k6/metrics';

const BASE_URL = __ENV.API_URL || 'http://localhost:8080';
const SYMBOL = __ENV.SYMBOL || 'TCS';
const TF = __ENV.TIMEFRAME || '5m';
const FROM = __ENV.FROM || '2025-12-01T00:00:00Z';
const TO = __ENV.TO || '2026-12-01T00:00:00Z';

const startMs = new Trend('cold_backtest_start_ms', true);
const startErrors = new Counter('cold_backtest_errors');
const vendorRequests = new Gauge('vendor_requests');

function vendorTotal() {
  const res = http.get(`${BASE_URL}/metrics`);
  if (res.status !== 200) {
    return -1;
  }
  let total = 0;
  String(res.body)
    .split('\n')
    .forEach((line) => {
      if (line.startsWith('upstox_historical_requests_total')) {
        const parts = line.trim().split(/\s+/);
        const value = Number(parts[parts.length - 1]);
        if (!Number.isNaN(value)) {
          total += value;
        }
      }
    });
  return total;
}

export const options = {
  scenarios: {
    cold_burst: {
      executor: 'constant-vus',
      vus: Number(__ENV.VUS || 3),
      duration: __ENV.DURATION || '10s',
    },
  },
  thresholds: {
    cold_backtest_start_ms: ['p(95)<3000'],
    cold_backtest_errors: ['count==0'],
    vendor_requests: ['value<=0'],
    checks: ['rate>0.99'],
  },
};

export function setup() {
  let versionID = __ENV.STRATEGY_VERSION_ID || '';
  if (!versionID) {
    const res = http.get(`${BASE_URL}/api/v1/strategies`);
    if (res.status === 200) {
      const body = res.json();
      const list = Array.isArray(body) ? body : body.strategies || [];
      if (list.length > 0) {
        versionID = list[0].latest_version_id || '';
      }
    }
  }
  return { versionID, vendorBefore: vendorTotal() };
}

export default function (data) {
  if (!data.versionID) {
    startErrors.add(1);
    return;
  }
  const payload = JSON.stringify({
    strategy_version_id: data.versionID,
    timeframe: TF,
    from: FROM,
    to: TO,
    symbols: [SYMBOL],
    data_source: 'auto',
  });
  const started = Date.now();
  const res = http.post(`${BASE_URL}/api/v1/backtests/run`, payload, {
    headers: { 'Content-Type': 'application/json' },
  });
  startMs.add(Date.now() - started);

  const ok = check(res, {
    'run accepted': (r) => r.status === 200 || r.status === 201 || r.status === 202,
    'not server error': (r) => r.status < 500,
  });
  if (!ok) {
    startErrors.add(1);
  }
  sleep(0.5);
}

export function teardown(data) {
  const after = vendorTotal();
  if (after >= 0 && data.vendorBefore >= 0) {
    vendorRequests.add(Math.max(0, after - data.vendorBefore));
  }
}
