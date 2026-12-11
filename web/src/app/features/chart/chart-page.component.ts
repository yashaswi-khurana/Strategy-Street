import {
  ChangeDetectionStrategy,
  Component,
  DestroyRef,
  HostListener,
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
import { Timeframe, TimeframeStore } from '../../core/state/timeframe.store';
import { ChartDataService } from './chart-data.service';
import { ChartPaneComponent } from './chart-pane.component';
import { StockSearchResult, StrategySummary } from './chart.models';

interface ChartConfig {
  id: string;
  symbol: string;
  timeframe: Timeframe;
  strategyId: string;
  versionId: string;
}

@Component({
  selector: 'app-chart-page',
  standalone: true,
  imports: [FormsModule, ChartPaneComponent],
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
            <span class="muted">Backtest Run</span>
            <input
              type="text"
              class="text-input compact"
              placeholder="Run UUID"
              [ngModel]="runId()"
              (ngModelChange)="onRunIdChange($event)"
            />
          </label>

          <button
            type="button"
            class="btn-primary add-chart-btn"
            (click)="addChart()"
            aria-label="Add chart"
            data-testid="add-chart-btn"
          >
            + Add Chart
          </button>
        </div>
      </header>

      <div class="charts-grid" [class.multi]="charts().length > 1">
        @for (chart of charts(); track chart.id) {
          <app-chart-pane
            [chartId]="chart.id"
            [symbol]="chart.symbol"
            [timeframe]="chart.timeframe"
            [watchlist]="stockStore.watchlist()"
            [strategies]="strategies()"
            [strategyId]="chart.strategyId"
            [versionId]="chart.versionId"
            [runId]="runId()"
            [removable]="charts().length > 1"
            (symbolChange)="onChartSymbolChange(chart.id, $event)"
            (timeframeChange)="onChartTimeframeChange(chart.id, $event)"
            (openStrategyPicker)="openStrategyPicker(chart.id)"
            (remove)="removeChart(chart.id)"
          />
        }
      </div>

      @if (modalChart(); as target) {
        <div
          class="modal-backdrop"
          (click)="closeStrategyPicker()"
          data-testid="strategy-picker-backdrop"
        >
          <div
            class="strategy-modal"
            role="dialog"
            aria-modal="true"
            [attr.aria-label]="'Select strategy for ' + target.symbol"
            data-testid="strategy-picker-modal"
            (click)="$event.stopPropagation()"
          >
            <header class="modal-header">
              <div>
                <h3>Select Strategy &mdash; {{ target.symbol }}</h3>
                <p class="muted">Applies only to this chart</p>
              </div>
              <button
                type="button"
                class="modal-close"
                aria-label="Close strategy picker"
                (click)="closeStrategyPicker()"
                data-testid="close-strategy-picker-btn"
              >
                &times;
              </button>
            </header>

            <div class="strategy-list" role="listbox" aria-label="Available strategies">
              <button
                type="button"
                class="strategy-option"
                [class.active]="!target.strategyId && !target.versionId"
                (click)="selectStrategyForModalChart('')"
                data-testid="strategy-option-none"
              >
                <span class="option-title">None</span>
                <span class="muted">No strategy overlay</span>
              </button>

              @for (st of strategies(); track st.id) {
                <button
                  type="button"
                  class="strategy-option"
                  [class.active]="target.strategyId === st.id"
                  (click)="selectStrategyForModalChart(st.id)"
                  [attr.data-testid]="'strategy-option-' + st.id"
                >
                  <span class="option-title">
                    {{ st.name }}
                    <span class="version-pill">v{{ st.current_version }}</span>
                  </span>
                  @if (st.description) {
                    <span class="muted">{{ st.description }}</span>
                  }
                </button>
              }

              @if (!target.strategyId && target.versionId) {
                <div class="strategy-option active">
                  <span class="option-title">
                    Version {{ target.versionId.slice(0, 8) }}&hellip;
                  </span>
                  <span class="muted">Deep-linked strategy version</span>
                </div>
              }

              @if (strategies().length === 0) {
                <p class="muted empty-note">No strategies available.</p>
              }
            </div>
          </div>
        </div>
      }
    </section>
  `,
  styles: [`
    :host {
      display: block;
      height: 100%;
    }
    .chart-page {
      display: flex;
      flex-direction: column;
      gap: 0.85rem;
      height: 100%;
      min-height: 0;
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
      flex-wrap: wrap;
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
    .charts-grid {
      display: grid;
      grid-template-columns: 1fr;
      grid-auto-rows: minmax(0, 1fr);
      gap: 0.85rem;
      flex: 1;
      min-height: 0;
    }
    .charts-grid.multi {
      grid-template-columns: repeat(auto-fit, minmax(min(100%, 540px), 1fr));
    }
    .modal-backdrop {
      position: fixed;
      inset: 0;
      z-index: 200;
      display: flex;
      align-items: center;
      justify-content: center;
      padding: 1rem;
      background: rgba(5, 8, 15, 0.72);
    }
    .strategy-modal {
      width: min(460px, 100%);
      max-height: 80vh;
      display: flex;
      flex-direction: column;
      gap: 0.75rem;
      padding: 1rem;
      border-radius: 10px;
      background: var(--bg-surface);
      border: 1px solid var(--border-subtle);
      box-shadow: 0 18px 48px rgba(0, 0, 0, 0.55);
    }
    .modal-header {
      display: flex;
      align-items: flex-start;
      justify-content: space-between;
      gap: 0.75rem;
    }
    .modal-header h3 {
      margin: 0 0 0.15rem;
      font-size: 1rem;
    }
    .modal-close {
      background: transparent;
      border: 1px solid var(--border-subtle);
      color: var(--text-secondary);
      border-radius: 6px;
      width: 28px;
      height: 28px;
      font-size: 1.1rem;
      line-height: 1;
      cursor: pointer;
    }
    .strategy-list {
      display: flex;
      flex-direction: column;
      gap: 0.45rem;
      overflow: auto;
      padding-right: 0.15rem;
    }
    .strategy-option {
      display: flex;
      flex-direction: column;
      align-items: flex-start;
      gap: 0.2rem;
      width: 100%;
      padding: 0.6rem 0.75rem;
      border-radius: 8px;
      background: var(--bg-elevated);
      border: 1px solid var(--border-subtle);
      color: var(--text-primary);
      text-align: left;
      cursor: pointer;
    }
    .strategy-option:hover {
      border-color: var(--accent-primary);
    }
    .strategy-option.active {
      border-color: var(--accent-primary);
      background: rgba(56, 189, 248, 0.14);
    }
    .option-title {
      display: inline-flex;
      align-items: center;
      gap: 0.4rem;
      font-weight: 600;
      font-size: 0.9rem;
    }
    .version-pill {
      padding: 0.1rem 0.45rem;
      border-radius: 999px;
      font-size: 0.72rem;
      font-weight: 500;
      background: var(--bg-surface);
      border: 1px solid var(--border-subtle);
      color: var(--accent-primary);
    }
    .empty-note {
      padding: 0.5rem 0.25rem;
    }
  `],
})
export class ChartPageComponent {
  protected readonly stockStore = inject(StockStore);
  protected readonly timeframeStore = inject(TimeframeStore);
  private readonly stockSearchData = inject(ChartDataService);
  private readonly http = inject(HttpClient);
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  private readonly destroyRef = inject(DestroyRef);

  protected readonly searchQuery = signal<string>('');
  protected readonly searchResults = signal<readonly StockSearchResult[]>([]);
  protected readonly runId = signal<string>('');
  protected readonly strategies = signal<readonly StrategySummary[]>([]);
  protected readonly strategyModalChartId = signal<string | null>(null);

  private nextChartSeq = 2;
  private deepLinkVersion = '';
  private deepLinkStrategy = '';

  protected readonly charts = signal<readonly ChartConfig[]>([
    {
      id: 'chart-1',
      symbol: this.stockStore.symbol(),
      timeframe: this.timeframeStore.timeframe(),
      strategyId: '',
      versionId: '',
    },
  ]);

  protected readonly modalChart = computed<ChartConfig | null>(() => {
    const id = this.strategyModalChartId();
    return id ? (this.charts().find((c) => c.id === id) ?? null) : null;
  });

  private readonly search$ = new Subject<string>();

  constructor() {
    this.route.queryParams
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe((params) => {
        this.deepLinkVersion = typeof params['version'] === 'string' ? params['version'] : '';
        this.deepLinkStrategy = typeof params['strategy'] === 'string' ? params['strategy'] : '';
        this.runId.set(typeof params['runId'] === 'string' ? params['runId'] : '');
        this.reconcilePrimaryStrategy();
      });

    this.loadStrategies();

    this.search$
      .pipe(
        debounceTime(200),
        distinctUntilChanged(),
        switchMap((q) => this.stockSearchData.searchStocks(q)),
        takeUntilDestroyed(this.destroyRef),
      )
      .subscribe((results) => this.searchResults.set(results));

    effect(
      () => {
        const sym = this.stockStore.symbol();
        const tf = this.timeframeStore.timeframe();
        this.charts.update((list) => {
          const first = list[0];
          if (!first || (first.symbol === sym && first.timeframe === tf)) {
            return list;
          }
          return [{ ...first, symbol: sym, timeframe: tf }, ...list.slice(1)];
        });
      },
      { allowSignalWrites: true },
    );
  }

  @HostListener('document:keydown.escape')
  protected onEscape(): void {
    this.closeStrategyPicker();
  }

  protected addChart(): void {
    const used = new Set(this.charts().map((c) => c.symbol.toUpperCase()));
    const watchlist = this.stockStore.watchlist();
    const nextSymbol =
      watchlist.find((sym) => !used.has(sym.toUpperCase())) ??
      watchlist[0] ??
      this.stockStore.symbol();
    const defaultTf = this.charts()[0]?.timeframe ?? this.timeframeStore.timeframe();

    this.charts.update((list) => [
      ...list,
      {
        id: `chart-${this.nextChartSeq++}`,
        symbol: nextSymbol,
        timeframe: defaultTf,
        strategyId: '',
        versionId: '',
      },
    ]);
  }

  protected removeChart(chartId: string): void {
    if (this.charts().length <= 1) {
      return;
    }
    this.charts.update((list) => list.filter((c) => c.id !== chartId));
    if (this.strategyModalChartId() === chartId) {
      this.strategyModalChartId.set(null);
    }
  }

  protected onChartSymbolChange(chartId: string, rawSymbol: string): void {
    const symbol = rawSymbol.trim().toUpperCase();
    if (!symbol) {
      return;
    }
    const isPrimary = this.charts()[0]?.id === chartId;
    this.charts.update((list) =>
      list.map((c) => (c.id === chartId ? { ...c, symbol } : c)),
    );
    if (isPrimary) {
      this.stockStore.selectStock(symbol);
    }
  }

  protected onChartTimeframeChange(chartId: string, timeframe: Timeframe): void {
    const isPrimary = this.charts()[0]?.id === chartId;
    this.charts.update((list) =>
      list.map((c) => (c.id === chartId ? { ...c, timeframe } : c)),
    );
    if (isPrimary) {
      this.timeframeStore.selectTimeframe(timeframe);
    }
  }

  protected openStrategyPicker(chartId: string): void {
    this.strategyModalChartId.set(chartId);
  }

  protected closeStrategyPicker(): void {
    this.strategyModalChartId.set(null);
  }

  protected selectStrategyForModalChart(strategyId: string): void {
    const chartId = this.strategyModalChartId();
    if (!chartId) {
      return;
    }
    const selected = this.strategies().find((st) => st.id === strategyId);
    const versionId = selected?.latest_version_id ?? '';
    const isPrimary = this.charts()[0]?.id === chartId;

    this.charts.update((list) =>
      list.map((c) =>
        c.id === chartId ? { ...c, strategyId, versionId } : c,
      ),
    );
    this.strategyModalChartId.set(null);

    if (isPrimary) {
      void this.router.navigate([], {
        relativeTo: this.route,
        queryParams: {
          version: versionId || null,
          strategy: strategyId || null,
          tf: this.timeframeStore.timeframe(),
        },
        queryParamsHandling: 'merge',
        replaceUrl: true,
      });
    }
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
        this.reconcilePrimaryStrategy();
      });
  }

  /** Keeps the primary chart in sync with ?version= / ?strategy= deep links. */
  private reconcilePrimaryStrategy(): void {
    const list = this.strategies();
    const version = this.deepLinkVersion.trim();
    const strategyParam = this.deepLinkStrategy.trim();

    let nextStrategyId = '';
    let nextVersionId = '';

    if (version) {
      const match = list.find((st) => st.latest_version_id === version);
      nextStrategyId = match ? match.id : '';
      nextVersionId = version;
    } else if (strategyParam) {
      const match = list.find((st) => st.id === strategyParam);
      if (match) {
        nextStrategyId = match.id;
        nextVersionId = match.latest_version_id ?? '';
      }
    }

    this.charts.update((charts) => {
      const first = charts[0];
      if (
        !first ||
        (first.strategyId === nextStrategyId && first.versionId === nextVersionId)
      ) {
        return charts;
      }
      return [{ ...first, strategyId: nextStrategyId, versionId: nextVersionId }, ...charts.slice(1)];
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
