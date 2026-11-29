import { HttpClient, provideHttpClient, withInterceptors } from '@angular/common/http';
import {
  HttpTestingController,
  provideHttpClientTesting,
} from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';

import { UiStore } from '../state/ui.store';
import { API_BASE_URL, AUTH_REDIRECT_HANDLER } from './api.tokens';
import {
  baseUrlInterceptor,
  errorEnvelopeInterceptor,
  requestIdInterceptor,
} from './interceptors';

describe('API Interceptors', () => {
  let http: HttpClient;
  let httpMock: HttpTestingController;
  let uiStore: UiStore;
  let authRedirectSpy: jasmine.Spy;

  beforeEach(() => {
    authRedirectSpy = jasmine.createSpy('authRedirect');

    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(
          withInterceptors([
            baseUrlInterceptor,
            requestIdInterceptor,
            errorEnvelopeInterceptor,
          ]),
        ),
        provideHttpClientTesting(),
        { provide: API_BASE_URL, useValue: 'https://api.example.test' },
        { provide: AUTH_REDIRECT_HANDLER, useValue: authRedirectSpy },
      ],
    });

    http = TestBed.inject(HttpClient);
    httpMock = TestBed.inject(HttpTestingController);
    uiStore = TestBed.inject(UiStore);
    uiStore.clearToasts();
    uiStore.clearDevToken();
  });

  afterEach(() => {
    httpMock.verify();
  });

  it('prepends API_BASE_URL and attaches X-Request-Id and Bearer token', () => {
    uiStore.setDevToken('dev-secret-token');

    http.get('/api/v1/strategies').subscribe();

    const req = httpMock.expectOne('https://api.example.test/api/v1/strategies');
    expect(req.request.headers.get('X-Request-Id')).toBeTruthy();
    expect(req.request.headers.get('Authorization')).toBe('Bearer dev-secret-token');
    req.flush({ strategies: [] });
  });

  it('maps 500 ErrorEnvelope to one toast with code + message and logs request_id', () => {
    const consoleSpy = spyOn(console, 'error');

    http.get('/api/v1/backtests').subscribe({
      error: () => undefined,
    });

    const req = httpMock.expectOne('https://api.example.test/api/v1/backtests');
    req.flush(
      {
        error: {
          code: 'INTERNAL_FAILURE',
          message: 'Database timeout',
          request_id: 'req-xyz-123',
        },
      },
      { status: 500, statusText: 'Internal Server Error' },
    );

    const toasts = uiStore.toasts();
    expect(toasts.length).toBe(1);
    expect(toasts[0]?.code).toBe('INTERNAL_FAILURE');
    expect(toasts[0]?.message).toBe('Database timeout');
    expect(toasts[0]?.requestId).toBe('req-xyz-123');
    expect(consoleSpy).toHaveBeenCalled();
    expect(String(consoleSpy.calls.mostRecent().args[0])).toContain('req-xyz-123');
  });

  it('clears dev token and triggers auth redirect hook on 401', () => {
    uiStore.setDevToken('expired-token');

    http.get('/api/v1/strategies').subscribe({
      error: () => undefined,
    });

    const req = httpMock.expectOne('https://api.example.test/api/v1/strategies');
    req.flush(
      {
        error: {
          code: 'UNAUTHORIZED',
          message: 'Invalid token',
          request_id: 'req-401',
        },
      },
      { status: 401, statusText: 'Unauthorized' },
    );

    expect(uiStore.devToken()).toBe('');
    expect(authRedirectSpy).toHaveBeenCalledTimes(1);
    expect(uiStore.toasts().length).toBe(0);
  });
});
