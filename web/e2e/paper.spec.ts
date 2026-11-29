import AxeBuilder from '@axe-core/playwright';
import { expect, test } from '@playwright/test';

test('paper trading flow: deploy validation -> deploy -> activate -> pause -> kill + axe check', async ({
  page,
}) => {
  await page.route('**/healthz', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ status: 'ok' }),
    });
  });

  let status: 'DRAFT' | 'ACTIVE' | 'PAUSED' | 'KILLED' = 'DRAFT';

  await page.route('**/api/v1/paper-trading/deployments', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ deployments: [] }),
    });
  });

  await page.route('**/api/v1/paper-trading/deploy', async (route) => {
    status = 'DRAFT';
    await route.fulfill({
      status: 201,
      contentType: 'application/json',
      body: JSON.stringify({
        id: 'dep-e2e-1',
        status: 'DRAFT',
        stock_id: 1,
        symbol: 'TCS',
        timeframe: '5m',
        strategy_version_id: 'ver-1',
        initial_capital: 100000,
        current_equity: 100000,
        sizing_mode: 'fixed_capital',
        sizing_value: 25000,
        total_trades: 0,
        created_at: '2026-11-29T09:15:00Z',
        user_id: 'u1',
      }),
    });
  });

  await page.route('**/api/v1/paper-trading/deployments/dep-e2e-1', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        id: 'dep-e2e-1',
        status,
        stock_id: 1,
        symbol: 'TCS',
        timeframe: '5m',
        strategy_version_id: 'ver-1',
        initial_capital: 100000,
        current_equity: 100000,
        sizing_mode: 'fixed_capital',
        sizing_value: 25000,
        total_trades: 0,
        created_at: '2026-11-29T09:15:00Z',
        user_id: 'u1',
        wallet: {
          deployment_id: 'dep-e2e-1',
          cash: 100000,
          equity: 100000,
          initial_capital: 100000,
          realized_pnl: 0,
          unrealized_pnl: 0,
          updated_at: '2026-11-29T09:15:00Z',
        },
        positions: [],
      }),
    });
  });

  await page.route('**/api/v1/paper-trading/deployments/dep-e2e-1/risk', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        limits: { max_daily_loss_pct: 2, max_positions: 3 },
        breaches_today: [],
        in_cooldown: false,
      }),
    });
  });

  await page.route('**/api/v1/paper-trading/deployments/dep-e2e-1/trades*', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ trades: [], has_more: false }),
    });
  });

  await page.route('**/api/v1/paper-trading/deployments/dep-e2e-1/equity-curve*', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ points: [] }),
    });
  });

  await page.route('**/api/v1/paper-trading/deployments/dep-e2e-1/activate', async (route) => {
    status = 'ACTIVE';
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ id: 'dep-e2e-1', status }) });
  });

  await page.route('**/api/v1/paper-trading/deployments/dep-e2e-1/pause', async (route) => {
    status = 'PAUSED';
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ id: 'dep-e2e-1', status }) });
  });

  await page.route('**/api/v1/paper-trading/deployments/dep-e2e-1/kill', async (route) => {
    status = 'KILLED';
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ id: 'dep-e2e-1', status }) });
  });

  await page.goto('/paper');
  await expect(page.getByTestId('simulated-badge')).toBeVisible();

  // Capital floor validation
  await page.getByTestId('deploy-capital-input').fill('5000');
  await expect(page.getByTestId('capital-error')).toBeVisible();

  // Valid deploy
  await page.getByTestId('deploy-capital-input').fill('100000');
  await page.getByTestId('deploy-submit-btn').click();
  await expect(page.getByTestId('deployments-list')).toContainText('TCS');

  // Activate -> open detail -> pause -> kill
  await page.getByTestId('quick-activate-btn').click();
  await page.goto('/paper/dep-e2e-1');
  await expect(page.getByTestId('paper-status-chip')).toHaveText('ACTIVE');
  await expect(page.getByTestId('live-win-rate')).toContainText('n/a');

  await page.getByTestId('pause-btn').click();
  await expect(page.getByTestId('paper-status-chip')).toHaveText('PAUSED');
  await expect(page.getByTestId('paused-banner')).toBeVisible();

  await page.getByTestId('kill-btn').click();
  await expect(page.getByTestId('kill-confirm-dialog')).toBeVisible();
  await page.getByTestId('confirm-kill-btn').click();
  await expect(page.getByTestId('paper-status-chip')).toHaveText('KILLED');
  await expect(page.getByTestId('kill-btn')).toBeDisabled();

  const axe = await new AxeBuilder({ page })
    .disableRules(['color-contrast'])
    .analyze();
  const criticalOrSerious = axe.violations.filter(
    (v) => v.impact === 'critical' || v.impact === 'serious',
  );
  expect(criticalOrSerious).toEqual([]);
});
