import { Routes } from '@angular/router';

export const routes: Routes = [
  {
    path: '',
    pathMatch: 'full',
    redirectTo: 'chart',
  },
  {
    path: 'chart',
    loadComponent: () =>
      import('./features/chart/chart-page.component').then(
        (m) => m.ChartPageComponent,
      ),
  },
  {
    path: 'strategies',
    loadComponent: () =>
      import('./features/strategies/strategies-page.component').then(
        (m) => m.StrategiesPageComponent,
      ),
  },
  {
    path: 'composer',
    loadComponent: () =>
      import('./features/strategy-composer/strategy-composer.component').then(
        (m) => m.StrategyComposerComponent,
      ),
  },
  {
    path: 'composer/:id',
    loadComponent: () =>
      import('./features/strategy-composer/strategy-composer.component').then(
        (m) => m.StrategyComposerComponent,
      ),
  },
  {
    path: 'strategies/new',
    canDeactivate: [
      () =>
        import('./features/strategy-studio/unsaved-changes.guard').then(
          (m) => m.unsavedChangesGuard,
        ),
    ],
    loadComponent: () =>
      import('./features/strategy-studio/strategy-studio.component').then(
        (m) => m.StrategyStudioComponent,
      ),
  },
  {
    path: 'strategies/:id',
    canDeactivate: [
      () =>
        import('./features/strategy-studio/unsaved-changes.guard').then(
          (m) => m.unsavedChangesGuard,
        ),
    ],
    loadComponent: () =>
      import('./features/strategy-studio/strategy-studio.component').then(
        (m) => m.StrategyStudioComponent,
      ),
  },
  {
    path: 'screener',
    loadComponent: () =>
      import('./features/screener/screener-page.component').then(
        (m) => m.ScreenerPageComponent,
      ),
  },
  {
    path: 'backtests',
    loadComponent: () =>
      import('./features/backtests/backtests-page.component').then(
        (m) => m.BacktestsPageComponent,
      ),
  },
  {
    path: 'backtests/:runId/stocks/:symbol',
    loadComponent: () =>
      import('./features/backtests/stock-run-detail-page.component').then(
        (m) => m.StockRunDetailPageComponent,
      ),
  },
  {
    path: 'backtests/:runId',
    loadComponent: () =>
      import('./features/backtests/backtest-detail-page.component').then(
        (m) => m.BacktestDetailPageComponent,
      ),
  },
  {
    path: 'paper',
    loadComponent: () =>
      import('./features/paper/paper-page.component').then(
        (m) => m.PaperPageComponent,
      ),
  },
  {
    path: 'paper/:id',
    loadComponent: () =>
      import('./features/paper/paper-detail-page.component').then(
        (m) => m.PaperDetailPageComponent,
      ),
  },
  {
    path: 'portfolio',
    loadComponent: () =>
      import('./features/portfolio/portfolio-page.component').then(
        (m) => m.PortfolioPageComponent,
      ),
  },
  {
    path: 'analytics',
    loadComponent: () =>
      import('./features/analytics/analytics-page.component').then(
        (m) => m.AnalyticsPageComponent,
      ),
  },
  {
    path: 'settings',
    loadComponent: () =>
      import('./features/settings/settings-page.component').then(
        (m) => m.SettingsPageComponent,
      ),
  },
  {
    path: 'status',
    loadComponent: () =>
      import('./features/status/status-page.component').then(
        (m) => m.StatusPageComponent,
      ),
  },
  {
    path: 'docs',
    loadComponent: () =>
      import('./features/docs/docs-page.component').then(
        (m) => m.DocsPageComponent,
      ),
  },
  {
    path: '**',
    redirectTo: 'chart',
  },
];
