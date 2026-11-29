import {
  ChangeDetectionStrategy,
  Component,
  DestroyRef,
  effect,
  inject,
  signal,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { FormsModule } from '@angular/forms';
import { ActivatedRoute, Router } from '@angular/router';
import { Subject, debounceTime, distinctUntilChanged, switchMap } from 'rxjs';

import { StockStore } from '../../core/state/stock.store';
import { TimeframeStore } from '../../core/state/timeframe.store';
import { ChartComponent } from './chart.component';
import { ChartDataService } from './chart-data.service';
import { ChartMode, StockSearchResult } from './chart.models';

@Component({
  selector: 'app-chart-page',
  standalone: true,
  imports: [FormsModule, ChartComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="page-card chart-page">
      <header class="chart-toolbar">
        <div class="search-box">
          <input
            type="search"
            class="text-input"
            placeholder="Search symbol (e.g. TCS, INFY)..."
            [ngModel]="searchQuery()"
            (ngModelChange)="onSearchInput($event)"
            aria-label="Search symbol"
          />
          @if (searchResults().length > 0) {
            <ul class="search-dropdown" role="listbox">
              @for (item of searchResults(); track item.symbol) {
                <li>
                  <button
                    type="button"
                    class="search-option"
                    (click)="selectSearchResult(item.symbol)"
                  >
                    <strong>{{ item.symbol }}</strong>
                    @if (item.name) {
                      <span class="muted">{{ item.name }}</span>
                    }
                  </button>
                </li>
              }
            </ul>
          }
        </div>

        <div class="toolbar-fields">
          <label class="inline-field">
            <span class="muted">Strategy Ver</span>
            <input
              type="text"
              class="text-input compact"
              placeholder="e.g. 12"
              [ngModel]="versionId()"
              (ngModelChange)="onVersionChange($event)"
            />
          </label>

          <label class="inline-field">
            <span class="muted">Backtest Run</span>
            <input
              type="text"
              class="text-input compact"
              placeholder="Run UUID"
              [ngModel]="runId()"
              (ngModelChange)="onRunIdChange($event)"
            />
          </label>
        </div>
      </header>

      <app-chart
        [symbol]="stockStore.symbol()"
        [timeframe]="timeframeStore.timeframe()"
        [bars]="chartData.bars()"
        [liveUpdate]="chartData.liveUpdate()"
        [overlays]="chartData.overlays()"
        [subcharts]="chartData.subcharts()"
        [markers]="chartData.markers()"
        [equityCurve]="chartData.equityCurve()"
        [mode]="chartMode()"
        [isLive]="chartData.isLive()"
        [lastTickTime]="chartData.lastTickTime()"
        [backfillProgress]="chartData.backfillProgress()"
      />
    </section>
  `,
  styles: [`
    .chart-page {
      display: flex;
      flex-direction: column;
      gap: 0.85rem;
    }
    .chart-toolbar {
      display: flex;
      align-items: center;
      justify-content: space-between;
      flex-wrap: wrap;
      gap: 0.75rem;
    }
    .search-box {
      position: relative;
      min-width: 240px;
    }
    .search-dropdown {
      position: absolute;
      top: 100%;
      left: 0;
      right: 0;
      z-index: 50;
      margin: 0.25rem 0 0;
      padding: 0.25rem;
      list-style: none;
      background: var(--bg-elevated);
      border: 1px solid var(--border-subtle);
      border-radius: 6px;
      max-height: 220px;
      overflow: auto;
    }
    .search-option {
      display: flex;
      justify-content: space-between;
      width: 100%;
      padding: 0.4rem 0.6rem;
      background: transparent;
      border: none;
      color: var(--text-primary);
      cursor: pointer;
      text-align: left;
    }
    .search-option:hover {
      background: rgba(56, 189, 248, 0.14);
    }
    .toolbar-fields {
      display: flex;
      align-items: center;
      gap: 0.75rem;
    }
    .inline-field {
      display: inline-flex;
      align-items: center;
      gap: 0.4rem;
      font-size: 0.8rem;
    }
    .text-input.compact {
      width: 120px;
    }
  `],
})
export class ChartPageComponent {
  protected readonly stockStore = inject(StockStore);
  protected readonly timeframeStore = inject(TimeframeStore);
  protected readonly chartData = inject(ChartDataService);
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  private readonly destroyRef = inject(DestroyRef);

  protected readonly searchQuery = signal<string>('');
  protected readonly searchResults = signal<readonly StockSearchResult[]>([]);
  protected readonly versionId = signal<string>('');
  protected readonly runId = signal<string>('');

  private readonly search$ = new Subject<string>();

  constructor() {
    this.route.queryParams
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe((params) => {
        const ver = typeof params['version'] === 'string' ? params['version'] : '';
        const run = typeof params['runId'] === 'string' ? params['runId'] : '';
        this.versionId.set(ver);
        this.runId.set(run);
      });

    this.search$
      .pipe(
        debounceTime(200),
        distinctUntilChanged(),
        switchMap((q) => this.chartData.searchStocks(q)),
        takeUntilDestroyed(this.destroyRef),
      )
      .subscribe((results) => this.searchResults.set(results));

    effect(
      () => {
        const symbol = this.stockStore.symbol();
        const tf = this.timeframeStore.timeframe();
        this.chartData.activateView(symbol, tf);
      },
      { allowSignalWrites: true },
    );

    effect(
      () => {
        const symbol = this.stockStore.symbol();
        const tf = this.timeframeStore.timeframe();
        const ver = this.versionId();
        this.chartData.loadStrategyIndicators(ver, symbol, tf);
      },
      { allowSignalWrites: true },
    );

    effect(
      () => {
        const symbol = this.stockStore.symbol();
        const run = this.runId();
        this.chartData.loadBacktestResults(run, symbol);
      },
      { allowSignalWrites: true },
    );
  }

  protected chartMode(): ChartMode {
    return this.runId().trim() ? 'backtest' : 'live';
  }

  protected onSearchInput(query: string): void {
    this.searchQuery.set(query);
    if (!query.trim()) {
      this.searchResults.set([]);
      return;
    }
    this.search$.next(query);
  }

  protected selectSearchResult(symbol: string): void {
    this.stockStore.selectStock(symbol);
    this.searchQuery.set('');
    this.searchResults.set([]);
  }

  protected onVersionChange(version: string): void {
    this.versionId.set(version);
    void this.router.navigate([], {
      relativeTo: this.route,
      queryParams: { version: version.trim() || null },
      queryParamsHandling: 'merge',
      replaceUrl: true,
    });
  }

  protected onRunIdChange(runId: string): void {
    this.runId.set(runId);
    void this.router.navigate([], {
      relativeTo: this.route,
      queryParams: { runId: runId.trim() || null },
      queryParamsHandling: 'merge',
      replaceUrl: true,
    });
  }
}
