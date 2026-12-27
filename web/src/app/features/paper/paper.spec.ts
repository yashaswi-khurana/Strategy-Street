import { provideHttpClient } from '@angular/common/http';
import {
  HttpTestingController,
  provideHttpClientTesting,
} from '@angular/common/http/testing';
import { TestBed, fakeAsync, flush, tick } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { Subject } from 'rxjs';

import { UiStore } from '../../core/state/ui.store';
import { Frame } from '../../core/ws/frames';
import { MarketStreamService } from '../../core/ws/market-stream.service';
import { PaperPageComponent } from './paper-page.component';
import { PaperStore } from './paper.store';

describe('Paper Trading Module', () => {
  let store: PaperStore;
  let httpMock: HttpTestingController;
  let frameSubject: Subject<Frame>;
  let uiStore: UiStore;

  beforeEach(() => {
    frameSubject = new Subject<Frame>();
    TestBed.configureTestingModule({
      providers: [
        provideRouter([]),
        provideHttpClient(),
        provideHttpClientTesting(),
        {
          provide: MarketStreamService,
          useValue: {
            frame$: frameSubject.asObservable(),
            watch: () => () => undefined,
          },
        },
      ],
    });

    store = TestBed.inject(PaperStore);
    httpMock = TestBed.inject(HttpTestingController);
    uiStore = TestBed.inject(UiStore);
    uiStore.clearToasts();
  });

  afterEach(() => {
    httpMock.verify();
  });

  it('handles PAPER_STATS, deduplicates TRADE frames, and shows n/a before first trade', fakeAsync(() => {
    store.loadDetail('dep-1');
    httpMock.expectOne('/api/v1/paper-trading/deployments/dep-1').flush({
      id: 'dep-1',
      status: 'ACTIVE',
      stock_id: 1,
      symbol: 'TCS',
      timeframe: '5m',
      strategy_version_id: 'v1',
      initial_capital: 100000,
      current_equity: 100000,
      sizing_mode: 'fixed_capital',
      sizing_value: 25000,
      total_trades: 0,
      created_at: '',
      user_id: 'u1',
      wallet: {
        deployment_id: 'dep-1',
        cash: 100000,
        equity: 100000,
        initial_capital: 100000,
        realized_pnl: 0,
        unrealized_pnl: 0,
        updated_at: '',
      },
      positions: [],
    });
    httpMock.expectOne('/api/v1/paper-trading/deployments/dep-1/risk').flush({
      limits: { max_daily_loss_pct: 2 },
      breaches_today: [],
      in_cooldown: false,
    });
    httpMock.expectOne('/api/v1/paper-trading/deployments/dep-1/trades?limit=50').flush({
      trades: [],
      has_more: false,
    });
    httpMock.expectOne('/api/v1/paper-trading/deployments/dep-1/equity-curve?tf=5m').flush({
      points: Array.from({ length: 1000 }, (_, i) => ({
        time: 1_700_000_000 + i * 300,
        equity: 100000 + i * 10,
        drawdown_pct: -0.5,
      })),
    });

    // Before first trade -> winRatePct is null (renders n/a)
    expect(store.stats()?.winRatePct).toBeNull();
    expect(store.equityCurve().length).toBe(1000);

    // TRADE frame prepends 1 row and deduplicates same order_id
    const tradeFrame: Frame = {
      type: 'TRADE',
      seq: 1,
      ts: '2026-11-29T09:20:00Z',
      stock: 'TCS',
      trade: { order_id: 'ord-1', side: 'BUY', qty: 10, price: 3500 },
    };
    frameSubject.next(tradeFrame);
    frameSubject.next(tradeFrame);
    expect(store.trades().length).toBe(1);

    // PAPER_STATS updates equity & winRatePct without touching blotter
    frameSubject.next({
      type: 'PAPER_STATS',
      seq: 2,
      ts: '2026-11-29T09:21:00Z',
      paper_stats: {
        deployment_id: 'dep-1',
        equity: 102500,
        win_rate_pct: 100,
        trades: 1,
        day_pnl: 2500,
      },
    });
    tick(20);
    expect(store.stats()?.equity).toBe(102500);
    expect(store.stats()?.winRatePct).toBe(100);
    expect(store.trades().length).toBe(1);

    // RiskBreach ERROR frame -> toast
    frameSubject.next({
      type: 'ERROR',
      seq: 3,
      ts: '2026-11-29T09:22:00Z',
      error: { code: 'RiskBreach', message: 'Daily loss limit reached' },
    });
    expect(uiStore.toasts().length).toBe(1);
    flush();
  }));

  it('pauses optimistically with rollback on error, and kill waits for server', () => {
    store.loadDetail('dep-2');
    httpMock.expectOne('/api/v1/paper-trading/deployments/dep-2').flush({
      id: 'dep-2',
      status: 'ACTIVE',
      stock_id: 1,
      symbol: 'TCS',
      timeframe: '5m',
      strategy_version_id: 'v1',
      initial_capital: 100000,
      current_equity: 100000,
      sizing_mode: 'fixed_capital',
      sizing_value: 25000,
      created_at: '',
      user_id: 'u1',
      wallet: {
        deployment_id: 'dep-2',
        cash: 100000,
        equity: 100000,
        initial_capital: 100000,
        realized_pnl: 0,
        unrealized_pnl: 0,
        updated_at: '',
      },
      positions: [],
    });
    httpMock.expectOne('/api/v1/paper-trading/deployments/dep-2/risk').flush(null);
    httpMock.expectOne('/api/v1/paper-trading/deployments/dep-2/trades?limit=50').flush({ trades: [], has_more: false });
    httpMock.expectOne('/api/v1/paper-trading/deployments/dep-2/equity-curve?tf=5m').flush({ points: [] });

    // Optimistic pause -> error rolls back to ACTIVE
    store.pause('dep-2').subscribe((ok) => expect(ok).toBeFalse());
    expect(store.detail()?.status).toBe('PAUSED');
    httpMock
      .expectOne('/api/v1/paper-trading/deployments/dep-2/pause')
      .flush('fail', { status: 500, statusText: 'Err' });
    expect(store.detail()?.status).toBe('ACTIVE');

    // Kill is NOT optimistic: stays ACTIVE until server 200
    store.kill('dep-2').subscribe((ok) => expect(ok).toBeTrue());
    expect(store.detail()?.status).toBe('ACTIVE');
    httpMock
      .expectOne('/api/v1/paper-trading/deployments/dep-2/kill')
      .flush({ id: 'dep-2', status: 'KILLED' });
    expect(store.detail()?.status).toBe('KILLED');
    expect(store.isKilled()).toBeTrue();
  });

  it('PaperPageComponent validates ₹5,000 capital floor and surfaces 409 duplicate link', fakeAsync(() => {
    const fixture = TestBed.createComponent(PaperPageComponent);
    fixture.detectChanges();
    httpMock.expectOne('/api/v1/paper-trading/deployments').flush({ deployments: [] });
    httpMock.expectOne('/api/v1/strategies').flush({
      strategies: [{ name: 'demo', current_version: 1, latest_version_id: 'ver-1' }],
    });
    httpMock.expectOne('/api/v1/stocks').flush({
      stocks: [{ id: 1, symbol: 'TCS', name: 'Tata Consultancy Services' }],
    });
    tick();
    fixture.detectChanges();

    const capInput = fixture.nativeElement.querySelector(
      '[data-testid="deploy-capital-input"]',
    ) as HTMLInputElement;
    capInput.value = '5000';
    capInput.dispatchEvent(new Event('input'));
    tick();
    fixture.detectChanges();

    expect(
      fixture.nativeElement.querySelector('[data-testid="capital-error"]')?.textContent,
    ).toContain('10,000');

    capInput.value = '100000';
    capInput.dispatchEvent(new Event('input'));
    tick();
    fixture.detectChanges();

    const allowShort = fixture.nativeElement.querySelector(
      '[data-testid="deploy-allow-short"]',
    ) as HTMLInputElement;
    allowShort.checked = true;
    allowShort.dispatchEvent(new Event('change'));
    tick();
    fixture.detectChanges();

    const submitBtn = fixture.nativeElement.querySelector(
      '[data-testid="deploy-submit-btn"]',
    ) as HTMLButtonElement;
    submitBtn.click();

    const deployReq = httpMock.expectOne('/api/v1/paper-trading/deploy');
    expect(deployReq.request.body.strategy_version_id).toBe('ver-1');
    expect(deployReq.request.body.stock_id).toBe(1);
    expect(deployReq.request.body.allow_short).toBeTrue();
    expect(deployReq.request.body.risk_config.risk_reward).toBe('0.5:3');
    deployReq.flush(
      {
        error: {
          code: 'DUPLICATE_ACTIVE_DEPLOYMENT',
          message: 'Active deployment already exists',
          request_id: 'req-409',
          details: { existing_deployment_id: 'dep-existing-1' },
        },
      },
      { status: 409, statusText: 'Conflict' },
    );
    tick();
    fixture.detectChanges();

    const errBanner = fixture.nativeElement.querySelector(
      '[data-testid="deploy-error-banner"]',
    ) as HTMLElement;
    expect(errBanner.textContent).toContain('Active deployment already exists');
    expect(errBanner.textContent).toContain('View Existing Deployment');

    // Fixed percent mode posts stop_loss/take_profit instead of ATR risk_reward.
    const stopInput = fixture.nativeElement.querySelector(
      '[data-testid="deploy-risk-atr"]',
    ) as HTMLInputElement;
    expect(stopInput.getAttribute('aria-label')).toBe('Stop loss multiple in ATR');
    expect(
      fixture.nativeElement.querySelector('[data-testid="deploy-rr-atr-hint"]')
        ?.textContent,
    ).toContain('0.5 : 3 means stop 0.5×ATR and target 3×ATR from entry.');
    const modeSelect = fixture.nativeElement.querySelector(
      '[data-testid="deploy-rr-mode"]',
    ) as HTMLSelectElement;
    modeSelect.value = 'pct';
    modeSelect.dispatchEvent(new Event('change'));
    tick();
    fixture.detectChanges();
    expect(stopInput.getAttribute('aria-label')).toBe('Stop loss percent');
    expect(fixture.nativeElement.querySelector('[data-testid="deploy-rr-atr-hint"]')).toBeNull();
    expect(fixture.nativeElement.querySelector('[data-testid="deploy-rr-pct-hint"]')).not.toBeNull();

    submitBtn.click();
    const pctReq = httpMock.expectOne('/api/v1/paper-trading/deploy');
    expect(pctReq.request.body.risk_config.risk_reward).toBeUndefined();
    expect(pctReq.request.body.risk_config.stop_loss).toEqual({ mode: 'pct', value: 1 });
    expect(pctReq.request.body.risk_config.take_profit).toEqual({ mode: 'pct', value: 2 });
    pctReq.flush({
      error: {
        code: 'DUPLICATE_ACTIVE_DEPLOYMENT',
        message: 'Active deployment already exists',
        request_id: 'req-409',
        details: { existing_deployment_id: 'dep-existing-1' },
      },
    }, { status: 409, statusText: 'Conflict' });
    tick();
  }));
});
