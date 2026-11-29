import http from 'k6/http';
import { check, sleep } from 'k6';
import { Trend } from 'k6/metrics';

const BASE_URL = __ENV.API_URL || 'http://localhost:8080';
const barToLedgerMs = new Trend('paper_bar_to_ledger_ms', true);

export const options = {
  scenarios: {
    paper_deployments: {
      executor: 'constant-vus',
      vus: 20,
      duration: __ENV.DURATION || '30s',
      exec: 'paperPoll',
    },
    api_50rps: {
      executor: 'constant-arrival-rate',
      rate: 50,
      timeUnit: '1s',
      duration: __ENV.DURATION || '30s',
      preAllocatedVUs: 25,
      maxVUs: 60,
      exec: 'apiRead',
    },
  },
  thresholds: {
    'http_req_duration{scenario:api_50rps}': ['p(95)<150'],
    paper_bar_to_ledger_ms: ['p(95)<400'],
    http_req_failed: ['rate<0.01'],
  },
};

export function paperPoll() {
  const start = Date.now();
  const res = http.get(`${BASE_URL}/api/v1/paper-trading/deployments`);
  barToLedgerMs.add(Date.now() - start);
  check(res, {
    'paper deployments 200': (r) => r.status === 200,
  });
  sleep(1);
}

export function apiRead() {
  const res = http.get(`${BASE_URL}/api/v1/status`);
  check(res, {
    'status 200': (r) => r.status === 200,
  });
}
