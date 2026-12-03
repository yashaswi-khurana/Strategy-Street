import http from 'k6/http';
import { check, sleep } from 'k6';
import { Counter, Gauge, Trend } from 'k6/metrics';

const BASE_URL = __ENV.API_URL || 'http://localhost:8080';
const SYMBOL = __ENV.SYMBOL || 'TCS';
const TF = __ENV.TIMEFRAME || '5m';

const candleFetchMs = new Trend('candle_fetch_ms', true);
const candleErrors = new Counter('candle_errors');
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

// Five overlapping 7-day windows, exercised concurrently. Repeats hit the
// short-lived provider cache; each unique window may issue one vendor fetch.
const WINDOWS = [
  ['2026-11-03T00:00:00Z', '2026-11-10T00:00:00Z'],
  ['2026-11-05T00:00:00Z', '2026-11-12T00:00:00Z'],
  ['2026-11-07T00:00:00Z', '2026-11-14T00:00:00Z'],
  ['2026-11-10T00:00:00Z', '2026-11-17T00:00:00Z'],
  ['2026-11-12T00:00:00Z', '2026-11-19T00:00:00Z'],
];

export const options = {
  scenarios: {
    chart_scroll: {
      executor: 'constant-vus',
      vus: Number(__ENV.VUS || 10),
      duration: __ENV.DURATION || '20s',
    },
  },
  thresholds: {
    candle_fetch_ms: ['p(95)<400'],
    candle_errors: ['count==0'],
    vendor_requests: ['value<=5'],
    checks: ['rate>0.99'],
  },
};

export function setup() {
  return { vendorBefore: vendorTotal() };
}

export default function () {
  const win = WINDOWS[__ITER % WINDOWS.length];
  const url = `${BASE_URL}/api/v1/candles/${SYMBOL}?tf=${TF}&from=${win[0]}&to=${win[1]}&source=auto&adjust=1`;
  const started = Date.now();
  const res = http.get(url);
  candleFetchMs.add(Date.now() - started);

  const ok = check(res, {
    'candles 200/202': (r) => r.status === 200 || r.status === 202,
    'not server error': (r) => r.status < 500,
  });
  if (!ok) {
    candleErrors.add(1);
  }
  sleep(0.2);
}

export function teardown(data) {
  const after = vendorTotal();
  if (after >= 0 && data.vendorBefore >= 0) {
    vendorRequests.add(Math.max(0, after - data.vendorBefore));
  }
}
