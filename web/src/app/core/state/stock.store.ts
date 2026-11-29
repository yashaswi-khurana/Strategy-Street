import { DestroyRef, Injectable, inject, signal } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { ActivatedRoute, Router } from '@angular/router';

export const DEFAULT_WATCHLIST: readonly string[] = [
  'TCS',
  'INFY',
  'RELIANCE',
  'HDFCBANK',
  'ICICIBANK',
];

@Injectable({ providedIn: 'root' })
export class StockStore {
  private readonly router = inject(Router);
  private readonly route = inject(ActivatedRoute);
  private readonly destroyRef = inject(DestroyRef);

  private readonly _symbol = signal<string>('TCS');
  private readonly _watchlist = signal<readonly string[]>(DEFAULT_WATCHLIST);

  readonly symbol = this._symbol.asReadonly();
  readonly watchlist = this._watchlist.asReadonly();

  constructor() {
    this.route.queryParams
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe((params) => {
        const raw = params['symbol'];
        if (typeof raw === 'string' && raw.trim().length > 0) {
          const normalized = raw.trim().toUpperCase();
          if (normalized !== this._symbol()) {
            this._symbol.set(normalized);
          }
        }
      });
  }

  selectStock(symbol: string, syncUrl = true): void {
    const normalized = symbol.trim().toUpperCase();
    if (!normalized) {
      return;
    }

    this._symbol.set(normalized);
    if (!this._watchlist().includes(normalized)) {
      this._watchlist.update((list) => [...list, normalized]);
    }

    if (syncUrl) {
      void this.router.navigate([], {
        relativeTo: this.route,
        queryParams: { symbol: normalized },
        queryParamsHandling: 'merge',
        replaceUrl: true,
      });
    }
  }
}
