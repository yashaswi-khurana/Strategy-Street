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
import { ChartAdapter } from './lightweight-charts.adapter';

function createNoopAdapter(): ChartAdapter {
  return {
    mount: () => undefined,
    setData: () => undefined,
    updateBar: () => undefined,
    scheduleTickUpdate: () => undefined,
    setOverlays: () => undefined,
    setSubcharts: () => undefined,
    setMarkers: () => undefined,
    setEquityCurve: () => undefined,
    destroy: () => undefined,
  };
}

describe('ChartPageComponent', () => {
  let fixture: ComponentFixture<ChartPageComponent>;
  let httpMock: HttpTestingController;
  let watchSlotSpy: jasmine.Spy;
  let unwatchSlotSpy: jasmine.Spy;

  function flushPending(strategies = [
    { id: 's1', name: 'EMA Cross', description: 'Trend', current_version: 2, latest_version_id: 'v1' },
    { id: 's2', name: 'RSI Mean', description: 'Reversion', current_version: 1, latest_version_id: 'v2' },
  ]): void {
    httpMock
      .match((r) => r.url === '/api/v1/stocks')
      .forEach((req) => req.flush({ stocks: [{ symbol: 'TCS' }, { symbol: 'INFY' }, { symbol: 'RELIANCE' }] }));
    httpMock
      .match((r) => r.url === '/api/v1/strategies')
      .forEach((req) => req.flush({ strategies }));
    httpMock
      .match((r) => r.url.startsWith('/api/v1/candles/'))
      .forEach((req) => req.flush({ candles: [] }));
    httpMock
      .match((r) => r.url.includes('/indicators'))
      .forEach((req) => req.flush({ overlays: [], subcharts: [] }));
  }

  beforeEach(async () => {
    watchSlotSpy = jasmine.createSpy('watchSlot').and.returnValue(() => undefined);
    unwatchSlotSpy = jasmine.createSpy('unwatchSlot');

    await TestBed.configureTestingModule({
      imports: [ChartPageComponent],
      providers: [
        provideRouter([]),
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: CHART_ADAPTER_FACTORY, useValue: createNoopAdapter },
        {
          provide: MarketStreamService,
          useValue: {
            frame$: new Subject<Frame>().asObservable(),
            watch: jasmine.createSpy('watch').and.returnValue(() => undefined),
            watchSlot: watchSlotSpy,
            unwatchSlot: unwatchSlotSpy,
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
  });

  it('adds new charts for different stocks on + button click and supports removing them', () => {
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelectorAll('[data-testid="chart-pane"]').length).toBe(1);

    (el.querySelector('[data-testid="add-chart-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    flushPending();
    fixture.detectChanges();

    const panes = el.querySelectorAll('[data-testid="chart-pane"]');
    expect(panes.length).toBe(2);

    const selects = el.querySelectorAll<HTMLSelectElement>('[data-testid="chart-symbol-select"]');
    expect(selects[0]?.value).toBe('TCS');
    expect(selects[1]?.value).toBe('INFY');
    expect(watchSlotSpy).toHaveBeenCalledWith('chart-2', 'INFY', '5m');

    (panes[1]!.querySelector('[data-testid="remove-chart-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(el.querySelectorAll('[data-testid="chart-pane"]').length).toBe(1);
    expect(unwatchSlotSpy).toHaveBeenCalledWith('chart-2');
  });

  it('allows changing each chart stock independently via its dropdown', () => {
    const el = fixture.nativeElement as HTMLElement;
    (el.querySelector('[data-testid="add-chart-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    flushPending();
    fixture.detectChanges();

    const selects = el.querySelectorAll<HTMLSelectElement>('[data-testid="chart-symbol-select"]');
    selects[1]!.value = 'RELIANCE';
    selects[1]!.dispatchEvent(new Event('change'));
    fixture.detectChanges();
    flushPending();
    fixture.detectChanges();

    const updated = el.querySelectorAll<HTMLSelectElement>('[data-testid="chart-symbol-select"]');
    expect(updated[0]?.value).toBe('TCS');
    expect(updated[1]?.value).toBe('RELIANCE');
    expect(watchSlotSpy).toHaveBeenCalledWith('chart-2', 'RELIANCE', '5m');
  });

  it('assigns separate strategies to each chart via the pop-up modal', () => {
    const el = fixture.nativeElement as HTMLElement;
    (el.querySelector('[data-testid="add-chart-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    flushPending();
    fixture.detectChanges();

    // Open strategy pop-up for chart 2 and pick RSI Mean (v1 -> v2)
    const strategyBtns = el.querySelectorAll<HTMLButtonElement>('[data-testid="chart-strategy-btn"]');
    strategyBtns[1]!.click();
    fixture.detectChanges();

    expect(el.querySelector('[data-testid="strategy-picker-modal"]')).toBeTruthy();
    (el.querySelector('[data-testid="strategy-option-s2"]') as HTMLButtonElement).click();
    fixture.detectChanges();

    const indReq = httpMock.expectOne((r) => r.url.includes('/strategy-versions/v2/indicators'));
    expect(indReq.request.params.get('symbol')).toBe('INFY');
    indReq.flush({ overlays: [], subcharts: [] });
    fixture.detectChanges();

    expect(el.querySelector('[data-testid="strategy-picker-modal"]')).toBeNull();
    const updatedBtns = el.querySelectorAll<HTMLButtonElement>('[data-testid="chart-strategy-btn"]');
    expect(updatedBtns[0]?.textContent).toContain('None');
    expect(updatedBtns[1]?.textContent).toContain('RSI Mean (v1)');
  });

  it('allows changing each chart timeframe independently', () => {
    const el = fixture.nativeElement as HTMLElement;
    (el.querySelector('[data-testid="add-chart-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    flushPending();
    fixture.detectChanges();

    const panes = el.querySelectorAll('[data-testid="chart-pane"]');
    (panes[1]!.querySelector('[data-testid="chart-tf-15m"]') as HTMLButtonElement).click();
    fixture.detectChanges();

    const candleReq = httpMock.expectOne((r) => r.url.includes('/INFY') && r.url.includes('tf=15m'));
    candleReq.flush({ candles: [] });
    fixture.detectChanges();

    expect(panes[0]!.querySelector('[data-testid="chart-tf-5m"]')?.classList.contains('active')).toBeTrue();
    expect(panes[1]!.querySelector('[data-testid="chart-tf-15m"]')?.classList.contains('active')).toBeTrue();
    expect(watchSlotSpy).toHaveBeenCalledWith('chart-2', 'INFY', '15m');
  });
});
