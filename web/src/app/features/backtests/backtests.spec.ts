import { provideHttpClient } from '@angular/common/http';
import {
  HttpTestingController,
  provideHttpClientTesting,
} from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { TestBed, fakeAsync, tick } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { Subject } from 'rxjs';

import { StockMetric } from '../../core/api/generated/models/stock-metric';
import { UiStore } from '../../core/state/ui.store';
import { ConnectionState, Frame } from '../../core/ws/frames';
import { MarketStreamService } from '../../core/ws/market-stream.service';
import { BacktestsPageComponent } from './backtests-page.component';
import {
  ResultsTableComponent,
  buildResultsCsv,
  buildTradesCsv,
} from './results-table.component';
import { periodReturns } from './stock-run-detail-page.component';
import { RunProgressService } from './run-progress.service';

const FIXTURE_METRICS: StockMetric[] = [
  {
    id: 1,
    backtest_run_id: 'run-1',
    stock_id: 10,
    symbol: 'TCS',
    timeframe: '5m',
    net_pnl: 125000,
    return_pct: 12.5,
    win_rate_pct: 62.5,
    profit_factor: 2.1,
    sharpe_ratio: 1.95,
    sortino_ratio: 2.4,
    calmar_ratio: 1.8,
    max_drawdown_pct: -4.2,
    expectancy: 2500,
    total_trades: 50,
  },
  {
    id: 2,
    backtest_run_id: 'run-1',
    stock_id: 11,
    symbol: 'INFY',
    timeframe: '5m',
    net_pnl: -15000,
    return_pct: -1.5,
    win_rate_pct: 40,
    profit_factor: undefined,
    sharpe_ratio: -0.4,
    max_drawdown_pct: -8.1,
    expectancy: -300,
    total_trades: 20,
  },
];

