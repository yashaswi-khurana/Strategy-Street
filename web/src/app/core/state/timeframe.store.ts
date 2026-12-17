import { DestroyRef, Injectable, inject, signal } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { ActivatedRoute, Router } from '@angular/router';

export type Timeframe =
  | '1s'
  | '1m'
  | '3m'
  | '5m'
  | '10m'
  | '15m'
  | '30m'
  | '1h'
  | '3h'
  | '1d'
  | '15d'
  | '1mo'
  | '6mo'
  | '1y';

export const AVAILABLE_TIMEFRAMES: readonly Timeframe[] = [
  '1s',
  '1m',
  '3m',
  '5m',
  '10m',
  '15m',
  '30m',
  '1h',
  '3h',
  '1d',
  '15d',
  '1mo',
  '6mo',
  '1y',
];

export const TIMEFRAME_SECONDS: Readonly<Record<Timeframe, number>> = {
  '1s': 1,
  '1m': 60,
  '3m': 180,
  '5m': 300,
  '10m': 600,
  '15m': 900,
  '30m': 1800,
  '1h': 3600,
  '3h': 10800,
  '1d': 86400,
  '15d': 15 * 86400,
  '1mo': 30 * 86400,
  '6mo': 180 * 86400,
  '1y': 365 * 86400,
};

export function isLiveOnlyTimeframe(tf: Timeframe): boolean {
  return tf === '1s';
}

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
