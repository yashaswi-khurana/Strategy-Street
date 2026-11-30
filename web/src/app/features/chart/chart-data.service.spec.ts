import { provideHttpClient } from '@angular/common/http';
import {
  HttpTestingController,
  provideHttpClientTesting,
} from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { Subject } from 'rxjs';

import { Frame } from '../../core/ws/frames';
import { MarketStreamService } from '../../core/ws/market-stream.service';
import { ChartDataService } from './chart-data.service';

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
});
