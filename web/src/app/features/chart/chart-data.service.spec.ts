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
});