describe('Backtests Module', () => {
  describe('RunProgressService', () => {
    let service: RunProgressService;
    let httpMock: HttpTestingController;
    let frameSubject: Subject<Frame>;
    let connState: ReturnType<typeof signal<ConnectionState>>;

    beforeEach(() => {
      frameSubject = new Subject<Frame>();
      connState = signal<ConnectionState>('live');

      TestBed.configureTestingModule({
        providers: [
          RunProgressService,
          provideHttpClient(),
          provideHttpClientTesting(),
          {
            provide: MarketStreamService,
            useValue: {
              frame$: frameSubject.asObservable(),
              connectionState: connState.asReadonly(),
            },
          },
        ],
      });

      service = TestBed.inject(RunProgressService);
      httpMock = TestBed.inject(HttpTestingController);
    });

    afterEach(() => {
      service.stop();
      httpMock.verify();
    });

    it('enforces monotonic progress and flips to terminal on COMPLETED', () => {
      service.track('run-1');
      httpMock.expectOne('/api/v1/backtests/run-1').flush({
        id: 'run-1',
        status: 'RUNNING',
        done: 5,
        total_stocks: 10,
        completed_stocks: 5,
        failed_stocks: 0,
        percent: 50,
        eta_seconds: 10,
        from: '',
        to: '',
        strategy_version_id: 'v1',
        timeframe: '5m',
        created_at: '',
        user_id: 'u1',
      });

      expect(service.percent()).toBe(50);

      // Stale/out-of-order lower percent is ignored
      frameSubject.next({
        type: 'BACKTEST_PROGRESS',
        seq: 1,
        ts: '2026-11-29T00:00:00Z',
        backtest_progress: {
          run_id: 'run-1',
          done: 3,
          total: 10,
          percent: 30,
          eta_seconds: 15,
          status: 'RUNNING',
        },
      });
      expect(service.percent()).toBe(50);
      expect(service.done()).toBe(5);

      // Completion flips terminal
      frameSubject.next({
        type: 'BACKTEST_PROGRESS',
        seq: 2,
        ts: '2026-11-29T00:00:05Z',
        backtest_progress: {
          run_id: 'run-1',
          done: 10,
          total: 10,
          percent: 100,
          eta_seconds: 0,
          status: 'COMPLETED',
        },
      });
      expect(service.isTerminal()).toBeTrue();
      expect(service.percent()).toBe(100);
    });

    it('falls back to 5s REST polling when WS is degraded and stops on cancel', fakeAsync(() => {
      connState.set('degraded');
      service.track('run-2');

      httpMock.expectOne('/api/v1/backtests/run-2').flush({
        id: 'run-2',
        status: 'RUNNING',
        done: 1,
        total_stocks: 10,
        completed_stocks: 1,
        failed_stocks: 0,
        percent: 10,
        eta_seconds: 20,
        from: '',
        to: '',
        strategy_version_id: 'v1',
        timeframe: '5m',
        created_at: '',
        user_id: 'u1',
      });
      expect(service.isDegraded()).toBeTrue();

      tick(5000);
      httpMock.expectOne('/api/v1/backtests/run-2').flush({
        id: 'run-2',
        status: 'RUNNING',
        done: 4,
        total_stocks: 10,
        completed_stocks: 4,
        failed_stocks: 0,
        percent: 40,
        eta_seconds: 12,
        from: '',
        to: '',
        strategy_version_id: 'v1',
        timeframe: '5m',
        created_at: '',
        user_id: 'u1',
      });
      expect(service.percent()).toBe(40);

      service.cancel();
      httpMock.expectOne('/api/v1/backtests/run-2/cancel').flush({
        status: 'CANCELLED',
      });
      expect(service.status()).toBe('CANCELLED');
      expect(service.isTerminal()).toBeTrue();

      // No further polling after cancel
      tick(10000);
      httpMock.expectNone('/api/v1/backtests/run-2');
    }));
  });

  describe('ResultsTableComponent & CSV', () => {
    it('buildResultsCsv exports percent metrics without rupee columns', () => {
      const csv = buildResultsCsv(FIXTURE_METRICS);
      expect(csv).toContain('TCS');
      expect(csv).toContain('12.50%');
      expect(csv).toContain('INFY');
      expect(csv).toContain('n/a');
      expect(csv).not.toContain('Net PnL');
      expect(csv).not.toContain('Expectancy');
    });

    it('buildTradesCsv lists each executed trade with prices and pnl', () => {
      const csv = buildTradesCsv('TCS', [
        {
          symbol: 'TCS',
          entry_time: '2026-01-02T09:20:00+05:30',
          exit_time: '2026-01-02T10:05:00+05:30',
          side: 'BUY',
          qty: 10,
          entry_price: 3500.5,
          exit_price: 3525,
          gross_pnl: 245,
          charges: 12.5,
          net_pnl: 232.5,
          holding_bars: 9,
          is_win: true,
        },
      ]);
      const [header, row] = csv.split('\n');
      expect(header).toContain('Entry Time');
      expect(header).toContain('Net PnL');
      expect(row).toContain('2026-01-02T09:20:00+05:30');
      expect(row).toContain('3500.5');
      expect(row).toContain('232.5');
      expect(row).toContain('true');
    });

    it('periodReturns computes day/week/month/year percentage returns', () => {
      const points = [
        { ts: '2026-01-01T09:15:00+05:30', value: 100 },
        { ts: '2026-01-01T15:15:00+05:30', value: 110 },
        { ts: '2026-01-02T09:15:00+05:30', value: 110 },
        { ts: '2026-01-02T15:15:00+05:30', value: 121 },
        { ts: '2026-02-02T15:15:00+05:30', value: 133.1 },
      ];

      const days = periodReturns(points, 'day');
      expect(days.map((r) => r.label)).toEqual([
        '2026-01-01',
        '2026-01-02',
        '2026-02-02',
      ]);
      const dayPcts = days.map((r) => r.returnPct);
      dayPcts.forEach((pct) => expect(pct).toBeCloseTo(10, 6));

      // Jan 1–2 are the same ISO week; Feb 2 is a new week.
      const weeks = periodReturns(points, 'week');
      expect(weeks.length).toBe(2);
      expect(weeks[0]!.returnPct).toBeCloseTo(21, 6);
      expect(weeks[1]!.returnPct).toBeCloseTo(10, 6);

      const months = periodReturns(points, 'month').map((r) => r.returnPct);
      expect(months.length).toBe(2);
      expect(months[0]).toBeCloseTo(21, 6);
      expect(months[1]).toBeCloseTo(10, 6);
      expect(periodReturns(points, 'year')[0]!.returnPct).toBeCloseTo(33.1, 6);
    });

    it('requests server-side sort and keyset cursor pagination without duplicates', async () => {
      await TestBed.configureTestingModule({
        imports: [ResultsTableComponent],
        providers: [
          provideRouter([]),
          provideHttpClient(),
          provideHttpClientTesting(),
        ],
      }).compileComponents();

      const httpMock = TestBed.inject(HttpTestingController);
      const fixture = TestBed.createComponent(ResultsTableComponent);
      fixture.componentRef.setInput('runId', 'run-1');
      fixture.detectChanges();

      const req1 = httpMock.expectOne(
        '/api/v1/backtests/run-1/results?sort=sharpe_ratio&dir=desc&limit=50',
      );
      req1.flush({
        has_more: true,
        next_cursor: 'cur-2',
        results: [FIXTURE_METRICS[0]],
      });
      fixture.detectChanges();

      const nextBtn = fixture.nativeElement.querySelector(
        '[data-testid="next-page-btn"]',
      ) as HTMLButtonElement;
      expect(nextBtn.disabled).toBeFalse();
      nextBtn.click();

      const req2 = httpMock.expectOne(
        '/api/v1/backtests/run-1/results?sort=sharpe_ratio&dir=desc&limit=50&cursor=cur-2',
      );
      req2.flush({
        has_more: false,
        results: [FIXTURE_METRICS[1]],
      });
      fixture.detectChanges();

      const rows = fixture.nativeElement.querySelectorAll('tbody tr');
      expect(rows.length).toBe(1);
      expect(rows[0].textContent).toContain('INFY');
      httpMock.verify();
    });

    it('appends rows as each stock completes by refetching on done ticks', () => {
      TestBed.configureTestingModule({
        imports: [ResultsTableComponent],
        providers: [
          provideRouter([]),
          provideHttpClient(),
          provideHttpClientTesting(),
        ],
      });

      const httpMock = TestBed.inject(HttpTestingController);
      const fixture = TestBed.createComponent(ResultsTableComponent);
      fixture.componentRef.setInput('runId', 'run-1');
      fixture.componentRef.setInput('status', 'RUNNING');
      fixture.componentRef.setInput('done', 0);
      fixture.detectChanges();

      const url =
        '/api/v1/backtests/run-1/results?sort=sharpe_ratio&dir=desc&limit=50';
      httpMock.expectOne(url).flush({ has_more: false, results: [] });
      fixture.detectChanges();
      expect(fixture.nativeElement.querySelectorAll('tbody tr').length).toBe(1);

      fixture.componentRef.setInput('done', 1);
      fixture.detectChanges();
      httpMock
        .expectOne(url)
        .flush({ has_more: false, results: [FIXTURE_METRICS[0]] });
      fixture.detectChanges();
      expect(fixture.nativeElement.querySelectorAll('tbody tr').length).toBe(1);

      fixture.componentRef.setInput('done', 2);
      fixture.detectChanges();
      httpMock
        .expectOne(url)
        .flush({ has_more: false, results: FIXTURE_METRICS });
      fixture.detectChanges();

      const rows = fixture.nativeElement.querySelectorAll('tbody tr');
      expect(rows.length).toBe(2);
      expect(rows[0].textContent).toContain('TCS');
      expect(rows[1].textContent).toContain('INFY');
      httpMock.verify();
    });
  });

  describe('BacktestsPageComponent', () => {
    it('renders runs in a grid with strategy name, stocks, timeframe, and P&L', () => {
      TestBed.configureTestingModule({
        imports: [BacktestsPageComponent],
        providers: [provideRouter([]), provideHttpClient(), provideHttpClientTesting()],
      });

      const httpMock = TestBed.inject(HttpTestingController);
      const fixture = TestBed.createComponent(BacktestsPageComponent);
      fixture.detectChanges();

      httpMock.expectOne('/api/v1/strategies').flush({
        strategies: [{ id: 's1', name: 'EMA Cross', latest_version_id: 'v5' }],
      });
      httpMock.expectOne('/api/v1/backtests').flush({
        runs: [
          {
            id: 'run-abc',
            strategy_version_id: 'v5',
            timeframe: '15m',
            status: 'COMPLETED',
            total_stocks: 1,
            completed_stocks: 1,
            failed_stocks: 0,
            universe_filter: { symbols: ['TCS'] },
          },
        ],
      });
      httpMock.expectOne('/api/v1/backtests/run-abc/results?limit=50').flush({
        results: [FIXTURE_METRICS[0]],
      });
      fixture.detectChanges();

      const el = fixture.nativeElement as HTMLElement;
      const card = el.querySelector('[data-testid="run-row-run-abc"]') as HTMLElement;
      expect(el.querySelector('[data-testid="runs-grid"]')).toBeTruthy();
      expect(card.textContent).toContain('EMA Cross');
      expect(card.textContent).toContain('TCS');
      expect(card.textContent).toContain('15m');
      expect(card.textContent).toContain('1,25,000');
      httpMock.verify();
    });

    it('displays failure error on failed run cards and keeps persistent notification until dismissed', () => {
      TestBed.configureTestingModule({
        imports: [BacktestsPageComponent],
        providers: [provideRouter([]), provideHttpClient(), provideHttpClientTesting()],
      });

      const httpMock = TestBed.inject(HttpTestingController);
      const uiStore = TestBed.inject(UiStore);
      const fixture = TestBed.createComponent(BacktestsPageComponent);
      fixture.detectChanges();

      httpMock.expectOne('/api/v1/strategies').flush({ strategies: [] });
      httpMock.expectOne('/api/v1/backtests').flush({
        runs: [
          {
            id: '15924738-5325-4848-9ea7-c175cbdba331',
            strategy_version_id: 'v1',
            timeframe: '5m',
            status: 'FAILED',
            total_stocks: 1,
            completed_stocks: 0,
            failed_stocks: 1,
            error: 'aborted: 1/1 stocks failed (>20% threshold)',
            universe_filter: { symbols: ['TCS'] },
          },
        ],
      });
      fixture.detectChanges();

      const el = fixture.nativeElement as HTMLElement;
      expect(el.querySelector('[data-testid="run-error"]')?.textContent).toContain('1/1 stocks failed');
      expect(uiStore.toasts().length).toBe(1);
      expect(uiStore.toasts()[0]?.code).toBe('RUN_15924738');

      uiStore.dismissToast(uiStore.toasts()[0]!.id);
      expect(uiStore.toasts().length).toBe(0);
      httpMock.verify();
    });
  });
});
