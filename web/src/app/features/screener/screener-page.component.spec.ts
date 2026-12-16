import { provideHttpClient } from '@angular/common/http';
import {
  HttpTestingController,
  provideHttpClientTesting,
} from '@angular/common/http/testing';
import { ComponentFixture, TestBed, fakeAsync, tick } from '@angular/core/testing';
import { provideRouter } from '@angular/router';

import { ScreenerPageComponent } from './screener-page.component';

const STRATEGIES = [
  { id: 's1', name: 'EMA Cross', current_version: 2, latest_version_id: 'v1' },
  { id: 's2', name: 'Combo', current_version: 1, latest_version_id: 'v2' },
];

const STOCKS = [
  { id: 1, symbol: 'TCS', name: 'Tata Consultancy', sector: 'IT' },
  { id: 2, symbol: 'INFY', name: 'Infosys', sector: 'IT' },
  { id: 3, symbol: 'WIPRO', name: 'Wipro', sector: 'IT' },
  { id: 4, symbol: 'RELIANCE', name: 'Reliance Industries', sector: 'Energy' },
];

describe('ScreenerPageComponent', () => {
  let httpMock: HttpTestingController;
  let fixture: ComponentFixture<ScreenerPageComponent>;

  async function setup(flushStocks = true) {
    await TestBed.configureTestingModule({
      imports: [ScreenerPageComponent],
      providers: [
        provideRouter([]),
        provideHttpClient(),
        provideHttpClientTesting(),
      ],
    }).compileComponents();
    httpMock = TestBed.inject(HttpTestingController);
    fixture = TestBed.createComponent(ScreenerPageComponent);
    fixture.detectChanges();
    httpMock.expectOne('/api/v1/strategies').flush({ strategies: STRATEGIES });
    if (flushStocks) {
      httpMock.expectOne('/api/v1/stocks').flush({ stocks: STOCKS });
    }
    fixture.detectChanges();
    return fixture;
  }

  afterEach(() => {
    fixture?.destroy();
    httpMock.verify();
  });

  function selectValue(testId: string, value: string): void {
    const el = fixture.nativeElement as HTMLElement;
    const select = el.querySelector(`[data-testid="${testId}"]`) as HTMLSelectElement;
    select.value = value;
    select.dispatchEvent(new Event('change'));
    fixture.detectChanges();
  }

  function scanParams(req: { request: { urlWithParams: string } }): URLSearchParams {
    const url = new URL(req.request.urlWithParams, 'http://localhost');
    return url.searchParams;
  }

  it('scans the selected strategy and filters results by signal and search', async () => {
    await setup();
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('[data-testid="screener-placeholder"]')).not.toBeNull();
    expect((el.querySelector('[data-testid="screener-scan-btn"]') as HTMLButtonElement).disabled).toBeTrue();

    selectValue('screener-strategy-select', 'v1');
    selectValue('screener-timeframe-select', '15m');
    const scanBtn = el.querySelector('[data-testid="screener-scan-btn"]') as HTMLButtonElement;
    expect(scanBtn.disabled).toBeFalse();
    scanBtn.click();
    fixture.detectChanges();

    const req = httpMock.expectOne((r) =>
      r.url.startsWith('/api/v1/strategy-versions/v1/screen?'),
    );
    const params = scanParams(req);
    expect(params.get('symbols')).toBe('TCS,INFY,WIPRO,RELIANCE');
    expect(params.get('tf')).toBe('15m');
    req.flush({
      version_id: 'v1',
      timeframe: '15m',
      generated_at: '2026-12-16T10:00:00Z',
      elapsed_ms: 42,
      results: [
        { symbol: 'WIPRO', signal: 0, state: 'HOLD', price: 100, bar_time: '2026-12-16T09:15:00+05:30' },
        { symbol: 'INFY', signal: -1, state: 'SELL', price: 99, bar_time: '2026-12-16T09:15:00+05:30' },
        { symbol: 'TCS', signal: 1, state: 'BUY', price: 101, bar_time: '2026-12-16T09:15:00+05:30' },
      ],
      errors: [{ symbol: 'FAIL', error: 'no candles found' }],
    });
    fixture.detectChanges();

    const rows = el.querySelectorAll('[data-testid^="screener-row-"]');
    expect(rows.length).toBe(3);
    expect(
      el.querySelector('[data-testid="screener-row-TCS"]')?.textContent,
    ).toContain('BUY');
    expect(
      el.querySelector('[data-testid="screener-signal-INFY"]')?.textContent?.trim(),
    ).toBe('SELL');
    expect(el.querySelector('[data-testid="screener-summary"]')?.textContent).toContain('3');
    expect(el.querySelector('[data-testid="screener-errors"]')?.textContent).toContain('FAIL');

    const tcsLink = el.querySelector('[data-testid="screener-chart-TCS"]') as HTMLAnchorElement;
    const href = tcsLink.getAttribute('href') ?? '';
    expect(href).toContain('symbol=TCS');
    expect(href).toContain('tf=15m');
    expect(href).toContain('strategy=s1');

    (el.querySelector('[data-testid="screener-filter-sell"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(el.querySelectorAll('[data-testid^="screener-row-"]').length).toBe(1);
    expect(el.querySelector('[data-testid="screener-row-INFY"]')).not.toBeNull();

    (el.querySelector('[data-testid="screener-filter-all"]') as HTMLButtonElement).click();
    const search = el.querySelector('[data-testid="screener-search-input"]') as HTMLInputElement;
    search.value = 'tata';
    search.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(el.querySelectorAll('[data-testid^="screener-row-"]').length).toBe(1);
    expect(el.querySelector('[data-testid="screener-row-TCS"]')).not.toBeNull();

    selectValue('screener-timeframe-select', '1h');
    expect(el.querySelectorAll('[data-testid^="screener-row-"]').length).toBe(0);
    expect(el.querySelector('[data-testid="screener-placeholder"]')).not.toBeNull();
  });

  it('scans specific symbols when that universe is selected', async () => {
    await setup();
    selectValue('screener-strategy-select', 'v2');
    selectValue('screener-universe-select', 'symbols');
    const el = fixture.nativeElement as HTMLElement;
    const input = el.querySelector('[data-testid="screener-symbols-input"]') as HTMLInputElement;
    input.value = 'tcs, infy';
    input.dispatchEvent(new Event('input'));
    fixture.detectChanges();

    (el.querySelector('[data-testid="screener-scan-btn"]') as HTMLButtonElement).click();
    const req = httpMock.expectOne((r) =>
      r.url.startsWith('/api/v1/strategy-versions/v2/screen?'),
    );
    expect(scanParams(req).get('symbols')).toBe('TCS,INFY');
    req.flush({
      version_id: 'v2',
      timeframe: '5m',
      generated_at: '2026-12-16T10:00:00Z',
      results: [],
      errors: [],
    });
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="screener-empty"]')).not.toBeNull();
  });

  it('shows the server error in the banner when a scan fails', async () => {
    await setup();
    selectValue('screener-strategy-select', 'v1');
    const el = fixture.nativeElement as HTMLElement;
    (el.querySelector('[data-testid="screener-scan-btn"]') as HTMLButtonElement).click();
    const req = httpMock.expectOne((r) =>
      r.url.startsWith('/api/v1/strategy-versions/v1/screen?'),
    );
    req.flush(
      {
        error: {
          code: 'screener_unavailable',
          message: 'failed to scan stocks',
          details: [],
        },
      },
      { status: 502, statusText: 'Bad Gateway' },
    );
    fixture.detectChanges();

    expect(
      (el.querySelector('[data-testid="screener-banner"]') as HTMLElement).textContent,
    ).toContain('failed to scan stocks');
    expect(
      (el.querySelector('[data-testid="screener-scan-btn"]') as HTMLButtonElement).disabled,
    ).toBeFalse();
    expect(el.querySelector('[data-testid="screener-placeholder"]')).not.toBeNull();
  });

  it('rescans automatically when auto refresh is enabled', fakeAsync(() => {
    TestBed.configureTestingModule({
      imports: [ScreenerPageComponent],
      providers: [
        provideRouter([]),
        provideHttpClient(),
        provideHttpClientTesting(),
      ],
    }).compileComponents();
    httpMock = TestBed.inject(HttpTestingController);
    fixture = TestBed.createComponent(ScreenerPageComponent);
    fixture.detectChanges();
    httpMock.expectOne('/api/v1/strategies').flush({ strategies: STRATEGIES });
    httpMock.expectOne('/api/v1/stocks').flush({ stocks: STOCKS });
    fixture.detectChanges();

    selectValue('screener-strategy-select', 'v1');
    selectValue('screener-auto-refresh-select', '15');
    tick(15000);
    const first = httpMock.expectOne((r) =>
      r.url.startsWith('/api/v1/strategy-versions/v1/screen?'),
    );
    first.flush({
      version_id: 'v1',
      timeframe: '5m',
      generated_at: '2026-12-16T10:00:00Z',
      results: [],
      errors: [],
    });
    fixture.detectChanges();

    tick(15000);
    const second = httpMock.expectOne((r) =>
      r.url.startsWith('/api/v1/strategy-versions/v1/screen?'),
    );
    second.flush({
      version_id: 'v1',
      timeframe: '5m',
      generated_at: '2026-12-16T10:00:05Z',
      results: [],
      errors: [],
    });
    fixture.destroy();
    tick(15000);
  }));
});
