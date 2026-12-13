import { provideHttpClient } from '@angular/common/http';
import {
  HttpTestingController,
  provideHttpClientTesting,
} from '@angular/common/http/testing';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Subject } from 'rxjs';

import { MarketStreamService } from '../../core/ws/market-stream.service';
import { ChartDataService } from './chart-data.service';
import { SignalInspectorComponent } from './signal-inspector.component';

describe('SignalInspectorComponent', () => {
  let httpMock: HttpTestingController;

  beforeEach(() => {
    TestBed.configureTestingModule({
      imports: [SignalInspectorComponent],
      providers: [
        ChartDataService,
        provideHttpClient(),
        provideHttpClientTesting(),
        {
          provide: MarketStreamService,
          useValue: { frame$: new Subject(), watch: () => undefined },
        },
      ],
    });
    httpMock = TestBed.inject(HttpTestingController);
  });

  afterEach(() => httpMock.verify());

  it('opens on the first fill and steps between bars', () => {
    const fixture = TestBed.createComponent(SignalInspectorComponent);
    fixture.componentRef.setInput('versionId', 'ver-1');
    fixture.componentRef.setInput('symbol', 'TCS');
    fixture.componentRef.setInput('timeframe', '5m');
    fixture.detectChanges();

    const req = httpMock.expectOne((r) =>
      r.url.includes('/strategy-versions/ver-1/indicators'),
    );
    expect(req.request.params.get('trace')).toBe('1');
    req.flush({
      debug: {
        config: {
          timeframe: '5m',
          initial_capital: 100000,
          signal_lag_bars: 1,
          sizing_rule: 'fixed_capital',
          segment: 'equity_intraday',
          cost_config_version: 'v1',
        },
        summary: { trades: 1, net_pnl: 195.5 },
        bars: [
          {
            time: 1704095100,
            open: 100,
            high: 101,
            low: 99,
            close: 100,
            volume: 1000,
            signal: 0,
            exec_signal: 0,
            indicators: { ema: 99.5 },
            position: null,
            equity: 100000,
            events: [],
            notes: [],
          },
          {
            time: 1704095400,
            open: 100,
            high: 103,
            low: 100,
            close: 102,
            volume: 1200,
            signal: 1,
            exec_signal: 1,
            indicators: { ema: 100.5 },
            position: {
              side: 'BUY',
              qty: 100,
              entry_price: 100,
              entry_time: '2024-01-01T09:20:00+05:30',
              stop_price: null,
              take_profit_price: null,
            },
            equity: 100200,
            events: [
              {
                type: 'entry',
                reason: 'signal',
                side: 'BUY',
                qty: 100,
                price: 100,
                charges: 4.5,
              },
            ],
            notes: [],
          },
        ],
      },
    });
    fixture.detectChanges();

    // Starts on the first bar that has a fill.
    expect(readout(fixture)).toContain('2 / 2');
    expect(fixture.nativeElement.textContent).toContain('strategy signal');
    expect(fixture.nativeElement.textContent).toContain('ema');

    click(fixture, 'Previous bar');
    expect(readout(fixture)).toContain('1 / 2');
    expect(fixture.nativeElement.textContent).toContain('No order on this bar.');

    const closeSpy = jasmine.createSpy('close');
    fixture.componentInstance.close.subscribe(closeSpy);
    click(fixture, 'Close signal inspector');
    expect(closeSpy).toHaveBeenCalled();
  });

  function readout(fixture: ComponentFixture<SignalInspectorComponent>): string {
    const el = fixture.nativeElement.querySelector(
      '[data-testid="signal-inspector-readout"]',
    );
    return el?.textContent ?? '';
  }

  function click(
    fixture: ComponentFixture<SignalInspectorComponent>,
    label: string,
  ): void {
    const btn = fixture.nativeElement.querySelector(
      `[aria-label="${label}"]`,
    ) as HTMLButtonElement | null;
    btn?.click();
    fixture.detectChanges();
  }
});
