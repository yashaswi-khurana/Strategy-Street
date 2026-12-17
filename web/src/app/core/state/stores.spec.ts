import { provideHttpClient } from '@angular/common/http';
import { provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';

import { StockStore } from './stock.store';
import { AVAILABLE_TIMEFRAMES, TIMEFRAME_SECONDS, TimeframeStore } from './timeframe.store';
import { UiStore } from './ui.store';

describe('Core Signal Stores', () => {
  beforeEach(async () => {
    await TestBed.configureTestingModule({
      providers: [
        provideRouter([]),
        provideHttpClient(),
        provideHttpClientTesting(),
      ],
    }).compileComponents();
  });

  it('StockStore normalizes symbol and syncs URL query params', async () => {
    const stockStore = TestBed.inject(StockStore);
    const router = TestBed.inject(Router);
    const navSpy = spyOn(router, 'navigate').and.resolveTo(true);

    stockStore.selectStock('infy');
    expect(stockStore.symbol()).toBe('INFY');
    expect(navSpy).toHaveBeenCalledWith(
      [],
      jasmine.objectContaining({
        queryParams: { symbol: 'INFY' },
        queryParamsHandling: 'merge',
      }),
    );
  });

  it('TimeframeStore updates timeframe and syncs URL query params', async () => {
    const tfStore = TestBed.inject(TimeframeStore);
    const router = TestBed.inject(Router);
    const navSpy = spyOn(router, 'navigate').and.resolveTo(true);

    tfStore.selectTimeframe('15m');
    expect(tfStore.timeframe()).toBe('15m');
    expect(navSpy).toHaveBeenCalledWith(
      [],
      jasmine.objectContaining({
        queryParams: { tf: '15m' },
        queryParamsHandling: 'merge',
      }),
    );
  });

  it('offers the 3m timeframe with its bar duration', () => {
    expect(AVAILABLE_TIMEFRAMES).toContain('3m');
    expect(TIMEFRAME_SECONDS['3m']).toBe(180);
  });

  it('UiStore tracks loading state and toasts', () => {
    const uiStore = TestBed.inject(UiStore);
    expect(uiStore.isLoading()).toBeFalse();

    uiStore.beginRequest();
    expect(uiStore.isLoading()).toBeTrue();
    uiStore.endRequest();
    expect(uiStore.isLoading()).toBeFalse();

    const id = uiStore.showToast({
      severity: 'error',
      code: 'ERR',
      message: 'Boom',
      durationMs: 0,
    });
    expect(uiStore.toasts().length).toBe(1);
    uiStore.dismissToast(id);
    expect(uiStore.toasts().length).toBe(0);
  });
});
