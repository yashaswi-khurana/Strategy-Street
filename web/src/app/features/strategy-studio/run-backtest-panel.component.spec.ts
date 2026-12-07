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
});
