import {
  ChangeDetectionStrategy,
  Component,
  DestroyRef,
  computed,
  effect,
  inject,
  signal,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { HttpClient, HttpContext } from '@angular/common/http';
import { FormsModule } from '@angular/forms';
import { ActivatedRoute, Router } from '@angular/router';
import { Subject, catchError, debounceTime, distinctUntilChanged, of, switchMap } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { StockStore } from '../../core/state/stock.store';
import { TimeframeStore } from '../../core/state/timeframe.store';
import { ChartComponent } from './chart.component';
import { ChartDataService } from './chart-data.service';
import { ChartMode, RangeChangeEvent, StockSearchResult } from './chart.models';

interface StrategySummary {
  id: string;
  name: string;
  description: string;
  current_version: number;
  latest_version_id?: string;
}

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
            <span class="muted">Strategy</span>
            <select
              class="text-input compact"
              [ngModel]="selectedStrategyId()"
              (ngModelChange)="onStrategyChange($event)"
              aria-label="Strategy to overlay on the chart"
              data-testid="strategy-select"
            >
              <option value="">None</option>
              @for (st of strategies(); track st.id) {
                <option [value]="st.id">{{ st.name }} (v{{ st.current_version }})</option>
              }
              @if (customVersion()) {
                <option [value]="customValue">Version {{ shortVersion() }}…</option>
              }
            </select>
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

      @if (chartData.loadingOlder()) {
        <p class="indicator-status muted" data-testid="loading-older-bars">
          loading older bars&hellip;
        </p>
      } @else if (chartData.olderHistoryError()) {
        <p class="indicator-status error" role="alert" data-testid="older-bars-error">
          {{ chartData.olderHistoryError() }}
        </p>
      }

      @if (chartData.indicatorStatus() === 'loading') {
        <p class="indicator-status muted" data-testid="strategy-indicator-loading">
          Computing strategy indicators…
        </p>
      } @else if (chartData.indicatorStatus() === 'error') {
        <p class="indicator-status error" role="alert" data-testid="strategy-indicator-error">
          Strategy indicators unavailable: {{ chartData.indicatorError() }}
        </p>
      } @else if (chartData.indicatorStatus() === 'empty') {
        <p class="indicator-status muted" data-testid="strategy-indicator-empty">
          This strategy declares no plottable indicator columns.
        </p>
      } @else if (chartData.overlays().length > 0 || chartData.subcharts().length > 0) {
        <div class="indicator-legend" data-testid="strategy-legend">
          <span class="legend-label">{{ selectedStrategyName() }}</span>
          @for (overlay of chartData.overlays(); track overlay.id) {
            <span class="legend-chip">
              <i [style.background]="overlay.color"></i>{{ overlay.name }}
            </span>
          }
          @for (sub of chartData.subcharts(); track sub.id) {
            <span class="legend-chip">
              <i [style.background]="sub.color"></i>{{ sub.name }} (pane)
            </span>
          }
        </div>
      }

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
        (rangeChange)="onChartRangeChange($event)"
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
    select.text-input.compact {
      width: 190px;
    }
    .indicator-status {
      margin: 0;
      font-size: 0.8rem;
    }
    .indicator-status.error {
      color: #f87171;
    }
    .indicator-legend {
      display: flex;
      align-items: center;
      flex-wrap: wrap;
      gap: 0.5rem;
      padding: 0.35rem 0.6rem;
      border-radius: 6px;
      background: var(--bg-elevated);
      border: 1px solid var(--border-subtle);
      font-size: 0.78rem;
    }
    .legend-label {
      font-weight: 600;
      color: var(--accent-primary);
      margin-right: 0.25rem;
    }
    .legend-chip {
      display: inline-flex;
      align-items: center;
      gap: 0.3rem;
      color: var(--text-primary);
    }
    .legend-chip i {
      display: inline-block;
      width: 10px;
      height: 10px;
      border-radius: 2px;
    }
  `],
})
export class ChartPageComponent {
  protected readonly stockStore = inject(StockStore);
  protected readonly timeframeStore = inject(TimeframeStore);
  protected readonly chartData = inject(ChartDataService);
  private readonly http = inject(HttpClient);
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  private readonly destroyRef = inject(DestroyRef);

  protected readonly searchQuery = signal<string>('');
  protected readonly searchResults = signal<readonly StockSearchResult[]>([]);
  protected readonly versionId = signal<string>('');
  protected readonly runId = signal<string>('');
  protected readonly strategies = signal<readonly StrategySummary[]>([]);
  protected readonly selectedStrategyId = signal<string>('');
  protected readonly customVersion = signal<string>('');
  protected readonly customValue = '__custom_version__';

  protected readonly shortVersion = computed(() => this.customVersion().slice(0, 8));
  protected readonly selectedStrategyName = computed(() => {
    const id = this.selectedStrategyId();
    if (id === this.customValue) {
      return `Version ${this.shortVersion()}`;
    }
    return this.strategies().find((st) => st.id === id)?.name ?? 'Strategy';
  });

  private readonly search$ = new Subject<string>();

  constructor() {
    this.route.queryParams
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe((params) => {
        const ver = typeof params['version'] === 'string' ? params['version'] : '';
        const run = typeof params['runId'] === 'string' ? params['runId'] : '';
        this.versionId.set(ver);
        this.runId.set(run);
        this.reconcileStrategySelection();
      });

    this.loadStrategies();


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

  protected onStrategyChange(strategyId: string): void {
    if (strategyId === this.customValue) {
      return;
    }
    this.selectedStrategyId.set(strategyId);
    const selected = this.strategies().find((st) => st.id === strategyId);
    const version = selected?.latest_version_id ?? '';
    this.versionId.set(version);
    this.customVersion.set('');
    void this.router.navigate([], {
      relativeTo: this.route,
      queryParams: {
        version: version || null,
        strategy: strategyId || null,
        tf: this.timeframeStore.timeframe(),
      },
      queryParamsHandling: 'merge',
      replaceUrl: true,
    });
  }

  private loadStrategies(): void {
    this.http
      .get<{ strategies?: StrategySummary[] }>('/api/v1/strategies', {
        context: new HttpContext().set(SKIP_ERROR_TOAST, true),
      })
      .pipe(
        catchError(() => of({ strategies: [] })),
        takeUntilDestroyed(this.destroyRef),
      )
      .subscribe((res) => {
        this.strategies.set(res.strategies ?? []);
        this.reconcileStrategySelection();
      });
  }

  /** Keeps the select in sync with ?version= / ?strategy= deep links. */
  private reconcileStrategySelection(): void {
    const list = this.strategies();
    const version = this.versionId().trim();
    const strategyParam = this.route.snapshot.queryParamMap.get('strategy') ?? '';

    if (version) {
      const match = list.find((st) => st.latest_version_id === version);
      if (match) {
        this.selectedStrategyId.set(match.id);
        this.customVersion.set('');
        return;
      }
      this.selectedStrategyId.set(this.customValue);
      this.customVersion.set(version);
      return;
    }

    if (strategyParam) {
      const match = list.find((st) => st.id === strategyParam);
      if (match) {
        this.selectedStrategyId.set(match.id);
        if (match.latest_version_id) {
          this.versionId.set(match.latest_version_id);
          return;
        }
      }
    }
    this.selectedStrategyId.set('');
    this.customVersion.set('');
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

  protected onChartRangeChange(ev: RangeChangeEvent): void {
    if (ev.from < 10) {
      queueMicrotask(() => this.chartData.loadOlderHistory());
    }
  }
}
