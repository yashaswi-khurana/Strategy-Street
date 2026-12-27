import { provideHttpClient } from '@angular/common/http';
import {
  HttpTestingController,
  provideHttpClientTesting,
} from '@angular/common/http/testing';
import { Component } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import {
  ActivatedRoute,
  ActivatedRouteSnapshot,
  DetachedRouteHandle,
  RouteReuseStrategy,
  Router,
  RouterOutlet,
  provideRouter,
} from '@angular/router';
import { Subject } from 'rxjs';

import { Frame } from '../../core/ws/frames';
import { MarketStreamService } from '../../core/ws/market-stream.service';
import { ChartPageComponent } from './chart-page.component';
import { ChartRouteReuseStrategy } from './chart-route-reuse.strategy';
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
  let frameSubject: Subject<Frame>;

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
    localStorage.removeItem('ss_chart_workspace_v1');
    watchSlotSpy = jasmine.createSpy('watchSlot').and.returnValue(() => undefined);
    unwatchSlotSpy = jasmine.createSpy('unwatchSlot');
    frameSubject = new Subject<Frame>();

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
            frame$: frameSubject.asObservable(),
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

  it('renders a buy/sell order-book pie overlay in the chart corner on live ticks', () => {
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('[data-testid="orderbook-pie"]')).toBeNull();

    frameSubject.next({
      type: 'TICK',
      seq: 1,
      ts: '2026-12-23T03:46:00Z',
      stock: 'TCS',
      ltp: 2500,
      volume: 5,
      buy_qty: 1500,
      sell_qty: 500,
    });
    fixture.detectChanges();

    const pie = el.querySelector('[data-testid="orderbook-pie"]') as HTMLElement;
    expect(pie).toBeTruthy();
    expect(pie.getAttribute('aria-label')).toContain('Buy quantity 1,500 (75%)');
    expect(pie.textContent).toContain('B 75%');
    expect(pie.textContent).toContain('S 25%');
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

    const btns = el.querySelectorAll<HTMLButtonElement>('[data-testid="chart-symbol-btn"]');
    expect(btns[0]?.textContent).toContain('TCS');
    expect(btns[1]?.textContent).toContain('INFY');
    expect(watchSlotSpy).toHaveBeenCalledWith('chart-2', 'INFY', '5m');

    (panes[1]!.querySelector('[data-testid="remove-chart-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(el.querySelectorAll('[data-testid="chart-pane"]').length).toBe(1);
    expect(unwatchSlotSpy).toHaveBeenCalledWith('chart-2');
  });

  it('allows changing each chart stock independently via its searchable popup', () => {
    const el = fixture.nativeElement as HTMLElement;
    (el.querySelector('[data-testid="add-chart-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    flushPending();
    fixture.detectChanges();

    const btns = el.querySelectorAll<HTMLButtonElement>('[data-testid="chart-symbol-btn"]');
    btns[1]!.click();
    fixture.detectChanges();

    const search = el.querySelector('[data-testid="stock-picker-search"]') as HTMLInputElement;
    expect(search).toBeTruthy();
    search.value = 'REL';
    search.dispatchEvent(new Event('input'));
    fixture.detectChanges();

    (el.querySelector('[data-testid="stock-option-RELIANCE"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    flushPending();
    fixture.detectChanges();

    const updated = el.querySelectorAll<HTMLButtonElement>('[data-testid="chart-symbol-btn"]');
    expect(updated[0]?.textContent).toContain('TCS');
    expect(updated[1]?.textContent).toContain('RELIANCE');
    expect(watchSlotSpy).toHaveBeenCalledWith('chart-2', 'RELIANCE', '5m');
  });

  it('enlarges a chart with a blurred backdrop and reverses enlargement on the toggle button', () => {
    const el = fixture.nativeElement as HTMLElement;
    const pane = el.querySelector('[data-testid="chart-pane"]') as HTMLElement;
    const enlargeBtn = el.querySelector('[data-testid="chart-enlarge-btn"]') as HTMLButtonElement;

    expect(pane.classList.contains('enlarged')).toBeFalse();
    expect(el.querySelector('[data-testid="chart-enlarge-backdrop"]')).toBeNull();

    enlargeBtn.click();
    fixture.detectChanges();
    expect(pane.classList.contains('enlarged')).toBeTrue();
    expect(el.querySelector('[data-testid="chart-enlarge-backdrop"]')).toBeTruthy();
    expect(enlargeBtn.getAttribute('aria-label')).toBe('Restore chart size');

    enlargeBtn.click();
    fixture.detectChanges();
    expect(pane.classList.contains('enlarged')).toBeFalse();
    expect(el.querySelector('[data-testid="chart-enlarge-backdrop"]')).toBeNull();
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

  it('preserves selected strategy and runId when queryParams emit empty on return to /chart', () => {
    const el = fixture.nativeElement as HTMLElement;
    const route = TestBed.inject(ActivatedRoute);
    const queryParams$ = route.queryParams as Subject<Record<string, string>>;

    // Select strategy on primary chart
    (el.querySelector('[data-testid="chart-strategy-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    (el.querySelector('[data-testid="strategy-option-s1"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    httpMock.expectOne((r) => r.url.includes('/strategy-versions/v1/indicators')).flush({ overlays: [], subcharts: [] });
    fixture.detectChanges();

    // Simulate navigating back to /chart without query params
    if (typeof queryParams$.next === 'function') {
      queryParams$.next({});
      fixture.detectChanges();
    }

    expect(el.querySelector('[data-testid="chart-strategy-btn"]')?.textContent).toContain('EMA Cross (v2)');
  });

  it('attaches multiple strategies to one chart, removes one, and switches chart style', () => {
    const el = fixture.nativeElement as HTMLElement;

    // Attach first strategy (s1 -> v1)
    (el.querySelector('[data-testid="chart-strategy-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    (el.querySelector('[data-testid="strategy-option-s1"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    httpMock.expectOne((r) => r.url.includes('/strategy-versions/v1/indicators')).flush({
      overlays: [{ id: 'ema_fast', name: 'EMA Fast', color: '#38bdf8', data: [] }],
      subcharts: [],
    });
    fixture.detectChanges();

    // Attach second strategy (s2 -> v2)
    (el.querySelector('[data-testid="chart-strategy-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    (el.querySelector('[data-testid="strategy-option-s2"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    httpMock.match((r) => r.url.includes('/indicators')).forEach((r) =>
      r.flush({ overlays: [], subcharts: [] }),
    );
    fixture.detectChanges();

    expect(el.querySelectorAll('[data-testid="strategy-legend"]').length).toBe(2);
    expect(el.querySelector('[data-testid="chart-strategy-btn"]')?.textContent).toContain('2 strategies');

    // Remove the first strategy only
    (el.querySelector('[data-testid="strategy-remove-btn-att-s1-v1"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    httpMock.match((r) => r.url.includes('/indicators')).forEach((r) =>
      r.flush({ overlays: [], subcharts: [] }),
    );
    fixture.detectChanges();

    expect(el.querySelectorAll('[data-testid="strategy-legend"]').length).toBe(1);
    expect(el.querySelector('[data-testid="chart-strategy-btn"]')?.textContent).toContain('RSI Mean (v1)');

    // Switch chart style to Heikin Ashi
    (el.querySelector('[data-testid="chart-style-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    (el.querySelector('[data-testid="chart-style-heikin_ashi"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="chart-style-btn"]')?.textContent).toContain('Heikin Ashi');
  });

  it('hides and restores individual strategy series from the legend and style tab', () => {
    const el = fixture.nativeElement as HTMLElement;
    (el.querySelector('[data-testid="chart-strategy-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    (el.querySelector('[data-testid="strategy-option-s1"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    httpMock.expectOne((r) => r.url.includes('/strategy-versions/v1/indicators')).flush({
      overlays: [
        { id: 'vwap', name: 'vwap', color: '#38bdf8', data: [] },
        { id: 'ema', name: 'ema', color: '#ff9800', data: [] },
      ],
      subcharts: [],
    });
    fixture.detectChanges();

    const storedStyle = (name: string): { visible?: boolean } | undefined => {
      const stored = JSON.parse(
        localStorage.getItem('ss_chart_workspace_v1') ?? '{}',
      ) as {
        charts?: Array<{
          strategies?: Array<{ seriesStyles?: Record<string, { visible?: boolean }> }>;
        }>;
      };
      return stored.charts?.[0]?.strategies?.[0]?.seriesStyles?.[name];
    };
    const chip = (): HTMLButtonElement =>
      el.querySelector(
        '[data-testid="strategy-series-toggle-att-s1-v1-ema"]',
      ) as HTMLButtonElement;
    expect(chip()).toBeTruthy();
    chip().click();
    fixture.detectChanges();
    expect(chip().classList.contains('dim')).toBeTrue();
    expect(storedStyle('ema')?.visible).toBeFalse();

    chip().click();
    fixture.detectChanges();
    expect(chip().classList.contains('dim')).toBeFalse();
    expect(storedStyle('ema')?.visible).toBeTrue();

    (el.querySelector('[data-testid="strategy-settings-btn-att-s1-v1"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    (el.querySelector('[data-testid="settings-tab-style"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    const box = el.querySelector(
      '[data-testid="strategy-series-visible-vwap"]',
    ) as HTMLInputElement;
    expect(box).toBeTruthy();
    box.checked = false;
    box.dispatchEvent(new Event('change'));
    fixture.detectChanges();
    (el.querySelector('[data-testid="settings-ok-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(storedStyle('vwap')?.visible).toBeFalse();
  });
});

describe('ChartRouteReuseStrategy', () => {
  it('detaches and re-attaches only the chart route', () => {
    const strategy = new ChartRouteReuseStrategy();
    const chartRoute = { routeConfig: { path: 'chart' } } as ActivatedRouteSnapshot;
    const otherRoute = { routeConfig: { path: 'strategies' } } as ActivatedRouteSnapshot;
    const handle = {} as DetachedRouteHandle;

    expect(strategy.shouldDetach(chartRoute)).toBeTrue();
    expect(strategy.shouldDetach(otherRoute)).toBeFalse();

    strategy.store(chartRoute, handle);
    expect(strategy.shouldAttach(chartRoute)).toBeTrue();
    expect(strategy.shouldAttach(otherRoute)).toBeFalse();

    expect(strategy.retrieve(otherRoute)).toBeNull();
    expect(strategy.retrieve(chartRoute)).toBe(handle);
    // Angular Router may call retrieve() multiple times during attachment.
    expect(strategy.retrieve(chartRoute)).toBe(handle);
  });

  it('preserves added charts across real router navigation away and back to /chart', async () => {
    localStorage.removeItem('ss_chart_workspace_v1');
    @Component({ standalone: true, template: '<p>Other</p>' })
    class DummyOtherComponent {}

    @Component({
      standalone: true,
      imports: [RouterOutlet],
      template: '<router-outlet></router-outlet>',
    })
    class HostComponent {}

    await TestBed.resetTestingModule()
      .configureTestingModule({
        imports: [HostComponent, ChartPageComponent, DummyOtherComponent],
        providers: [
          provideRouter([
            { path: 'chart', component: ChartPageComponent },
            { path: 'other', component: DummyOtherComponent },
          ]),
          { provide: RouteReuseStrategy, useClass: ChartRouteReuseStrategy },
          provideHttpClient(),
          provideHttpClientTesting(),
          { provide: CHART_ADAPTER_FACTORY, useValue: createNoopAdapter },
          {
            provide: MarketStreamService,
            useValue: {
              frame$: new Subject<Frame>().asObservable(),
              watch: jasmine.createSpy('watch').and.returnValue(() => undefined),
              watchSlot: jasmine.createSpy('watchSlot').and.returnValue(() => undefined),
              unwatchSlot: jasmine.createSpy('unwatchSlot'),
            },
          },
        ],
      })
      .compileComponents();

    const router = TestBed.inject(Router);
    const http = TestBed.inject(HttpTestingController);
    const hostFixture = TestBed.createComponent(HostComponent);

    await router.navigateByUrl('/chart');
    hostFixture.detectChanges();
    http.match(() => true).forEach((r) => r.flush({ candles: [], stocks: [{ symbol: 'TCS' }, { symbol: 'INFY' }], strategies: [] }));
    hostFixture.detectChanges();

    const el = hostFixture.nativeElement as HTMLElement;
    (el.querySelector('[data-testid="add-chart-btn"]') as HTMLButtonElement).click();
    hostFixture.detectChanges();
    http.match(() => true).forEach((r) => r.flush({ candles: [] }));
    hostFixture.detectChanges();
    expect(el.querySelectorAll('[data-testid="chart-pane"]').length).toBe(2);

    await router.navigateByUrl('/other');
    hostFixture.detectChanges();
    expect(el.querySelectorAll('[data-testid="chart-pane"]').length).toBe(0);

    await router.navigateByUrl('/chart');
    hostFixture.detectChanges();
    expect(el.querySelectorAll('[data-testid="chart-pane"]').length).toBe(2);
    http.verify();
  });
});
