import { provideHttpClient } from '@angular/common/http';
import {
  HttpTestingController,
  provideHttpClientTesting,
} from '@angular/common/http/testing';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { Subject } from 'rxjs';

import { Frame } from '../../core/ws/frames';
import { MarketStreamService } from '../../core/ws/market-stream.service';
import { ChartPageComponent } from './chart-page.component';
import { CHART_ADAPTER_FACTORY } from './chart.component';
import {
  ChartBar,
  ChartDisplayOptions,
  EquityPoint,
  OverlaySeriesConfig,
  SubchartConfig,
  TradeMarker,
} from './chart.models';
import {
  ChartAdapter,
  ChartAdapterCallbacks,
} from './lightweight-charts.adapter';

class RecordingAdapter implements ChartAdapter {
  overlays: Array<readonly OverlaySeriesConfig[]> = [];
  subcharts: Array<readonly SubchartConfig[]> = [];
  data: Array<readonly ChartBar[]> = [];
  displayOptions: ChartDisplayOptions[] = [];
  callbacks: ChartAdapterCallbacks = {};

  mount(
    _main: HTMLElement,
    _eq: HTMLElement | null,
    callbacks: ChartAdapterCallbacks,
  ): void {
    this.callbacks = callbacks;
  }
  setData(bars: readonly ChartBar[]): void {
    this.data.push(bars);
  }
  updateBar(_bar: ChartBar): void {}
  scheduleTickUpdate(_bar: ChartBar): void {}
  setOverlays(overlays: readonly OverlaySeriesConfig[]): void {
    this.overlays.push(overlays);
  }
  setSubcharts(subcharts: readonly SubchartConfig[]): void {
    this.subcharts.push(subcharts);
  }
  setMarkers(_markers: readonly TradeMarker[]): void {}
  setEquityCurve(_points: readonly EquityPoint[]): void {}
  setDisplayOptions(options: ChartDisplayOptions): void {
    this.displayOptions.push(options);
  }
  destroy(): void {}

  latestOverlayNames(): string[] {
    return (this.overlays[this.overlays.length - 1] ?? []).map((o) => o.name);
  }

  latestDataLength(): number {
    return this.data[this.data.length - 1]?.length ?? 0;
  }
}

function sampleCandles(count = 40) {
  const start = Date.UTC(2026, 0, 5, 3, 45, 0);
  return Array.from({ length: count }, (_, i) => {
    const close = 100 + i * 0.4 + Math.sin(i / 3) * 1.2;
    const open = close - 0.25;
    return {
      bucket_time: new Date(start + i * 300_000).toISOString(),
      open,
      high: close + 0.6,
      low: open - 0.6,
      close,
      volume: 1000 + i * 20,
      oi: 0,
      is_filled: false,
    };
  });
}

