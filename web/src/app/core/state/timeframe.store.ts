import { DestroyRef, Injectable, inject, signal } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { ActivatedRoute, Router } from '@angular/router';

export type Timeframe = '1m' | '5m' | '15m' | '1h' | '1d';

export const AVAILABLE_TIMEFRAMES: readonly Timeframe[] = [
  '1m',
  '5m',
  '15m',
  '1h',
  '1d',
];

const VALID_TIMEFRAME_SET: ReadonlySet<string> = new Set(AVAILABLE_TIMEFRAMES);

@Injectable({ providedIn: 'root' })
export class TimeframeStore {
  private readonly router = inject(Router);
  private readonly route = inject(ActivatedRoute);
  private readonly destroyRef = inject(DestroyRef);

  private readonly _timeframe = signal<Timeframe>('5m');

  readonly timeframe = this._timeframe.asReadonly();
  readonly availableTimeframes = AVAILABLE_TIMEFRAMES;

  constructor() {
    this.route.queryParams
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe((params) => {
        const raw = params['tf'];
        if (typeof raw === 'string' && VALID_TIMEFRAME_SET.has(raw)) {
          const tf = raw as Timeframe;
          if (tf !== this._timeframe()) {
            this._timeframe.set(tf);
          }
        }
      });
  }

  selectTimeframe(tf: Timeframe, syncUrl = true): void {
    if (!VALID_TIMEFRAME_SET.has(tf)) {
      return;
    }

    this._timeframe.set(tf);

    if (syncUrl) {
      void this.router.navigate([], {
        relativeTo: this.route,
        queryParams: { tf },
        queryParamsHandling: 'merge',
        replaceUrl: true,
      });
    }
  }
}
