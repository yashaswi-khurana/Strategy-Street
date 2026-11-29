import { HttpClient, HttpContext } from '@angular/common/http';
import { DestroyRef, Injectable, inject, signal } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { catchError, of, timer } from 'rxjs';
import { switchMap } from 'rxjs/operators';

import { SKIP_ERROR_TOAST } from './api.tokens';

export type MarketHealthStatus = 'healthy' | 'degraded' | 'unknown';

export interface HealthzPayload {
  status: string;
}

@Injectable({ providedIn: 'root' })
export class HealthService {
  private readonly http = inject(HttpClient);
  private readonly destroyRef = inject(DestroyRef);

  private readonly _status = signal<MarketHealthStatus>('unknown');
  readonly status = this._status.asReadonly();

  startPolling(intervalMs = 30000): void {
    timer(0, intervalMs)
      .pipe(
        switchMap(() =>
          this.http
            .get<HealthzPayload>('/healthz', {
              context: new HttpContext().set(SKIP_ERROR_TOAST, true),
            })
            .pipe(catchError(() => of(null))),
        ),
        takeUntilDestroyed(this.destroyRef),
      )
      .subscribe((res) => {
        if (res && res.status === 'ok') {
          this._status.set('healthy');
        } else if (res === null) {
          this._status.set('degraded');
        } else {
          this._status.set('degraded');
        }
      });
  }
}