describe('Chart workspace indicators and watchlist', () => {
  let fixture: ComponentFixture<ChartPageComponent>;
  let httpMock: HttpTestingController;
  let frameSubject: Subject<Frame>;
  let adapter: RecordingAdapter;

  function flushPending(candles = sampleCandles()): void {
    httpMock
      .match((r) => r.url === '/api/v1/stocks')
      .forEach((req) =>
        req.flush({
          stocks: [
            { symbol: 'TCS' },
            { symbol: 'INFY' },
            { symbol: 'RELIANCE' },
          ],
        }),
      );
    httpMock
      .match((r) => r.url === '/api/v1/strategies')
      .forEach((req) => req.flush({ strategies: [] }));
    httpMock
      .match((r) => r.url.startsWith('/api/v1/candles/'))
      .forEach((req) => req.flush({ candles }));
  }

  beforeEach(async () => {
    localStorage.clear();
    adapter = new RecordingAdapter();
    frameSubject = new Subject<Frame>();

    await TestBed.configureTestingModule({
      imports: [ChartPageComponent],
      providers: [
        provideRouter([]),
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: CHART_ADAPTER_FACTORY, useValue: () => adapter },
        {
          provide: MarketStreamService,
          useValue: {
            frame$: frameSubject.asObservable(),
            watch: () => () => undefined,
            watchSlot: () => () => undefined,
            unwatchSlot: () => undefined,
          },
        },
      ],
    }).compileComponents();

    httpMock = TestBed.inject(HttpTestingController);
    fixture = TestBed.createComponent(ChartPageComponent);
    fixture.detectChanges();
    flushPending();
    fixture.detectChanges();
  });

  afterEach(() => {
    httpMock.verify();
    localStorage.clear();
  });

  it('adds, edits, hides, and removes built-in indicators with workspace persistence', () => {
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('[data-testid="chart-indicators-btn"]')?.textContent).toContain(
      'Indicators',
    );

    (el.querySelector('[data-testid="chart-indicators-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="indicator-picker-modal"]')).toBeTruthy();

    const search = el.querySelector('[data-testid="indicator-search"]') as HTMLInputElement;
    search.value = 'ema';
    search.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="indicator-option-ema"]')).toBeTruthy();
    expect(el.querySelector('[data-testid="indicator-option-rsi"]')).toBeNull();

    (el.querySelector('[data-testid="indicator-option-ema"]') as HTMLButtonElement).click();
    fixture.detectChanges();

    expect(el.querySelectorAll('[data-testid="indicator-legend"]').length).toBe(1);
    expect(el.querySelector('[data-testid="indicator-legend"]')?.textContent).toContain(
      'EMA 20',
    );
    expect(adapter.latestOverlayNames()).toContain('EMA 20');

    const stored = JSON.parse(
      localStorage.getItem('ss_chart_workspace_v1') ?? '{}',
    ) as { charts?: Array<{ indicators?: unknown[] }> };
    expect(stored.charts?.[0]?.indicators?.length).toBe(1);

    // Edit period via settings modal
    (el.querySelector('[data-testid^="indicator-settings-btn-"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="indicator-settings-modal"]')).toBeTruthy();
    const period = el.querySelector('[data-testid="indicator-param-period"]') as HTMLInputElement;
    period.value = '10';
    period.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    (el.querySelector('[data-testid="indicator-settings-ok-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();

    expect(el.querySelector('[data-testid="indicator-legend"]')?.textContent).toContain(
      'EMA 10',
    );
    expect(adapter.latestOverlayNames()).toContain('EMA 10');

    // Hide and show
    (el.querySelector('[data-testid^="indicator-toggle-eye-"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(
      el.querySelector('[data-testid="indicator-legend"]')?.classList.contains('dim'),
    ).toBeTrue();
    expect(adapter.latestOverlayNames()).not.toContain('EMA 10');
    (el.querySelector('[data-testid^="indicator-toggle-eye-"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(adapter.latestOverlayNames()).toContain('EMA 10');

    // Remove
    (el.querySelector('[data-testid^="indicator-remove-btn-"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(el.querySelectorAll('[data-testid="indicator-legend"]').length).toBe(0);
  });

  it('lists CVD in the indicator picker and adds it as a subchart', () => {
    const el = fixture.nativeElement as HTMLElement;
    (el.querySelector('[data-testid="chart-indicators-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    (el.querySelector('[data-testid="indicator-category-Volume"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="indicator-option-cvd"]')).toBeTruthy();

    (el.querySelector('[data-testid="indicator-option-cvd"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="indicator-legend"]')?.textContent).toContain('CVD');
    const latestSubcharts = adapter.subcharts[adapter.subcharts.length - 1] ?? [];
    expect(latestSubcharts.some((s) => s.name === 'CVD')).toBeTrue();
  });

  it('adds the previous-day S/R indicator with next-day lines', () => {
    const el = fixture.nativeElement as HTMLElement;
    (el.querySelector('[data-testid="chart-indicators-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    const search = el.querySelector('[data-testid="indicator-search"]') as HTMLInputElement;
    search.value = 'previous-day';
    search.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="indicator-option-prev_day_sr"]')).toBeTruthy();
    (el.querySelector('[data-testid="indicator-option-prev_day_sr"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    const names = adapter.latestOverlayNames();
    expect(names).toContain('prev_day_high');
    expect(names).toContain('prev_day_low');
    expect(names).toContain('next_day_high');
    expect(names).toContain('next_day_low');
    const subs = adapter.subcharts[adapter.subcharts.length - 1] ?? [];
    expect(subs.some((s) => s.name === 'day_range_pct')).toBeTrue();
  });

  it('shows latest OHLC values and percentage change in the chart legend', () => {
    const el = fixture.nativeElement as HTMLElement;
    const ohlc = el.querySelector('.legend-ohlc')?.textContent ?? '';
    expect(ohlc).toContain('O ');
    expect(ohlc).toContain('H ');
    expect(ohlc).toContain('C ');
    expect(el.querySelector('.legend-change')?.textContent).toContain('%');
  });

  it('saves indicator color overrides from the settings modal', () => {
    const el = fixture.nativeElement as HTMLElement;
    (el.querySelector('[data-testid="chart-indicators-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    (el.querySelector('[data-testid="indicator-option-ema"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    (el.querySelector('[data-testid^="indicator-settings-btn-"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    const color = el.querySelector('[data-testid="indicator-color-ema"]') as HTMLInputElement;
    expect(color).toBeTruthy();
    color.value = '#ff00aa';
    color.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    (el.querySelector('[data-testid="indicator-settings-ok-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    const latest = adapter.overlays[adapter.overlays.length - 1] ?? [];
    expect(latest.find((o) => o.name === 'EMA 20')?.color).toBe('#ff00aa');
  });

  it('hides individual indicator series from the settings modal and legend chip', () => {
    const el = fixture.nativeElement as HTMLElement;
    (el.querySelector('[data-testid="chart-indicators-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    const search = el.querySelector('[data-testid="indicator-search"]') as HTMLInputElement;
    search.value = 'bollinger';
    search.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    (el.querySelector('[data-testid="indicator-option-bollinger"]') as HTMLButtonElement).click();
    fixture.detectChanges();

    expect(adapter.latestOverlayNames()).toContain('BB Upper 2');
    (el.querySelector('[data-testid^="indicator-settings-btn-"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    const upper = el.querySelector(
      '[data-testid="indicator-series-visible-upper"]',
    ) as HTMLInputElement;
    expect(upper.checked).toBeTrue();
    upper.checked = false;
    upper.dispatchEvent(new Event('change'));
    fixture.detectChanges();
    (el.querySelector('[data-testid="indicator-settings-ok-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();

    expect(adapter.latestOverlayNames()).not.toContain('BB Upper 2');
    expect(adapter.latestOverlayNames()).toContain('BB Basis 20');
    const stored = JSON.parse(
      localStorage.getItem('ss_chart_workspace_v1') ?? '{}',
    ) as {
      charts?: Array<{
        indicators?: Array<{ seriesStyles?: Record<string, { visible?: boolean }> }>;
      }>;
    };
    expect(
      stored.charts?.[0]?.indicators?.[0]?.seriesStyles?.['upper']?.visible,
    ).toBeFalse();
    const chip = (): HTMLElement | null =>
      el.querySelector(
        '[data-testid^="indicator-series-toggle-"][data-testid$="-upper"]',
      );
    expect(chip()?.classList.contains('dim')).toBeTrue();

    (chip() as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(adapter.latestOverlayNames()).toContain('BB Upper 2');
    expect(chip()?.classList.contains('dim')).toBeFalse();
  });

  it('adds and removes a normalized compare-symbol overlay', () => {
    const el = fixture.nativeElement as HTMLElement;
    (el.querySelector('[data-testid="chart-compare-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="compare-symbol-modal"]')).toBeTruthy();
    (el.querySelector('[data-testid="compare-option-INFY"]') as HTMLButtonElement).click();
    fixture.detectChanges();

    const compareReq = httpMock.expectOne((r) => r.url.includes('/candles/INFY'));
    compareReq.flush({ candles: sampleCandles() });
    fixture.detectChanges();

    expect(el.querySelector('[data-testid="compare-legend"]')?.textContent).toContain(
      'Compare INFY',
    );
    expect(adapter.latestOverlayNames()).toContain('Compare INFY');

    (el.querySelector('[data-testid="compare-remove-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="compare-legend"]')).toBeNull();
    expect(adapter.latestOverlayNames()).not.toContain('Compare INFY');
  });

  it('updates chart display options from the settings modal', () => {
    const el = fixture.nativeElement as HTMLElement;
    (el.querySelector('[data-testid="chart-settings-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="chart-settings-modal"]')).toBeTruthy();

    const volume = el.querySelector('[data-testid="chart-setting-volume"]') as HTMLInputElement;
    volume.checked = false;
    volume.dispatchEvent(new Event('change'));
    const upColor = el.querySelector('[data-testid="chart-setting-up-color"]') as HTMLInputElement;
    upColor.value = '#00ff00';
    upColor.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    (el.querySelector('[data-testid="chart-settings-ok-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();

    expect(el.querySelector('[data-testid="chart-settings-modal"]')).toBeNull();
    const latest = adapter.displayOptions[adapter.displayOptions.length - 1];
    expect(latest?.volumeVisible).toBeFalse();
    expect(latest?.upColor).toBe('#00ff00');
  });

  it('filters the watchlist symbols', () => {
    const el = fixture.nativeElement as HTMLElement;
    const input = el.querySelector('[data-testid="watchlist-search"]') as HTMLInputElement;
    input.value = 'inf';
    input.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    const rows = el.querySelectorAll('.rail-row');
    expect(rows.length).toBe(1);
    expect(rows[0]!.textContent).toContain('INFY');
  });

  it('enters bar replay, steps bars, and restores the live dataset on exit', () => {
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('[data-testid="replay-controls"]')).toBeNull();

    (el.querySelector('[data-testid="chart-replay-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="replay-controls"]')).toBeTruthy();
    expect(adapter.latestDataLength()).toBe(1);

    (el.querySelector('[data-testid="replay-next-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(adapter.latestDataLength()).toBe(2);
    expect(el.querySelector('[data-testid="replay-readout"]')?.textContent).toContain(
      '2 / 40',
    );

    (el.querySelector('[data-testid="replay-exit-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="replay-controls"]')).toBeNull();
    expect(adapter.latestDataLength()).toBe(40);
  });

  it('extends the replay snapshot when older history loads during replay', async () => {
    const el = fixture.nativeElement as HTMLElement;
    (el.querySelector('[data-testid="chart-replay-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(adapter.latestDataLength()).toBe(1);

    adapter.callbacks.onRangeChange?.({ from: 2, to: 10 });
    await new Promise((resolve) => setTimeout(resolve, 0));

    const olderReq = httpMock.expectOne((r) =>
      r.url.includes('/api/v1/candles/'),
    );
    olderReq.flush({
      candles: [
        {
          bucket_time: '2026-01-05T03:40:00.000Z',
          open: 98.5,
          high: 99.5,
          low: 98,
          close: 99,
          volume: 900,
          oi: 0,
          is_filled: false,
        },
      ],
    });
    await new Promise((resolve) => setTimeout(resolve, 0));
    fixture.detectChanges();
    fixture.detectChanges();

    expect(adapter.latestDataLength()).toBe(2);
    expect(
      el.querySelector('[data-testid="replay-readout"]')?.textContent,
    ).toContain('2 / 41');
  });

  it('creates a price alert and marks it triggered when live price crosses', () => {
    const candles = sampleCandles();
    const lastClose = candles[candles.length - 1]!.close;
    const target = lastClose + 0.5;
    const el = fixture.nativeElement as HTMLElement;

    (el.querySelector('[data-testid="chart-alert-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="price-alert-modal"]')).toBeTruthy();

    const priceInput = el.querySelector('[data-testid="price-alert-price"]') as HTMLInputElement;
    priceInput.value = String(target);
    priceInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    (el.querySelector('[data-testid="price-alert-create-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();

    expect(el.querySelector('[data-testid="price-alert-row"]')?.textContent).toContain(
      'Active',
    );

    frameSubject.next({
      type: 'TICK',
      seq: 2,
      ts: candles[candles.length - 1]!.bucket_time,
      stock: 'TCS',
      ltp: target + 1,
      volume: 10,
    } as Frame);
    fixture.detectChanges();

    expect(el.querySelector('[data-testid="price-alert-row"]')?.textContent).toContain(
      'Triggered',
    );
    expect(el.querySelector('[data-testid="chart-alert-btn"]')?.textContent).toContain(
      'Alert',
    );

    (el.querySelector('[data-testid="price-alert-delete-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(el.querySelectorAll('[data-testid="price-alert-row"]').length).toBe(0);
  });

  it('ignores snapshot frames without candles instead of throwing', () => {
    expect(() => {
      frameSubject.next({
        type: 'SNAPSHOT',
        seq: 1,
        ts: '2026-12-26T14:04:43Z',
        stock: 'TCS',
        tf: '5m',
      } as unknown as Frame);
      fixture.detectChanges();
    }).not.toThrow();
  });
});
