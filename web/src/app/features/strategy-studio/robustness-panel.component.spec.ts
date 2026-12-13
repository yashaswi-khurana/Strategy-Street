import { provideHttpClient } from '@angular/common/http';
import {
  HttpTestingController,
  provideHttpClientTesting,
} from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';

import { RobustnessPanelComponent } from './robustness-panel.component';

const REPORT = {
  status: 'ok',
  version_id: 'v1',
  symbol: 'TCS',
  timeframe: '5m',
  from: '2025-01-01T00:00:00Z',
  to: '2026-01-01T00:00:00Z',
  elapsed_ms: 42,
  walkforward: {
    status: 'ok',
    mode: 'chronological',
    is_pct: 0.7,
    num_folds: 1,
    overfit_flag: true,
    summary: {
      median_is_sharpe: 1.2,
      median_oos_sharpe: 0.2,
      total_oos_trades: 7,
    },
    folds: [
      {
        fold: 0,
        params: { ema_fast: 9, ema_slow: 21 },
        is_bars: 100,
        oos_bars: 40,
        is_from: '2025-01-01T09:15:00+05:30',
        is_to: '2025-06-01T09:15:00+05:30',
        oos_from: '2025-06-02T09:15:00+05:30',
        oos_to: '2025-07-01T09:15:00+05:30',
        is_metrics: { sharpe: 1.2, net_pnl: 1000 },
        oos_metrics: { sharpe: 0.2, net_pnl: -50 },
        degradation: 0.1667,
      },
    ],
    ranked: [],
  },
  best_params: { ema_fast: 9, ema_slow: 21 },
  selection: [
    {
      fold: 0,
      params: { ema_fast: 9, ema_slow: 21 },
      is_metrics: { sharpe: 1.2, net_pnl: 1000 },
      oos_metrics: { sharpe: 0.2, net_pnl: -50 },
      degradation: 0.1667,
      oos_from: '2025-06-02T09:15:00+05:30',
      oos_to: '2025-07-01T09:15:00+05:30',
    },
  ],
  selection_summary: {
    metric: 'sharpe',
    folds: 1,
    median_oos_metric: 0.2,
    total_oos_net_pnl: -50,
    most_common_params: { ema_fast: 9, ema_slow: 21 },
    stability: 1,
  },
  sensitivity: {
    metric: 'sharpe',
    kind: 'heatmap',
    params: ['ema_fast', 'ema_slow'],
    x_param: 'ema_fast',
    y_param: 'ema_slow',
    x_values: [6, 9],
    y_values: [15, 21],
    cells: [
      { params: { ema_fast: 6, ema_slow: 15 }, is: 0.5, oos: 0.1, oos_net_pnl: 10, x: 6, y: 15 },
      { params: { ema_fast: 9, ema_slow: 15 }, is: 1.2, oos: 0.9, oos_net_pnl: 80, x: 9, y: 15 },
      { params: { ema_fast: 6, ema_slow: 21 }, is: 0.2, oos: -0.4, oos_net_pnl: -60, x: 6, y: 21 },
      { params: { ema_fast: 9, ema_slow: 21 }, is: 0.8, oos: 0.2, oos_net_pnl: -50, x: 9, y: 21 },
    ],
  },
  bootstrap: {
    trades: 7,
    iterations: 500,
    seed: 7,
    probability_of_profit: 0.62,
    net_pnl: { p5: -100, p50: 20, p95: 200, mean: 30, min: -150, max: 250 },
    max_drawdown_pct: { worst: 12, p5: 1, p50: 5, p95: 10 },
    equity_band: [
      { step: 0, p5: 0, p25: 0, p50: 0, p75: 0, p95: 0 },
      { step: 1, p5: -10, p25: 0, p50: 5, p75: 10, p95: 20 },
    ],
  },
  oos_windows: [
    { fold: 0, from: '2025-06-02T09:15:00+05:30', to: '2025-07-01T09:15:00+05:30' },
  ],
};

describe('RobustnessPanelComponent', () => {
  let httpMock: HttpTestingController;

  beforeEach(() => {
    TestBed.configureTestingModule({
      imports: [RobustnessPanelComponent],
      providers: [provideHttpClient(), provideHttpClientTesting()],
    });
    httpMock = TestBed.inject(HttpTestingController);
  });

  afterEach(() => httpMock.verify());

  it('sends a grid built from parameters the strategy code actually reads', () => {
    const fixture = TestBed.createComponent(RobustnessPanelComponent);
    fixture.componentRef.setInput('versionId', 'v1');
    fixture.componentRef.setInput('params', {
      ema_fast: 9,
      ema_slow: 21,
      lookback: 64,
      entry_z: 2,
    });
    fixture.componentRef.setInput(
      'code',
      'window = int(self.params["lookback"])\nentry = float(self.params["entry_z"])',
    );
    fixture.detectChanges();

    click(fixture, 'run-robustness-btn');
    const req = httpMock.expectOne((r) => r.url.includes('/strategy-versions/v1/robustness'));
    expect(req.request.params.get('symbol')).toBe('TCS');
    expect(req.request.params.get('tf')).toBe('5m');
    expect(req.request.params.get('folds')).toBe('4');
    expect(req.request.params.get('is_pct')).toBe('0.7');
    expect(req.request.params.get('iterations')).toBe('500');
    // Stale ema_* keys are ignored; the code only reads lookback and entry_z.
    expect(JSON.parse(req.request.params.get('grid') ?? '{}')).toEqual({
      lookback: [45, 64, 83],
      entry_z: [1, 2, 3],
    });
    req.flush(REPORT);
    fixture.detectChanges();

    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('Overfit warning');
    expect(text).toContain('Out-of-sample');
    expect(text).toContain('2025-06-02');
    expect(text).toContain('P(profit) 62%');
    expect(
      fixture.nativeElement.querySelectorAll('.heat-cell').length,
    ).toBe(4);
  });

  it('rejects a malformed grid without calling the API', () => {
    const fixture = TestBed.createComponent(RobustnessPanelComponent);
    fixture.componentRef.setInput('versionId', 'v1');
    fixture.componentRef.setInput('params', {});
    fixture.detectChanges();

    const textarea = fixture.nativeElement.querySelector(
      '[data-testid="robustness-grid"]',
    ) as HTMLTextAreaElement;
    textarea.value = 'not a grid line';
    textarea.dispatchEvent(new Event('input'));
    fixture.detectChanges();

    click(fixture, 'run-robustness-btn');
    fixture.detectChanges();
    expect(fixture.nativeElement.textContent).toContain('expected key=v1,v2');
  });

  function click(
    fixture: { nativeElement: HTMLElement; detectChanges: () => void },
    testId: string,
  ): void {
    const button = fixture.nativeElement.querySelector(
      `[data-testid="${testId}"]`,
    ) as HTMLButtonElement | null;
    button?.click();
    fixture.detectChanges();
  }
});
