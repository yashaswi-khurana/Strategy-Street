import { ComponentFixture, TestBed } from '@angular/core/testing';

import {
  CHART_ADAPTER_FACTORY,
  ChartComponent,
} from './chart.component';
import {
  ChartBar,
  EquityPoint,
  OverlaySeriesConfig,
  SubchartConfig,
  TradeMarker,
} from './chart.models';
import {
  ChartAdapter,
  ChartAdapterCallbacks,
} from './lightweight-charts.adapter';

class FakeChartAdapter implements ChartAdapter {
  mounted = false;
  destroyed = false;
  callbacks: ChartAdapterCallbacks = {};
  setDataCalls: Array<readonly ChartBar[]> = [];
  updateBarCalls: ChartBar[] = [];
  tickUpdateCalls: ChartBar[] = [];
  overlaysCalls: Array<readonly OverlaySeriesConfig[]> = [];
  subchartsCalls: Array<readonly SubchartConfig[]> = [];
  markersCalls: Array<readonly TradeMarker[]> = [];
  equityCalls: Array<readonly EquityPoint[]> = [];

  mount(
    _main: HTMLElement,
    _eq: HTMLElement | null,
    callbacks: ChartAdapterCallbacks,
  ): void {
    this.mounted = true;
    this.callbacks = callbacks;
  }

  setData(bars: readonly ChartBar[]): void {
    this.setDataCalls.push(bars);
  }

  updateBar(bar: ChartBar): void {
    this.updateBarCalls.push(bar);
  }

  scheduleTickUpdate(bar: ChartBar): void {
    this.tickUpdateCalls.push(bar);
  }

  setOverlays(overlays: readonly OverlaySeriesConfig[]): void {
    this.overlaysCalls.push(overlays);
  }

  setSubcharts(subcharts: readonly SubchartConfig[]): void {
    this.subchartsCalls.push(subcharts);
  }

  setMarkers(markers: readonly TradeMarker[]): void {
    this.markersCalls.push(markers);
  }

  setEquityCurve(points: readonly EquityPoint[]): void {
    this.equityCalls.push(points);
  }

  destroy(): void {
    this.destroyed = true;
  }
}

describe('ChartComponent', () => {
  let fakeAdapter: FakeChartAdapter;
  let fixture: ComponentFixture<ChartComponent>;

  beforeEach(async () => {
    fakeAdapter = new FakeChartAdapter();

    await TestBed.configureTestingModule({
      imports: [ChartComponent],
      providers: [
        { provide: CHART_ADAPTER_FACTORY, useValue: () => fakeAdapter },
      ],
    }).compileComponents();

    fixture = TestBed.createComponent(ChartComponent);
    fixture.componentRef.setInput('symbol', 'TCS');
    fixture.componentRef.setInput('timeframe', '5m');
    fixture.detectChanges();
  });

  it('mounts adapter and forwards initial inputs without network calls', () => {
    expect(fakeAdapter.mounted).toBeTrue();
    expect(fakeAdapter.setDataCalls.length).toBe(1);
    const badge = fixture.nativeElement.querySelector('[data-testid="chart-live-badge"]') as HTMLElement;
    expect(badge.textContent?.trim()).toBe('HISTORICAL');
  });

  it('uses incremental updateBar/scheduleTickUpdate instead of setData on live updates', () => {
    const bar: ChartBar = {
      time: 1700000000,
      open: 100,
      high: 105,
      low: 99,
      close: 104,
      volume: 500,
      isFilled: false,
    };

    fixture.componentRef.setInput('liveUpdate', { bar, isTick: false });
    fixture.detectChanges();
    expect(fakeAdapter.updateBarCalls.length).toBe(1);
    expect(fakeAdapter.setDataCalls.length).toBe(1);

    fixture.componentRef.setInput('liveUpdate', { bar: { ...bar, close: 106 }, isTick: true });
    fixture.detectChanges();
    expect(fakeAdapter.tickUpdateCalls.length).toBe(1);
    expect(fakeAdapter.setDataCalls.length).toBe(1);
  });

  it('shows live-only note on 1s timeframe and backfill pill when backfilling', () => {
    fixture.componentRef.setInput('timeframe', '1s');
    fixture.componentRef.setInput('backfillProgress', {
      barsFetched: 120,
      barsExpected: 300,
      status: 'running',
    });
    fixture.componentRef.setInput('isLive', true);
    fixture.detectChanges();

    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('[data-testid="live-only-note"]')).toBeTruthy();
    expect(el.querySelector('[data-testid="live-only-note"]')?.textContent).toContain('35 days');
    expect(el.querySelector('[data-testid="backfill-pill"]')?.textContent).toContain('120/300');
    expect(el.querySelector('[data-testid="chart-live-badge"]')?.textContent?.trim()).toBe('LIVE');
  });

  it('displays forward-filled tooltip and trade marker tooltip on hover', async () => {
    const filledBar: ChartBar = {
      time: 1700000300,
      open: 100,
      high: 100,
      low: 100,
      close: 100,
      volume: 0,
      isFilled: true,
    };
    const marker: TradeMarker = {
      id: 'm1',
      time: 1700000300,
      side: 'BUY',
      price: 100,
      qty: 10,
      pnl: 250,
    };

    fakeAdapter.callbacks.onBarHover?.({ bar: filledBar, markers: [marker] });
    await Promise.resolve();
    fixture.detectChanges();

    const readout = fixture.nativeElement.querySelector('[data-testid="hover-readout"]') as HTMLElement;
    expect(readout.textContent).toContain('Forward-filled (missing bar)');
    expect(readout.textContent).toContain('BUY 10@100.00');
    expect(readout.textContent).toContain('PnL: 250.00');
  });

  it('destroys adapter on component destroy', () => {
    fixture.destroy();
    expect(fakeAdapter.destroyed).toBeTrue();
  });
});
