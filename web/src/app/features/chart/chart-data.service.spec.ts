import { provideHttpClient } from '@angular/common/http';
import {
  HttpTestingController,
  provideHttpClientTesting,
} from '@angular/common/http/testing';
import { TestBed, fakeAsync, tick } from '@angular/core/testing';
import { Subject } from 'rxjs';

import { Frame } from '../../core/ws/frames';
import { MarketStreamService } from '../../core/ws/market-stream.service';
import { ChartDataService } from './chart-data.service';

function rawBar(bucketTime: string, closePrice: number) {
  return {
    bucket_time: bucketTime,
    open: String(closePrice),
    high: String(closePrice + 1),
    low: String(closePrice - 1),
    close: String(closePrice),
    volume: 10,
  };
}

describe('ChartDataService', () => {
  let service: ChartDataService;
  let httpMock: HttpTestingController;
  let frameSubject: Subject<Frame>;
  let watchSpy: jasmine.Spy;

  beforeEach(() => {
    frameSubject = new Subject<Frame>();
    watchSpy = jasmine.createSpy('watch');

    TestBed.configureTestingModule({
      providers: [
        ChartDataService,
        provideHttpClient(),
        provideHttpClientTesting(),
        {
          provide: MarketStreamService,
          useValue: {
            frame$: frameSubject.asObservable(),
            watch: watchSpy,
          },
        },
      ],
    });

    service = TestBed.inject(ChartDataService);
    httpMock = TestBed.inject(HttpTestingController);
  });

  afterEach(() => {
    httpMock.verify();
  });

  it('loads historical candles and stitches live CANDLE updates without duplicates', () => {
    service.activateView('TCS', '5m');
    expect(watchSpy).toHaveBeenCalledWith('TCS', '5m');

    const req = httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS'));
    req.flush({
      candles: [
        {
          bucket_time: '2026-11-29T03:40:00Z',
          open: '3500',
          high: '3510',
          low: '3495',
          close: '3505',
          volume: 1000,
        },
      ],
    });
    expect(service.bars().length).toBe(1);

    // Same bucket live update -> updates in place (still 1 bar)
    frameSubject.next({
      type: 'CANDLE',
      seq: 1,
      ts: '2026-11-29T03:44:00Z',
      stock: 'TCS',
      tf: '5m',
      candle: {
        stock_id: 1,
        bucket_time: '2026-11-29T03:40:00Z',
        open: '3500',
        high: '3515',
        low: '3495',
        close: '3512',
        volume: 1500,
      },
    });
    expect(service.bars().length).toBe(1);
    expect(service.bars()[0]?.close).toBe(3512);

    // Newer bucket -> appends
    frameSubject.next({
      type: 'CANDLE',
      seq: 2,
      ts: '2026-11-29T03:45:00Z',
      stock: 'TCS',
      tf: '5m',
      candle: {
        stock_id: 1,
        bucket_time: '2026-11-29T03:45:00Z',
        open: '3512',
        high: '3520',
        low: '3510',
        close: '3518',
        volume: 800,
      },
    });
    expect(service.bars().length).toBe(2);
    expect(service.isLive()).toBeTrue();
  });

  it('resets bars completely when switching timeframe', () => {
    service.activateView('TCS', '5m');
    const req1 = httpMock.expectOne((r) => r.url.includes('tf=5m'));
    req1.flush({
      candles: [
        {
          bucket_time: '2026-11-29T03:40:00Z',
          open: '100',
          high: '101',
          low: '99',
          close: '100',
          volume: 10,
        },
      ],
    });
    expect(service.bars().length).toBe(1);

    service.activateView('TCS', '15m');
    expect(service.bars().length).toBe(0);
    const req2 = httpMock.expectOne((r) => r.url.includes('tf=15m'));
    req2.flush({ candles: [] });
    expect(service.bars().length).toBe(0);
  });

  it('appends TRADE marker immediately and updates BACKFILL_PROGRESS', () => {
    service.activateView('TCS', '5m');
    httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS')).flush({ candles: [] });

    frameSubject.next({
      type: 'TRADE',
      seq: 1,
      ts: '2026-11-29T03:45:02Z',
      stock: 'TCS',
      trade: { order_id: 'ord-1', side: 'BUY', qty: 10, price: 3514.5 },
    });
    expect(service.markers().length).toBe(1);
    expect(service.markers()[0]?.side).toBe('BUY');

    frameSubject.next({
      type: 'BACKFILL_PROGRESS',
      seq: 2,
      ts: '2026-11-29T03:45:03Z',
      stock: 'TCS',
      tf: '5m',
      backfill: { bars_fetched: 50, bars_expected: 300, status: 'running' },
    });
    expect(service.backfillProgress()?.barsFetched).toBe(50);
  });

  it('lazy-loads older history on scroll-back and stops when empty', () => {
    service.activateView('TCS', '5m');
    httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS')).flush({
      candles: [
        {
          bucket_time: '2026-11-27T09:15:00Z',
          open: '100',
          high: '101',
          low: '99',
          close: '100',
          volume: 10,
        },
      ],
    });
    expect(service.bars().length).toBe(1);

    service.loadOlderHistory();
    const olderReq = httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS'));
    olderReq.flush({
      candles: [
        {
          bucket_time: '2026-11-20T09:15:00Z',
          open: '95',
          high: '96',
          low: '94',
          close: '95',
          volume: 15,
        },
      ],
    });
    expect(service.bars().length).toBe(2);
    expect(service.bars()[0]?.open).toBe(95);

    service.loadOlderHistory();
    httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS')).flush({ candles: [] });
    // Subsequent call does not fire another request once history is exhausted
    service.loadOlderHistory();
    httpMock.verify();
  });

  it('loads strategy indicator overlays for the active range', () => {
    service.activateView('TCS', '5m');
    httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS')).flush({ candles: [] });

    service.loadStrategyIndicators('ver-1', 'TCS', '5m');
    expect(service.indicatorStatus()).toBe('loading');

    const req = httpMock.expectOne((r) => r.url.includes('/strategy-versions/ver-1/indicators'));
    expect(req.request.params.get('symbol')).toBe('TCS');
    expect(req.request.params.get('tf')).toBe('5m');
    expect(req.request.params.get('from')).toBeTruthy();
    expect(req.request.params.get('to')).toBeTruthy();

    req.flush({
      overlays: [
        {
          id: 'ema_fast',
          name: 'ema_fast',
          color: '#38bdf8',
          data: [{ time: 1704095100, value: 101.5 }],
        },
      ],
      subcharts: [
        {
          id: 'rsi',
          name: 'rsi',
          color: '#f59e0b',
          data: [{ time: 1704095100, value: 55 }],
        },
      ],
    });

    expect(service.indicatorStatus()).toBe('ready');
    expect(service.overlays().length).toBe(1);
    expect(service.overlays()[0]?.name).toBe('ema_fast');
    expect(service.subcharts()[0]?.name).toBe('rsi');
  });

  it('requests the bar-by-bar debug trace for the active range', () => {
    service.activateView('TCS', '5m');
    httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS')).flush({ candles: [] });

    let debug: unknown;
    service.loadStrategyDebug('ver-1', 'TCS', '5m').subscribe((d) => (debug = d));

    const req = httpMock.expectOne((r) => r.url.includes('/strategy-versions/ver-1/indicators'));
    expect(req.request.params.get('trace')).toBe('1');
    expect(req.request.params.get('from')).toBeTruthy();
    expect(req.request.params.get('to')).toBeTruthy();
    req.flush({
      debug: {
        config: { signal_lag_bars: 1 },
        summary: { trades: 1, net_pnl: 42 },
        bars: [
          { time: 1704095100, signal: 1, exec_signal: 0, events: [], notes: [] },
        ],
      },
    });

    expect((debug as { bars: unknown[] }).bars.length).toBe(1);
  });

  it('draws strategy buy/sell signals when no backtest run is loaded', () => {
    service.activateView('TCS', '5m');
    httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS')).flush({
      candles: [
        {
          bucket_time: '2026-01-07T04:15:00Z',
          open: '3257.7',
          high: '3290',
          low: '3240',
          close: '3284',
          volume: 1000,
        },
      ],
    });

    service.loadStrategyIndicators('ver-1', 'TCS', '5m');
    httpMock
      .expectOne((r) => r.url.includes('/strategy-versions/ver-1/indicators'))
      .flush({
        overlays: [],
        subcharts: [],
        signals: [
          { time: 1704095100, side: 'BUY', price: 101 },
          { time: 1704096000, side: 'SELL', price: 99 },
        ],
      });

    const signals = service.markers();
    expect(signals.length).toBe(2);
    expect(signals[0]?.side).toBe('BUY');
    expect(signals[0]?.label).toBe('BUY');
    expect(signals[0]?.qty).toBe(0);
    expect(signals[1]?.side).toBe('SELL');
    expect(signals[1]?.price).toBe(99);

    // A backtest run replaces the signal arrows with executed trades...
    service.loadBacktestResults('run-1', 'TCS');
    httpMock.expectOne('/api/v1/backtests/run-1/results/TCS').flush({
      trades: [
        {
          entry_time: '2026-01-07T09:45:00+05:30',
          exit_time: '2026-01-07T14:45:00+05:30',
          side: 'BUY',
          qty: 30,
          entry_price: 3257.7,
          exit_price: 3284.0,
        },
      ],
    });
    expect(service.markers().length).toBe(2);
    expect(service.markers()[0]?.qty).toBe(30);

    // ...but a run whose trade artifact is gone falls back to the signals.
    service.loadBacktestResults('run-2', 'TCS');
    httpMock
      .expectOne('/api/v1/backtests/run-2/results/TCS')
      .flush({ trades: [] });
    expect(service.markers().length).toBe(2);
    expect(service.markers()[0]?.qty).toBe(0);

    // Leaving backtest mode restores the strategy signals.
    service.loadBacktestResults('', 'TCS');
    expect(service.markers().length).toBe(2);
  });

  it('surfaces indicator errors and clears stale overlays', () => {
    service.activateView('TCS', '5m');
    httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS')).flush({ candles: [] });

    service.loadStrategyIndicators('ver-bad', 'TCS', '5m');
    const req = httpMock.expectOne((r) => r.url.includes('/strategy-versions/ver-bad/indicators'));
    req.flush(
      { error: 'failed to compute strategy indicators', details: { detail: 'boom' } },
      { status: 502, statusText: 'Bad Gateway' },
    );

    expect(service.indicatorStatus()).toBe('error');
    expect(service.indicatorError()).toBe('boom');
    expect(service.overlays().length).toBe(0);
    expect(service.subcharts().length).toBe(0);
  });

  it('unwraps nested Go WriteError envelope for indicator errors', () => {
    service.activateView('TCS', '5m');
    httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS')).flush({ candles: [] });

    service.loadStrategyIndicators('ver-bad', 'TCS', '5m');
    const req = httpMock.expectOne((r) => r.url.includes('/strategy-versions/ver-bad/indicators'));
    req.flush(
      {
        error: {
          code: 'indicators_unavailable',
          message: 'failed to compute strategy indicators',
          details: { detail: 'no candles found for TCS (5m)' },
        },
      },
      { status: 502, statusText: 'Bad Gateway' },
    );

    expect(service.indicatorStatus()).toBe('error');
    expect(service.indicatorError()).toBe('no candles found for TCS (5m)');
  });

  it('extends strategy indicators when older candles are lazy-loaded', () => {
    service.activateView('TCS', '5m');
    httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS')).flush({
      candles: [
        {
          bucket_time: '2026-11-29T03:40:00Z',
          open: '100',
          high: '101',
          low: '99',
          close: '100',
          volume: 10,
        },
      ],
    });

    service.loadStrategyIndicators('ver-1', 'TCS', '5m');
    const first = httpMock.expectOne((r) => r.url.includes('/strategy-versions/ver-1/indicators'));
    const firstFrom = Date.parse(first.request.params.get('from') ?? '');
    first.flush({
      overlays: [
        { id: 'ema', name: 'ema', color: '#fff', data: [{ time: 1, value: 1 }] },
      ],
      subcharts: [],
    });

    service.loadOlderHistory();
    const older = httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS'));
    older.flush({
      candles: [
        {
          bucket_time: '2026-11-20T03:40:00Z',
          open: '90',
          high: '91',
          low: '89',
          close: '90',
          volume: 8,
        },
      ],
    });

    const second = httpMock.expectOne((r) => r.url.includes('/strategy-versions/ver-1/indicators'));
    const secondFrom = Date.parse(second.request.params.get('from') ?? '');
    expect(secondFrom).toBeLessThan(firstFrom);
    // Existing lines stay visible while the extension is in flight.
    expect(service.overlays().length).toBe(1);

    second.flush({
      overlays: [
        {
          id: 'ema',
          name: 'ema',
          color: '#fff',
          data: [
            { time: 1, value: 1 },
            { time: 2, value: 2 },
          ],
        },
      ],
      subcharts: [],
    });
    expect(service.overlays()[0]?.data.length).toBe(2);
  });

  it('jumps over a data gap to the previous available window', () => {
    service.activateView('TCS', '5m');
    httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS')).flush({
      candles: [
        {
          bucket_time: '2026-10-30T03:45:00Z',
          open: '100',
          high: '101',
          low: '99',
          close: '100',
          volume: 10,
        },
      ],
    });

    service.loadOlderHistory();
    const gap = httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS'));
    gap.flush({
      candles: [],
      previous_bucket_time: '2025-11-27T09:55:00Z',
    });

    const jump = httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS'));
    const jumpTo = new URL(jump.request.url, 'http://localhost').searchParams.get('to');
    expect(jumpTo).toBe('2025-11-27T09:55:00.000Z');
    jump.flush({
      candles: [
        {
          bucket_time: '2025-11-27T09:55:00Z',
          open: '90',
          high: '91',
          low: '89',
          close: '90',
          volume: 8,
        },
      ],
    });

    expect(service.bars().length).toBe(2);
    expect(service.bars()[0]?.open).toBe(90);

    // History is not marked exhausted, so another scroll-back still requests.
    service.loadOlderHistory();
    httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS')).flush({ candles: [] });
  });

  it('uses source=smart on initial view and source=smart&persist=true when scrolling', () => {
    service.activateView('TCS', '5m');
    const initial = httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS'));
    const initialUrl = new URL(initial.request.url, 'http://localhost');
    expect(initialUrl.searchParams.get('source')).toBe('smart');
    expect(initialUrl.searchParams.get('persist')).toBeNull();
    initial.flush({ candles: [rawBar('2026-11-29T03:40:00Z', 100)] });

    service.loadOlderHistory();
    const older = httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS'));
    const olderUrl = new URL(older.request.url, 'http://localhost');
    expect(olderUrl.searchParams.get('source')).toBe('smart');
    expect(olderUrl.searchParams.get('persist')).toBe('true');
    older.flush({ candles: [rawBar('2026-11-25T09:15:00Z', 90)] });

    expect(service.bars().length).toBe(2);
  });

  it('jumps to previous_bucket_time when initial DB load is empty', fakeAsync(() => {
    service.activateView('COALINDIA', '10m');
    const initial = httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/COALINDIA'));
    initial.flush({
      candles: [],
      previous_bucket_time: '2026-11-27T09:55:00Z',
    });

    const jumped = httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/COALINDIA'));
    const jumpedTo = new URL(jumped.request.url, 'http://localhost').searchParams.get('to');
    expect(jumpedTo).toBe('2026-11-27T09:55:00.000Z');
    jumped.flush({ candles: [rawBar('2026-11-27T09:55:00Z', 420)] });

    // Debounced 1500ms before firing catch-up request
    httpMock.expectNone((r) => r.url.includes('persist=true'));
    tick(1500);

    const catchUp = httpMock.expectOne(
      (r) =>
        r.url.startsWith('/api/v1/candles/COALINDIA') &&
        r.url.includes('source=smart') &&
        r.url.includes('persist=true'),
    );
    const catchUpFrom = new URL(catchUp.request.url, 'http://localhost').searchParams.get('from');
    expect(catchUpFrom).toBe('2026-11-27T09:55:00.000Z');
    catchUp.flush({ candles: [rawBar('2026-12-04T09:55:00Z', 435)] });

    expect(service.bars().length).toBe(2);
    expect(service.bars()[0]?.open).toBe(420);
    expect(service.bars()[1]?.open).toBe(435);
  }));

  it('keeps 1s initial window at 30 minutes and allows scroll-back', () => {
    service.activateView('TCS', '1s');
    const initial = httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS'));
    const initialUrl = new URL(initial.request.url, 'http://localhost');
    const initialFrom = Date.parse(initialUrl.searchParams.get('from') ?? '');
    const initialTo = Date.parse(initialUrl.searchParams.get('to') ?? '');
    expect((initialTo - initialFrom) / 1000).toBe(1800);
    expect(initialUrl.searchParams.get('source')).toBe('smart');
    initial.flush({ candles: [rawBar(new Date(Date.now() - 60_000).toISOString(), 100)] });

    service.loadOlderHistory();
    const older = httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS'));
    const olderUrl = new URL(older.request.url, 'http://localhost');
    expect(olderUrl.searchParams.get('source')).toBe('smart');
    expect(olderUrl.searchParams.get('persist')).toBe('true');
    const olderFrom = Date.parse(olderUrl.searchParams.get('from') ?? '');
    const olderTo = Date.parse(olderUrl.searchParams.get('to') ?? '');
    expect((olderTo - olderFrom) / 1000).toBe(1800);
    expect(olderFrom).toBeGreaterThanOrEqual(Date.now() - 35 * 86400 * 1000 - 1000);
    older.flush({ candles: [] });
  });

  it('aborts the in-flight scroll when the symbol changes', () => {
    service.activateView('TCS', '5m');
    httpMock.expectOne((r) => r.url.includes('/TCS')).flush({ candles: [rawBar('2026-11-29T03:40:00Z', 100)] });

    service.loadOlderHistory();
    const stale = httpMock.expectOne((r) => r.url.includes('/TCS'));
    service.activateView('INFY', '5m');
    expect(stale.cancelled).toBeTrue();
    expect(service.bars().length).toBe(0);

    const fresh = httpMock.expectOne((r) => r.url.includes('/INFY'));
    fresh.flush({ candles: [rawBar('2026-11-29T03:40:00Z', 200)] });
    expect(service.bars().length).toBe(1);
    expect(service.bars()[0]?.open).toBe(200);
  });

  it('single-flights rapid scrolls and queues one next window', () => {
    service.activateView('TCS', '5m');
    httpMock.expectOne((r) => r.url.includes('/TCS')).flush({
      candles: [rawBar('2026-11-29T03:40:00Z', 100)],
    });

    service.loadOlderHistory();
    service.loadOlderHistory();
    service.loadOlderHistory();
    expect(service.loadingOlder()).toBeTrue();

    const first = httpMock.expectOne((r) => r.url.includes('/TCS'));
    first.flush({ candles: [rawBar('2026-11-25T09:15:00Z', 90)] });
    const second = httpMock.expectOne((r) => r.url.includes('/TCS'));
    second.flush({ candles: [] });

    expect(service.loadingOlder()).toBeFalse();
    expect(service.bars().length).toBe(2);
    const times = service.bars().map((bar) => bar.time);
    expect(new Set(times).size).toBe(times.length);
  });

  it('merges older bars without disturbing the live tail', () => {
    service.activateView('TCS', '5m');
    httpMock.expectOne((r) => r.url.includes('/TCS')).flush({
      candles: [rawBar('2026-11-29T03:40:00Z', 100)],
    });

    frameSubject.next({
      type: 'CANDLE',
      seq: 1,
      ts: '2026-11-29T03:45:00Z',
      stock: 'TCS',
      tf: '5m',
      candle: {
        stock_id: 1,
        bucket_time: '2026-11-29T03:45:00Z',
        open: '100',
        high: '106',
        low: '99',
        close: '105',
        volume: 500,
      },
    });

    service.loadOlderHistory();
    httpMock.expectOne((r) => r.url.includes('/TCS')).flush({
      candles: [rawBar('2026-11-25T09:15:00Z', 90)],
    });

    expect(service.bars().length).toBe(3);
    expect(service.bars().at(-1)?.close).toBe(105);
  });

  it('retries a 202 partial response and keeps the loading state', fakeAsync(() => {
    service.activateView('TCS', '5m');
    httpMock.expectOne((r) => r.url.includes('/TCS')).flush({
      candles: [rawBar('2026-11-29T03:40:00Z', 100)],
    });

    service.loadOlderHistory();
    httpMock.expectOne((r) => r.url.includes('/TCS')).flush(
      { candles: [rawBar('2026-11-25T09:15:00Z', 90)], partial: true },
      { status: 202, statusText: 'Accepted' },
    );
    expect(service.loadingOlder()).toBeTrue();
    expect(service.bars().length).toBe(2);

    tick(500);
    httpMock.expectOne((r) => r.url.includes('/TCS')).flush({
      candles: [rawBar('2026-11-24T09:15:00Z', 80)],
    });

    expect(service.loadingOlder()).toBeFalse();
    expect(service.olderHistoryError()).toBe('');
    expect(service.bars().length).toBe(3);
  }));

  it('honors Retry-After for 429 and 503 before succeeding', fakeAsync(() => {
    service.activateView('TCS', '5m');
    httpMock.expectOne((r) => r.url.includes('/TCS')).flush({
      candles: [rawBar('2026-11-29T03:40:00Z', 100)],
    });

    service.loadOlderHistory();
    httpMock.expectOne((r) => r.url.includes('/TCS')).flush(
      {},
      { status: 429, statusText: 'Too Many Requests', headers: { 'Retry-After': '1' } },
    );
    expect(service.loadingOlder()).toBeTrue();

    tick(1000);
    httpMock.expectOne((r) => r.url.includes('/TCS')).flush(
      {},
      { status: 503, statusText: 'Service Unavailable', headers: { 'Retry-After': '2' } },
    );

    tick(2000);
    httpMock.expectOne((r) => r.url.includes('/TCS')).flush({
      candles: [rawBar('2026-11-25T09:15:00Z', 90)],
    });

    expect(service.loadingOlder()).toBeFalse();
    expect(service.olderHistoryError()).toBe('');
    expect(service.bars().length).toBe(2);
  }));

  it('stops after bounded retries and exposes the error state', fakeAsync(() => {
    service.activateView('TCS', '5m');
    httpMock.expectOne((r) => r.url.includes('/TCS')).flush({
      candles: [rawBar('2026-11-29T03:40:00Z', 100)],
    });

    service.loadOlderHistory();
    for (let attempt = 0; attempt < 4; attempt += 1) {
      httpMock.expectOne((r) => r.url.includes('/TCS')).flush(
        {},
        { status: 429, statusText: 'Too Many Requests', headers: { 'Retry-After': '1' } },
      );
      if (attempt < 3) {
        // Retry-After is 1s; exponential backoff overtakes it on attempt 2.
        tick(Math.max(1000, 500 * 2 ** attempt));
      }
    }

    expect(service.loadingOlder()).toBeFalse();
    expect(service.olderHistoryError()).toContain('4 attempts');
    expect(service.bars().length).toBe(1);
  }));

  it('emits both BUY entry and SELL exit markers for backtest trades', () => {
    service.activateView('RELIANCE', '15m');
    httpMock.expectOne((r) => r.url.includes('/RELIANCE')).flush({ candles: [] });

    service.loadBacktestResults('run-1', 'RELIANCE');
    httpMock.expectOne('/api/v1/backtests/run-1/results/RELIANCE').flush({
      trades: [
        {
          entry_time: '2026-01-07T09:45:00+05:30',
          exit_time: '2026-01-07T14:45:00+05:30',
          side: 'BUY',
          qty: 30,
          entry_price: 3257.7,
          exit_price: 3284.0,
          net_pnl: 707.12,
        },
      ],
    });

    const markers = service.markers();
    expect(markers.length).toBe(2);
    expect(markers[0]?.side).toBe('BUY');
    expect(markers[0]?.price).toBe(3257.7);
    expect(markers[1]?.side).toBe('SELL');
    expect(markers[1]?.price).toBe(3284.0);
    expect(markers[1]?.pnl).toBe(707.12);

    // Flushes the automatic candle range jump covering the backtest trades.
    httpMock.expectOne((r) => r.url.includes('/RELIANCE') && r.url.includes('2026-01-07')).flush({ candles: [] });
  });

  it('applies TICK frames to the aligned active-timeframe bucket and accepts late closed CANDLE', () => {
    service.activateView('TCS', '15m');
    const req = httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS'));
    req.flush({
      candles: [
        {
          bucket_time: '2026-12-22T10:00:00Z',
          open: '2500',
          high: '2510',
          low: '2490',
          close: '2505',
          volume: 100,
        },
      ],
    });

    // 09:16 IST tick creates the 09:15 IST (03:45 UTC) bucket bar.
    frameSubject.next({
      type: 'TICK',
      seq: 1,
      ts: '2026-12-23T03:46:00Z',
      stock: 'TCS',
      ltp: 2500,
      volume: 5,
    });
    expect(service.bars().length).toBe(2);
    expect(service.bars()[1]?.time).toBe(Date.parse('2026-12-23T03:45:00Z') / 1000);
    expect(service.bars()[1]?.open).toBe(2500);
    expect(service.bars()[1]?.close).toBe(2500);

    frameSubject.next({
      type: 'TICK',
      seq: 2,
      ts: '2026-12-23T03:47:00Z',
      stock: 'TCS',
      ltp: 2510,
      volume: 7,
    });
    expect(service.bars().length).toBe(2);
    expect(service.bars()[1]?.high).toBe(2510);
    expect(service.bars()[1]?.close).toBe(2510);
    expect(service.bars()[1]?.volume).toBe(12);

    // 09:31 IST tick opens the 09:30 IST (04:00 UTC) bucket.
    frameSubject.next({
      type: 'TICK',
      seq: 3,
      ts: '2026-12-23T04:01:00Z',
      stock: 'TCS',
      ltp: 2520,
      volume: 3,
    });
    expect(service.bars().length).toBe(3);

    // Closed 09:15 IST bar arrives after the next bucket opened; it must update in place.
    frameSubject.next({
      type: 'CANDLE',
      seq: 4,
      ts: '2026-12-23T04:00:00.050Z',
      stock: 'TCS',
      tf: '15m',
      candle: {
        stock_id: 56,
        bucket_time: '2026-12-23T03:45:00Z',
        open: '2500',
        high: '2515',
        low: '2499',
        close: '2512',
        volume: 20,
      },
    });
    expect(service.bars().length).toBe(3);
    expect(service.bars()[1]?.close).toBe(2512);
    expect(service.bars()[1]?.volume).toBe(20);
    expect(service.bars()[2]?.time).toBe(Date.parse('2026-12-23T04:00:00Z') / 1000);
  });

  it('exposes live order-book buy/sell quantities and resets them on view switch', () => {
    service.activateView('TCS', '5m');
    const req = httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS'));
    req.flush({ candles: [] });

    frameSubject.next({
      type: 'TICK',
      seq: 1,
      ts: '2026-12-23T03:46:00Z',
      stock: 'TCS',
      ltp: 2500,
      volume: 5,
      buy_qty: 1200,
      sell_qty: 800,
    });
    expect(service.orderBook()).toEqual({ buyQty: 1200, sellQty: 800 });

    service.activateView('INFY', '5m');
    expect(service.orderBook()).toBeNull();
    httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/INFY')).flush({ candles: [] });
  });

  it('keeps history when the REST response arrives after a live tick', () => {
    service.activateView('TCS', '15m');
    const req = httpMock.expectOne((r) => r.url.startsWith('/api/v1/candles/TCS'));

    frameSubject.next({
      type: 'TICK',
      seq: 1,
      ts: '2026-12-23T03:46:00Z',
      stock: 'TCS',
      ltp: 2500,
      volume: 1,
    });
    expect(service.bars().length).toBe(1);

    req.flush({
      candles: [
        {
          bucket_time: '2026-12-22T10:00:00Z',
          open: '2490',
          high: '2510',
          low: '2480',
          close: '2505',
          volume: 100,
        },
      ],
    });
    expect(service.bars().length).toBe(2);
    expect(service.bars()[0]?.close).toBe(2505);
    expect(service.bars()[1]?.time).toBe(Date.parse('2026-12-23T03:45:00Z') / 1000);
    expect(service.bars()[1]?.close).toBe(2500);
  });
});
