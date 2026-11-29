import AxeBuilder from '@axe-core/playwright';
import { expect, test } from '@playwright/test';

test('strategy studio flow: template -> validate error -> fix -> save -> run backtest + axe check', async ({
  page,
}) => {
  await page.route('**/healthz', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ status: 'ok' }),
    });
  });

  await page.route('**/api/v1/strategies/template', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        python_code:
          'from sdk.base_strategy import BaseStrategy, Signal\n\nclass UserStrategy(BaseStrategy):\n    params = {"ema_fast": 9}\n    def generate_signals(self, df):\n        return df\n',
      }),
    });
  });

  let shouldFailValidation = true;
  await page.route('**/api/v1/strategies/validate', async (route) => {
    if (shouldFailValidation) {
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          valid: false,
          ast_hash: 'bad-hash',
          rules_version: '1',
          diagnostics: [
            {
              rule_id: 'IMPORT_FORBIDDEN',
              severity: 'error',
              line: 1,
              col: 1,
              message: 'import os is forbidden',
              suggestion: 'Remove import os',
            },
          ],
        }),
      });
    } else {
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          valid: true,
          ast_hash: 'good-hash',
          rules_version: '1',
          diagnostics: [],
        }),
      });
    }
  });

  await page.route('**/api/v1/strategies', async (route) => {
    if (route.request().method() === 'POST') {
      await route.fulfill({
        status: 201,
        contentType: 'application/json',
        body: JSON.stringify({
          strategy_id: 'strat-e2e-1',
          version_id: 'ver-e2e-1',
          version_number: 1,
          ast_hash: 'good-hash',
          diagnostics: [],
        }),
      });
    }
  });

  await page.route('**/api/v1/backtests/run', async (route) => {
    await route.fulfill({
      status: 202,
      contentType: 'application/json',
      body: JSON.stringify({ run_id: 'run-e2e-999' }),
    });
  });

  await page.goto('/strategies');
  await page.getByTestId('add-strategy-btn').click();
  await expect(page).toHaveURL(/\/strategies\/new$/);

  await expect(page.getByTestId('monaco-editor-host')).toBeVisible();

  // Trigger validation error
  await page.getByTestId('validate-btn').click();
  await expect(page.getByTestId('diagnostics-panel')).toContainText('IMPORT_FORBIDDEN');
  await expect(page.getByTestId('save-strategy-btn')).toBeDisabled();

  // Fix and re-validate
  shouldFailValidation = false;
  await page.getByTestId('validate-btn').click();
  await expect(page.getByTestId('diagnostics-panel')).toContainText('Valid');
  await expect(page.getByTestId('save-strategy-btn')).toBeEnabled();

  // Save v1
  await page.getByTestId('save-strategy-btn').click();
  await expect(page.getByTestId('version-badge')).toHaveText('v1');

  // Run backtest -> navigates to /backtests/:runId
  await page.getByTestId('run-backtest-btn').click();
  await expect(page).toHaveURL(/\/backtests\/run-e2e-999$/);

  // Axe accessibility check on studio
  await page.goto('/strategies/new');
  await expect(page.getByTestId('monaco-editor-host')).toBeVisible();
  const axe = await new AxeBuilder({ page })
    .exclude('.monaco-editor')
    .disableRules(['color-contrast'])
    .analyze();
  const criticalOrSerious = axe.violations.filter(
    (v) => v.impact === 'critical' || v.impact === 'serious',
  );
  expect(criticalOrSerious).toEqual([]);
});
