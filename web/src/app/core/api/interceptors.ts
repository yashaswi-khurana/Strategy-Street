import {
  HttpErrorResponse,
  HttpInterceptorFn,
} from '@angular/common/http';
import { inject } from '@angular/core';
import { catchError, finalize, throwError } from 'rxjs';

import { UiStore } from '../state/ui.store';
import { API_BASE_URL, AUTH_REDIRECT_HANDLER, SKIP_ERROR_TOAST } from './api.tokens';

export interface ApiErrorEnvelope {
  error: {
    code: string;
    message: string;
    request_id: string;
    details?: unknown;
  };
}

function generateRequestId(): string {
  if (
    typeof crypto !== 'undefined' &&
    typeof crypto.randomUUID === 'function'
  ) {
    return crypto.randomUUID();
  }
  return `req-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`;
}

export function extractErrorEnvelope(
  err: HttpErrorResponse,
): ApiErrorEnvelope['error'] | null {
  const body = err.error as unknown;
  if (typeof body !== 'object' || body === null) {
    return null;
  }
  const inner = (body as Record<string, unknown>)['error'];
  if (typeof inner !== 'object' || inner === null) {
    return null;
  }
  const rec = inner as Record<string, unknown>;
  const code = rec['code'];
  const message = rec['message'];
  const requestId = rec['request_id'];

  if (typeof code === 'string' && typeof message === 'string') {
    return {
      code,
      message,
      request_id: typeof requestId === 'string' ? requestId : '',
      details: rec['details'],
    };
  }
  return null;
}

export const baseUrlInterceptor: HttpInterceptorFn = (req, next) => {
  const baseUrl = inject(API_BASE_URL);
  if (!baseUrl || /^https?:\/\//i.test(req.url)) {
    return next(req);
  }
  const normalizedBase = baseUrl.replace(/\/+$/, '');
  const normalizedPath = req.url.startsWith('/') ? req.url : `/${req.url}`;
  return next(req.clone({ url: `${normalizedBase}${normalizedPath}` }));
};

export const requestIdInterceptor: HttpInterceptorFn = (req, next) => {
  const uiStore = inject(UiStore);
  const requestId = req.headers.get('X-Request-Id') ?? generateRequestId();
  const token = uiStore.devToken();

  let headers = req.headers.set('X-Request-Id', requestId);
  if (token && !headers.has('Authorization')) {
    headers = headers.set('Authorization', `Bearer ${token}`);
  }

  uiStore.beginRequest();
  return next(req.clone({ headers })).pipe(
    finalize(() => uiStore.endRequest()),
  );
};

export const errorEnvelopeInterceptor: HttpInterceptorFn = (req, next) => {
  const uiStore = inject(UiStore);
  const authRedirect = inject(AUTH_REDIRECT_HANDLER);

  return next(req).pipe(
    catchError((err: unknown) => {
      if (err instanceof HttpErrorResponse) {
        if (err.status === 401) {
          uiStore.clearDevToken();
          authRedirect();
          return throwError(() => err);
        }

        if (req.context.get(SKIP_ERROR_TOAST)) {
          return throwError(() => err);
        }

        const envelope = extractErrorEnvelope(err);
        const headerReqId =
          err.headers?.get('X-Request-Id') ??
          req.headers.get('X-Request-Id') ??
          '';
        const requestId = envelope?.request_id || headerReqId;
        const code = envelope?.code ?? `HTTP_${err.status || 0}`;
        const message =
          envelope?.message ??
          (err.message || 'An unexpected API error occurred.');

        console.error(
          `[API Error] code=${code} request_id=${requestId} url=${req.url}`,
          err,
        );

        uiStore.showToast({
          severity: 'error',
          code,
          message,
          requestId,
        });
      }
      return throwError(() => err);
    }),
  );
};
