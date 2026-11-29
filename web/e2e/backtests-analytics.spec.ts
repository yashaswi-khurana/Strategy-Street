import AxeBuilder from '@axe-core/playwright';
import { expect, test } from '@playwright/test';

test('completed backtest run -> results table -> analytics heatmap + axe check', async ({
  page,
}) => {
  await page.route('**/healthz', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ status: 'ok' }),
    });
  });

  await page.route('**/api/v1/backtests/run-e2e-1', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        id: 'run-e2e-1',
        status: 'COMPLETED',
        done: 2,
        total_stocks: 2,
        completed_stocks: 2,
        failed_stocks: 0,
        percent: 100,
        eta_seconds: 0,
        from: '2026-01-01T00:00:00Z',
        to: '2026-11-29T00:00:00Z',
        strategy_version_id: 'ver-1',
        timeframe: '5m',
        created_at: '2026-11-29T00:00:00Z',
        user_id: 'u1',
      }),
    });
  });

  await page.route('**/api/v1/backtests/run-e2e-1/summary', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        backtest_run_id: 'run-e2e-1',
        stock_count: 2,
        profitable_stocks: 1,
        avg_return_pct: 5.5,
        avg_win_rate_pct: 51.2,
        median_sharpe: 0.78,
        total_trades: 70,
        sectors: [],
      }),
    });
  });

  await page.route('**/api/v1/backtests/run-e2e-1/results*', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        has_more: false,
        results: [
          {
            id: 1,
            backtest_run_id: 'run-e2e-1',
            stock_id: 10,
            symbol: 'TCS',
            timeframe: '5m',
            net_pnl: 100000,
            return_pct: 10.0,
            win_rate_pct: 62.5,
            profit_factor: 2.1,
            sharpe_ratio: 1.95,
            max_drawdown_pct: -4.2,
            expectancy: 2000,
            total_trades: 50,
          },
        ],
      }),
    });
  });

  await page.route('**/api/v1/analytics/**', async (route) => {
    if (route.request().url().includes('/best-strategies')) {
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          symbol: 'TCS',
          timeframe: '5m',
          strategies: [
            {
              strategy_id: 's1',
              strategy_name: 'EMA Cross',
              composite_score: 1.85,
              return_pct: 10.0,
            },
          ],
        }),
      });
      return;
    }

    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        run: { id: 'run-e2e-1' },
        scoring_meta: {},
        sectors: [
          {
            rank: 1,
            sector_id: 1,
            sector_name: 'IT',
            stock_count: 10,
            trade_count: 150,
            composite_score: 1.85,
            avg_win_rate_pct: 60.0,
            median_sharpe: 1.7,
            avg_profit_factor: 2.0,
            insufficient_data: false,
            score_breakdown: {
              normalisation: 'zscore',
              sharpe_component: 0.9,
              pf_component: 0.6,
              win_rate_component: 0.5,
              drawdown_penalty: -0.15,
            },
          },
        ],
      }),
    });
  });

  await page.goto('/backtests/run-e2e-1');
  await expect(page.getByTestId('run-status-chip')).toHaveText('COMPLETED');
  await expect(page.getByTestId('results-table')).toContainText('TCS');
  await expect(page.getByTestId('results-table')).toContainText('₹1,00,000.00');

  await page.goto('/analytics');
  await expect(page.getByTestId('sector-heatmap-table')).toContainText('IT');
  await expect(page.getByTestId('sector-heatmap-table')).toContainText('1.85');
  await expect(page.getByTestId('best-strategy-card')).toContainText('EMA Cross');

  const axe = await new AxeBuilder({ page })
    .disableRules(['color-contrast'])
    .analyze();
  const criticalOrSerious = axe.violations.filter(
    (v) => v.impact === 'critical' || v.impact === 'serious',
  );
  expect(criticalOrSerious).toEqual([]);
});
