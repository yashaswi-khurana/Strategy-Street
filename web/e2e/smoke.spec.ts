import { expect, test } from '@playwright/test';

const ROUTES = [
  '/chart',
  '/strategies',
  '/strategies/sample-ema',
  '/backtests',
  '/backtests/run-123',
  '/paper',
  '/analytics',
  '/settings',
];

test('shell loads all lazy routes cleanly and renders WS status badge', async ({ page }) => {
  const pageErrors: string[] = [];
  const consoleErrors: string[] = [];

  page.on('pageerror', (err) => pageErrors.push(err.message));
  page.on('console', (msg) => {
    if (msg.type() === 'error') {
      const text = msg.text();
      // Expected in standalone frontend smoke test when Go API/WS server is not running
      if (!text.includes('WebSocket') && !text.includes('ERR_CONNECTION_REFUSED') && !text.includes('404')) {
        consoleErrors.push(text);
      }
    }
  });

  await page.route('**/healthz', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ status: 'ok' }),
    });
  });

  await page.route('**/api/v1/candles/**', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        candles: [
          {
            bucket_time: '2026-11-29T09:15:00Z',
            open: '1500.00',
            high: '1512.50',
            low: '1498.00',
            close: '1510.25',
            volume: 12000,
            is_filled: false,
          },
        ],
      }),
    });
  });

  await page.route('**/api/v1/strategies/**', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        id: 'sample-ema',
        name: 'Sample EMA',
        description: 'Sample',
        current_version: 1,
        created_at: '2026-11-29T00:00:00Z',
        updated_at: '2026-11-29T00:00:00Z',
        user_id: 'u1',
        versions: [{ id: 'v1', python_code: 'pass', parameters: {} }],
      }),
    });
  });

  await page.route('**/api/v1/backtests**', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ runs: [], results: [], has_more: false, status: 'COMPLETED' }),
    });
  });

  await page.route('**/api/v1/analytics/**', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ sectors: [], strategies: [], run: {}, scoring_meta: {} }),
    });
  });

  await page.route('**/api/v1/paper-trading/**', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ deployments: [] }),
    });
  });

  await page.goto('/chart?symbol=INFY&tf=15m');
  const wsBadge = page.getByTestId('ws-status-badge');
  await expect(wsBadge).toBeVisible();
  await expect(wsBadge).toContainText('WS:');
  await expect(page.getByText('API: healthy')).toBeVisible();
  await expect(page.getByTestId('chart-live-badge')).toBeVisible();
  await expect(page.getByTestId('main-chart-canvas')).toBeVisible();
  await expect(page.getByText('INFY · 15m')).toBeVisible();
  await expect(page.locator('.tf-btn')).toHaveCount(13);

  for (const route of ROUTES) {
    await page.goto(route);
    await expect(wsBadge).toBeVisible();
  }

  expect(pageErrors).toEqual([]);
  expect(consoleErrors).toEqual([]);
});
