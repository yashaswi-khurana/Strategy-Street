import { provideHttpClient } from '@angular/common/http';
import {
  HttpTestingController,
  provideHttpClientTesting,
} from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { Router } from '@angular/router';

import { StockStore } from '../../core/state/stock.store';
import { RunBacktestPanelComponent } from './run-backtest-panel.component';

const HOLDINGS = [{ symbol: 'TCS' }, { symbol: 'RELIANCE' }];

describe('RunBacktestPanelComponent', () => {
  let httpMock: HttpTestingController;

  beforeEach(() => {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: Router, useValue: { navigate: () => Promise.resolve(true) } },
        { provide: StockStore, useValue: { symbol: signal('TCS') } },
      ],
    });
    httpMock = TestBed.inject(HttpTestingController);
  });

  afterEach(() => httpMock.verify());

  function render() {
    const fixture = TestBed.createComponent(RunBacktestPanelComponent);
    fixture.componentRef.setInput('strategyVersionId', 'version-1');
    fixture.detectChanges();
    httpMock.match('/api/v1/strategies').forEach((req) => req.flush({ strategies: [] }));
    httpMock.match('/api/v1/portfolio/holdings').forEach((req) =>
      req.flush({ holdings: HOLDINGS }),
    );
    return fixture;
  }

  it('lists every engine and posts the selected one', () => {
    const fixture = render();
    const select: HTMLSelectElement = fixture.nativeElement.querySelector(
      '[data-testid="backtest-engine-select"]',
    );
    expect(Array.from(select.options).map((option) => option.value)).toEqual([
      'default',
      'bar-by-bar',
      'backtrader',
      'zipline',
    ]);

    (fixture.componentInstance as any).engine.set('zipline');
    fixture.detectChanges();
    fixture.nativeElement
      .querySelector('form')
      .dispatchEvent(new Event('submit'));

    const req = httpMock.expectOne('/api/v1/backtests/run');
    expect(req.request.body.engine).toBe('zipline');
    req.flush({
      run_id: 'run-1',
      total_jobs: 1,
      status: 'QUEUED',
      data_source: 'auto',
    });
  });

  it('does not ask for capital or RL/ML settings', () => {
    const fixture = render();
    const el: HTMLElement = fixture.nativeElement;
    expect(el.querySelector('[data-testid="backtest-capital"]')).toBeNull();
    expect(el.querySelector('[data-testid="backtest-rl-weight"]')).toBeNull();

    el.querySelector('form')!.dispatchEvent(new Event('submit'));
    const req = httpMock.expectOne('/api/v1/backtests/run');
    expect(req.request.body.capital).toBeUndefined();
    expect(req.request.body.rl_weight).toBeUndefined();
    expect(req.request.body.rl_learning).toBeUndefined();
    req.flush({
      run_id: 'run-2',
      total_jobs: 1,
      status: 'QUEUED',
      data_source: 'auto',
    });
  });

  it('posts held symbols when the holdings universe is selected', () => {
    const fixture = render();
    const modeSelect: HTMLSelectElement = fixture.nativeElement.querySelector(
      'select[name="universeMode"]',
    );
    expect(Array.from(modeSelect.options).map((option) => option.value)).toContain(
      'holdings',
    );

    (fixture.componentInstance as any).universeMode.set('holdings');
    fixture.detectChanges();
    fixture.nativeElement
      .querySelector('form')
      .dispatchEvent(new Event('submit'));
    const req = httpMock.expectOne('/api/v1/backtests/run');
    expect(req.request.body.symbols).toEqual(['TCS', 'RELIANCE']);
    req.flush({
      run_id: 'run-holdings',
      total_jobs: 2,
      status: 'QUEUED',
      data_source: 'auto',
    });
  });

  it('posts the symbols of the selected index or sector club', () => {
    const fixture = render();
    const modeSelect: HTMLSelectElement = fixture.nativeElement.querySelector(
      'select[name="universeMode"]',
    );
    expect(Array.from(modeSelect.options).map((option) => option.value)).toContain(
      'club',
    );

    (fixture.componentInstance as any).universeMode.set('club');
    (fixture.componentInstance as any).selectedClubId.set('nifty200');
    fixture.detectChanges();
    const clubSelect: HTMLSelectElement = fixture.nativeElement.querySelector(
      '[data-testid="backtest-club-select"]',
    );
    expect(clubSelect.options.length).toBeGreaterThan(20);

    fixture.nativeElement
      .querySelector('form')
      .dispatchEvent(new Event('submit'));
    const req = httpMock.expectOne('/api/v1/backtests/run');
    expect(req.request.body.symbols.length).toBe(200);
    expect(req.request.body.symbols).toContain('TCS');
    req.flush({
      run_id: 'run-4',
      total_jobs: 200,
      status: 'QUEUED',
      data_source: 'auto',
    });
  });

  it('offers investment and intraday modes and posts the selected product', () => {
    const fixture = render();
    const select: HTMLSelectElement = fixture.nativeElement.querySelector(
      '[data-testid="backtest-product-select"]',
    );
    expect(Array.from(select.options).map((option) => option.value)).toEqual([
      'investment',
      'intraday',
    ]);

    (fixture.componentInstance as any).product.set('intraday');
    fixture.detectChanges();
    fixture.nativeElement
      .querySelector('form')
      .dispatchEvent(new Event('submit'));

    const req = httpMock.expectOne('/api/v1/backtests/run');
    expect(req.request.body.params.product).toBe('intraday');
    req.flush({
      run_id: 'run-3',
      total_jobs: 1,
      status: 'QUEUED',
      data_source: 'auto',
    });
  });

  it('posts the selected risk reward ratio', () => {
    const fixture = render();
    expect(
      fixture.nativeElement.querySelector('[data-testid="backtest-risk-atr"]'),
    ).not.toBeNull();
    expect(
      fixture.nativeElement.querySelector('[data-testid="backtest-reward-atr"]'),
    ).not.toBeNull();

    (fixture.componentInstance as any).riskAtr.set(0.5);
    (fixture.componentInstance as any).rewardAtr.set(3);
    fixture.detectChanges();
    fixture.nativeElement
      .querySelector('form')
      .dispatchEvent(new Event('submit'));

    const req = httpMock.expectOne('/api/v1/backtests/run');
    expect(req.request.body.params.risk_reward).toBe('0.5:3');
    expect(req.request.body.params.risk_reward_mode).toBe('atr');
    req.flush({
      run_id: 'run-rr',
      total_jobs: 1,
      status: 'QUEUED',
      data_source: 'auto',
    });
  });

  it('labels stop and target fields consistently in both modes', () => {
    const fixture = render();
    const el = fixture.nativeElement as HTMLElement;
    const labels = (): string[] =>
      Array.from(el.querySelectorAll('.field-label')).map(
        (node) => node.textContent?.trim() ?? '',
      );
    const stop = el.querySelector('[data-testid="backtest-risk-atr"]') as HTMLInputElement;
    const target = el.querySelector('[data-testid="backtest-reward-atr"]') as HTMLInputElement;

    expect(labels()).toContain('Stop Loss : Target (× ATR)');
    expect(stop.getAttribute('aria-label')).toBe('Stop loss multiple in ATR');
    expect(target.getAttribute('aria-label')).toBe('Target multiple in ATR');
    expect(
      el.querySelector('[data-testid="backtest-rr-atr-hint"]')?.textContent,
    ).toContain('0.5 : 3 means stop 0.5×ATR and target 3×ATR from entry.');

    (fixture.componentInstance as any).setRiskRewardMode('pct');
    fixture.detectChanges();
    expect(labels()).toContain('Stop Loss : Target (%)');
    expect(stop.getAttribute('aria-label')).toBe('Stop loss percent');
    expect(target.getAttribute('aria-label')).toBe('Target profit percent');
    expect(el.querySelector('[data-testid="backtest-rr-atr-hint"]')).toBeNull();
    expect(el.querySelector('[data-testid="backtest-rr-pct-hint"]')).not.toBeNull();
  });

  it('posts fixed percent stop loss and target when percent mode is selected', () => {
    const fixture = render();
    expect(
      fixture.nativeElement.querySelector('[data-testid="backtest-rr-mode"]'),
    ).not.toBeNull();
    (fixture.componentInstance as any).setRiskRewardMode('pct');
    fixture.detectChanges();

    expect(
      (fixture.componentInstance as any).riskAtr(),
    ).toBe(1);
    expect(
      (fixture.componentInstance as any).rewardAtr(),
    ).toBe(2);
    expect(
      fixture.nativeElement.querySelector('[data-testid="backtest-rr-pct-hint"]'),
    ).not.toBeNull();

    fixture.nativeElement
      .querySelector('form')
      .dispatchEvent(new Event('submit'));

    const req = httpMock.expectOne('/api/v1/backtests/run');
    expect(req.request.body.params.risk_reward).toBe('1:2');
    expect(req.request.body.params.risk_reward_mode).toBe('pct');
    req.flush({
      run_id: 'run-pct',
      total_jobs: 1,
      status: 'QUEUED',
      data_source: 'auto',
    });
  });
});