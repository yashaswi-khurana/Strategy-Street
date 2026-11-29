import http from 'k6/http';
import { check, sleep } from 'k6';
import { Gauge } from 'k6/metrics';

const BASE_URL = __ENV.API_URL || 'http://localhost:8080';
const stocksPerMin = new Gauge('backtest_stocks_per_min');

export const options = {
  vus: 1,
  iterations: 1,
  thresholds: {
    http_req_duration: ['p(95)<150'],
    backtest_stocks_per_min: ['value>=20'],
  },
};

export default function () {
  const stratRes = http.get(`${BASE_URL}/api/v1/strategies`);
  check(stratRes, { 'strategies 200': (r) => r.status === 200 });

  const strategies = stratRes.json();
  if (!Array.isArray(strategies) || strategies.length === 0) {
    return;
  }

  const startMs = Date.now();
  const runRes = http.post(
    `${BASE_URL}/api/v1/backtests/run`,
    JSON.stringify({
      strategy_id: strategies[0].id,
      timeframe: '5m',
      from: '2025-01-01T00:00:00Z',
      to: '2025-11-28T00:00:00Z',
      target_stocks: 500,
    }),
    { headers: { 'Content-Type': 'application/json' } },
  );

  check(runRes, {
    'backtest accepted': (r) => r.status === 200 || r.status === 201 || r.status === 202,
  });

  if (runRes.status >= 400) {
    return;
  }

  const runId = runRes.json('id');
  let completed = 0;
  for (let i = 0; i < 60; i++) {
    const poll = http.get(`${BASE_URL}/api/v1/backtests/${runId}`);
    if (poll.status === 200) {
      const body = poll.json();
      completed = body.completed_stocks || 0;
      if (body.status === 'COMPLETED' || body.status === 'COMPLETED_WITH_ERRORS') {
        break;
      }
    }
    sleep(1);
  }

  const elapsedMin = Math.max(0.01, (Date.now() - startMs) / 60000);
  stocksPerMin.add(completed / elapsedMin);
}
