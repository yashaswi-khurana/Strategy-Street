import http from 'k6/http';
import { check } from 'k6';
import { Counter, Gauge, Trend } from 'k6/metrics';

const BASE_URL = __ENV.API_URL || 'http://localhost:8080';
const SYMBOL = __ENV.SYMBOL || 'TCS';
const TF = __ENV.TIMEFRAME || '5m';
const FROM = __ENV.FROM || '2026-11-03T00:00:00Z';
const TO = __ENV.TO || '2026-11-10T00:00:00Z';
const URL = `${BASE_URL}/api/v1/candles/${SYMBOL}?tf=${TF}&from=${FROM}&to=${TO}&source=auto&adjust=1`;

const candleFetchMs = new Trend('cache_scroll_ms', true);
const cacheErrors = new Counter('cache_scroll_errors');
const vendorDelta = new Gauge('vendor_delta');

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
    repeat_scroll: {
      executor: 'constant-vus',
      vus: 1,
      duration: __ENV.DURATION || '15s',
    },
  },
  thresholds: {
    cache_scroll_ms: ['p(95)<150'],
    cache_scroll_errors: ['count==0'],
    vendor_delta: ['value==0'],
    checks: ['rate>0.99'],
  },
};

export function setup() {
  // Warm the exact window, then measure only the repeated requests.
  http.get(URL);
  return { vendorAfterWarm: vendorTotal() };
}

export default function () {
  const started = Date.now();
  const res = http.get(URL);
  candleFetchMs.add(Date.now() - started);
  const ok = check(res, {
    'cached candles 200': (r) => r.status === 200,
    'not server error': (r) => r.status < 500,
  });
  if (!ok) {
    cacheErrors.add(1);
  }
}

export function teardown(data) {
  const after = vendorTotal();
  if (after >= 0 && data.vendorAfterWarm >= 0) {
    vendorDelta.add(Math.max(0, after - data.vendorAfterWarm));
  }
}
