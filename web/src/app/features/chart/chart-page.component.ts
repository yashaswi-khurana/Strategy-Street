import {
  ChangeDetectionStrategy,
  Component,
  DestroyRef,
  HostListener,
  OnInit,
  computed,
  effect,
  inject,
  signal,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { HttpClient, HttpContext } from '@angular/common/http';
import { FormsModule } from '@angular/forms';
import { ActivatedRoute } from '@angular/router';
import { catchError, of } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { StockStore } from '../../core/state/stock.store';
import { Timeframe, TimeframeStore } from '../../core/state/timeframe.store';
import { ChartPaneComponent } from './chart-pane.component';
import {
  BuiltinIndicatorInstance,
  ChartStyle,
  IndicatorSeriesStyle,
  StrategyAttachment,
  StrategySummary,
} from './chart.models';

const WORKSPACE_STORAGE_KEY = 'ss_chart_workspace_v1';

interface ChartConfig {
  id: string;
  symbol: string;
  timeframe: Timeframe;
  chartStyle: ChartStyle;
  strategies: readonly StrategyAttachment[];
  indicators: readonly BuiltinIndicatorInstance[];
}

interface PersistedWorkspace {
  charts: readonly ChartConfig[];
  watchlistOpen: boolean;
  nextChartSeq: number;
}

const IST_CLOCK_FORMATTER = new Intl.DateTimeFormat('en-IN', {
  timeZone: 'Asia/Kolkata',
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hour12: false,
});

@Component({
  selector: 'app-chart-page',
  standalone: true,
  imports: [FormsModule, ChartPaneComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="tv-workspace">
      <div class="tv-body">
        <div class="charts-grid" [class.multi]="charts().length > 1">
          @for (chart of charts(); track chart.id) {
            <app-chart-pane
              [chartId]="chart.id"
              [symbol]="chart.symbol"
              [timeframe]="chart.timeframe"
              [watchlist]="stockStore.watchlist()"
              [strategies]="strategies()"
              [attachments]="chart.strategies"
              [indicators]="chart.indicators"
              [chartStyle]="chart.chartStyle"
              [runId]="runId()"
              [removable]="charts().length > 1"
              (symbolChange)="onChartSymbolChange(chart.id, $event)"
              (timeframeChange)="onChartTimeframeChange(chart.id, $event)"
              (chartStyleChange)="onChartStyleChange(chart.id, $event)"
              (openStockPicker)="openStockPicker(chart.id)"
              (openStrategyPicker)="openStrategyPicker(chart.id)"
              (remove)="removeChart(chart.id)"
              (removeStrategy)="removeStrategyFromChart(chart.id, $event)"
              (toggleStrategyHidden)="toggleStrategyHidden(chart.id, $event)"
              (updateStrategySettings)="updateStrategySettings(chart.id, $event.attachmentId, $event.patch)"
              (indicatorsChange)="onChartIndicatorsChange(chart.id, $event)"
            />
          }
        </div>

        @if (watchlistOpen()) {
          <aside
            class="tv-watchlist-rail"
            aria-label="Watchlist"
            data-testid="watchlist-rail"
          >
            <div class="rail-header">
              <span>Watchlist</span>
              <span class="rail-count">{{ filteredWatchlist().length }}/{{ stockStore.watchlist().length }}</span>
              <button
                type="button"
                class="rail-close"
                aria-label="Collapse watchlist"
                title="Collapse watchlist"
                (click)="watchlistOpen.set(false)"
                data-testid="watchlist-collapse-btn"
              >
                &#x203A;
              </button>
            </div>
            <input
              type="search"
              class="rail-search"
              placeholder="Filter symbols..."
              aria-label="Filter watchlist"
              [ngModel]="watchlistQuery()"
              (ngModelChange)="watchlistQuery.set($event)"
              data-testid="watchlist-search"
            />
            <div class="rail-col-heads">
              <span>Symbol</span>
              <span>Exch</span>
            </div>
            <div class="rail-list" role="listbox" aria-label="Watchlist symbols">
              @for (sym of filteredWatchlist(); track sym) {
                <button
                  type="button"
                  class="rail-row"
                  [class.active]="activePrimarySymbol() === sym"
                  (click)="selectWatchlistSymbol(sym)"
                >
                  <span class="rail-sym">{{ sym }}</span>
                  <span class="rail-exch">NSE</span>
                </button>
              }
              @if (filteredWatchlist().length === 0) {
                <p class="muted rail-empty">No matching symbols.</p>
              }
            </div>
          </aside>
        }

        <div class="tv-right-strip" aria-label="Right panel toggles">
          <button
            type="button"
            class="strip-btn"
            [class.active]="watchlistOpen()"
            [attr.aria-expanded]="watchlistOpen()"
            [attr.aria-label]="watchlistOpen() ? 'Collapse watchlist' : 'Expand watchlist'"
            [title]="watchlistOpen() ? 'Collapse watchlist' : 'Expand watchlist'"
            (click)="watchlistOpen.set(!watchlistOpen())"
            data-testid="watchlist-toggle-btn"
          >
            <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="M8 6h13M8 12h13M8 18h13"/>
              <path d="M3 6h.01M3 12h.01M3 18h.01"/>
            </svg>
          </button>
        </div>
      </div>

      <footer class="tv-status-bar">
        <div class="status-left">
          <button
            type="button"
            class="status-btn"
            (click)="addChart()"
            aria-label="Add chart"
            title="Add chart"
            data-testid="add-chart-btn"
          >
            + Add Chart
          </button>
          <span class="status-sep" aria-hidden="true"></span>
          <span class="status-meta">
            {{ charts().length }} {{ charts().length === 1 ? 'pane' : 'panes' }}
          </span>
        </div>

        <div class="status-right">
          <span class="status-meta clock">{{ istClock() }} (IST)</span>
          <span class="status-sep" aria-hidden="true"></span>
          <button
            type="button"
            class="status-btn"
            [class.active]="watchlistOpen()"
            (click)="watchlistOpen.set(!watchlistOpen())"
            aria-label="Toggle watchlist panel"
          >
            Watchlist
          </button>
        </div>
      </footer>

      @if (stockModalChart(); as target) {
        <div
          class="modal-backdrop"
          (click)="closeStockPicker()"
          data-testid="stock-picker-backdrop"
        >
          <div
            class="strategy-modal"
            role="dialog"
            aria-modal="true"
            aria-label="Select stock"
            data-testid="stock-picker-modal"
            (click)="$event.stopPropagation()"
          >
            <header class="modal-header">
              <div>
                <h3>Symbol Search</h3>
                <p class="muted">Active chart: {{ target.symbol }}</p>
              </div>
              <button
                type="button"
                class="modal-close"
                aria-label="Close stock picker"
                (click)="closeStockPicker()"
                data-testid="close-stock-picker-btn"
              >
                &times;
              </button>
            </header>

            <input
              type="search"
              class="text-input"
              placeholder="Search symbol (e.g. TCS, INFY)..."
              [ngModel]="stockSearchQuery()"
              (ngModelChange)="stockSearchQuery.set($event)"
              aria-label="Search stock"
              data-testid="stock-picker-search"
            />

            <div class="strategy-list" role="listbox" aria-label="Available stocks">
              @for (sym of filteredStocks(); track sym) {
                <button
                  type="button"
                  class="strategy-option"
                  [class.active]="target.symbol === sym"
                  (click)="selectStockForModalChart(sym)"
                  [attr.data-testid]="'stock-option-' + sym"
                >
                  <span class="option-title">{{ sym }}</span>
                  <span class="muted exch-tag">NSE</span>
                </button>
              }

              @if (filteredStocks().length === 0) {
                <p class="muted empty-note">No matching stocks.</p>
              }
            </div>
          </div>
        </div>
      }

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
                <h3>Indicators &amp; Strategies &mdash; {{ target.symbol }}</h3>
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
                [class.active]="target.strategies.length === 0"
                (click)="selectStrategyForModalChart('')"
                data-testid="strategy-option-none"
              >
                <span class="option-title">None</span>
                <span class="muted">Clear all strategy overlays</span>
              </button>

              @for (st of strategies(); track st.id) {
                <button
                  type="button"
                  class="strategy-option"
                  [class.active]="isStrategyAttached(target, st.id)"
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
    .tv-workspace {
      display: flex;
      flex-direction: column;
      height: 100%;
      min-height: 0;
      background: var(--bg-canvas);
    }
    .tv-body {
      display: flex;
      flex: 1;
      min-width: 0;
      min-height: 0;
      background: var(--bg-gutter);
      gap: 4px;
    }
    .charts-grid {
      display: grid;
      grid-template-columns: 1fr;
      grid-auto-rows: minmax(0, 1fr);
      gap: 4px;
      flex: 1;
      min-width: 0;
      min-height: 0;
      background: var(--bg-gutter);
    }
    .charts-grid.multi {
      grid-template-columns: repeat(auto-fit, minmax(min(100%, 480px), 1fr));
    }
    .tv-watchlist-rail {
      width: 210px;
      overflow: hidden;
    }
    .tv-watchlist-rail,
    .tv-right-strip {
      flex-shrink: 0;
      display: flex;
      flex-direction: column;
      background: var(--bg-surface);
    }
    .rail-header,
    .rail-col-heads {
      display: flex;
      justify-content: space-between;
      border-bottom: 1px solid var(--border-subtle);
      flex-shrink: 0;
    }
    .rail-header {
      align-items: center;
      gap: 0.35rem;
      height: 38px;
      padding: 0 0.7rem;
      font-size: 0.8rem;
      font-weight: 600;
    }
    .rail-count {
      margin-left: auto;
      font-size: 0.66rem;
      font-weight: 500;
      color: var(--text-secondary);
      font-variant-numeric: tabular-nums;
    }
    .rail-search {
      margin: 0.4rem 0.55rem 0.3rem;
      padding: 0.32rem 0.45rem;
      border-radius: 4px;
      border: 1px solid var(--border-strong);
      background: var(--bg-elevated);
      color: var(--text-primary);
      font-size: 0.74rem;
      outline: none;
      flex-shrink: 0;
    }
    .rail-search:focus { border-color: var(--accent-primary); }
    .rail-empty { padding: 0.5rem 0.65rem; font-size: 0.74rem; }
    .tv-right-strip {
      width: 36px;
      align-items: center;
      padding: 6px 0;
      border-left: 1px solid var(--border-subtle);
    }
    .rail-close,
    .strip-btn,
    .status-btn,
    .modal-close {
      background: transparent;
      border: none;
      color: var(--text-secondary);
      border-radius: 4px;
      cursor: pointer;
    }
    .rail-close:hover,
    .strip-btn:hover,
    .status-btn:hover,
    .modal-close:hover {
      background: var(--bg-hover);
      color: var(--text-primary);
    }
    .strip-btn,
    .modal-close {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      width: 28px;
      height: 28px;
      padding: 0;
    }
    .strip-btn.active {
      background: var(--accent-soft);
      color: #5b9cf6;
    }
    .rail-col-heads {
      padding: 0.3rem 0.7rem;
      font-size: 0.68rem;
      text-transform: uppercase;
      letter-spacing: 0.04em;
      color: var(--text-secondary);
    }
    .rail-list {
      display: flex;
      flex-direction: column;
      overflow-y: auto;
      flex: 1;
    }
    .rail-row {
      display: flex;
      align-items: center;
      justify-content: space-between;
      width: 100%;
      padding: 0.45rem 0.7rem;
      background: transparent;
      border: none;
      border-bottom: 1px solid rgba(42, 46, 57, 0.45);
      color: var(--text-primary);
      font-size: 0.8rem;
      text-align: left;
      cursor: pointer;
      transition: background 0.1s ease;
    }
    .rail-row:hover {
      background: var(--bg-hover);
    }
    .rail-row.active {
      background: var(--accent-soft);
      color: #5b9cf6;
      font-weight: 600;
    }
    .rail-sym {
      font-weight: 600;
    }
    .rail-exch {
      font-size: 0.68rem;
      color: var(--text-secondary);
    }
    .tv-status-bar {
      display: flex;
      align-items: center;
      justify-content: space-between;
      height: 28px;
      padding: 0 0.6rem;
      background: var(--bg-surface);
      border-top: 1px solid var(--border-subtle);
      flex-shrink: 0;
      font-size: 0.72rem;
    }
    .status-left,
    .status-right {
      display: inline-flex;
      align-items: center;
      gap: 0.45rem;
    }
    .status-sep {
      width: 1px;
      height: 14px;
      background: var(--border-subtle);
    }
    .status-meta {
      color: var(--text-secondary);
      font-variant-numeric: tabular-nums;
    }
    .status-btn {
      font-size: 0.72rem;
      font-weight: 600;
      padding: 0.18rem 0.45rem;
    }
    .status-btn.active {
      color: #5b9cf6;
    }
    @media (max-width: 960px) {
      .tv-watchlist-rail {
        display: none;
      }
    }
  `],
})
export class ChartPageComponent implements OnInit {
  protected readonly stockStore = inject(StockStore);
  protected readonly timeframeStore = inject(TimeframeStore);
  private readonly http = inject(HttpClient);
  private readonly route = inject(ActivatedRoute);
  private readonly destroyRef = inject(DestroyRef);

  protected readonly runId = signal<string>('');
  protected readonly strategies = signal<readonly StrategySummary[]>([]);
  protected readonly strategyModalChartId = signal<string | null>(null);
  protected readonly stockModalChartId = signal<string | null>(null);
  protected readonly stockSearchQuery = signal<string>('');
  protected readonly watchlistQuery = signal<string>('');
  private readonly initialWorkspace = this.loadWorkspace();
  protected readonly watchlistOpen = signal<boolean>(this.initialWorkspace.watchlistOpen);
  protected readonly istClock = signal<string>(IST_CLOCK_FORMATTER.format(new Date()));

  private nextChartSeq = this.initialWorkspace.nextChartSeq;
  private deepLinkVersion = '';
  private deepLinkStrategy = '';

  protected readonly charts = signal<readonly ChartConfig[]>(this.initialWorkspace.charts);

  protected readonly activePrimarySymbol = computed<string>(
    () => this.charts()[0]?.symbol ?? this.stockStore.symbol(),
  );

  protected readonly filteredWatchlist = computed<readonly string[]>(() => {
    const q = this.watchlistQuery().trim().toUpperCase();
    const list = this.stockStore.watchlist();
    if (!q) {
      return list;
    }
    return list.filter((sym) => sym.toUpperCase().includes(q));
  });

  protected readonly modalChart = computed<ChartConfig | null>(() => {
    const id = this.strategyModalChartId();
    return id ? (this.charts().find((c) => c.id === id) ?? null) : null;
  });

  protected readonly stockModalChart = computed<ChartConfig | null>(() => {
    const id = this.stockModalChartId();
    return id ? (this.charts().find((c) => c.id === id) ?? null) : null;
  });

  protected readonly filteredStocks = computed<readonly string[]>(() => {
    const q = this.stockSearchQuery().trim().toUpperCase();
    const list = this.stockStore.watchlist();
    if (!q) {
      return list;
    }
    const matches = list.filter((s) => s.toUpperCase().includes(q));
    return matches.length > 0 || list.includes(q) ? matches : [q];
  });

  constructor() {
    this.route.queryParams
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe((params) => {
        if ('runId' in params) {
          this.runId.set(typeof params['runId'] === 'string' ? params['runId'] : '');
        }
        if ('version' in params || 'strategy' in params) {
          this.deepLinkVersion = typeof params['version'] === 'string' ? params['version'] : '';
          this.deepLinkStrategy = typeof params['strategy'] === 'string' ? params['strategy'] : '';
          this.reconcilePrimaryStrategy();
        }
      });

    this.loadStrategies();

    // Seed stores from restored workspace when the URL does not override them.
    const qp = this.route.snapshot.queryParams;
    const primary = this.initialWorkspace.charts[0];
    if (primary) {
      if (!qp['symbol']) this.stockStore.selectStock(primary.symbol, false);
      if (!qp['tf']) this.timeframeStore.selectTimeframe(primary.timeframe, false);
    }

    effect(
      () => {
        this.saveWorkspace({
          charts: this.charts(),
          watchlistOpen: this.watchlistOpen(),
          nextChartSeq: this.nextChartSeq,
        });
      },
    );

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

  ngOnInit(): void {
    const timer = setInterval(() => {
      this.istClock.set(IST_CLOCK_FORMATTER.format(new Date()));
    }, 1000);
    this.destroyRef.onDestroy(() => clearInterval(timer));
  }

  @HostListener('document:keydown.escape')
  protected onEscape(): void {
    this.closeStrategyPicker();
    this.closeStockPicker();
  }

  protected selectWatchlistSymbol(symbol: string): void {
    const firstId = this.charts()[0]?.id;
    if (firstId) {
      this.onChartSymbolChange(firstId, symbol);
    }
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
        chartStyle: 'candles',
        strategies: [],
        indicators: [],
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
    if (this.stockModalChartId() === chartId) {
      this.stockModalChartId.set(null);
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

  protected onChartStyleChange(chartId: string, chartStyle: ChartStyle): void {
    this.charts.update((list) =>
      list.map((c) => (c.id === chartId ? { ...c, chartStyle } : c)),
    );
  }

  protected onChartIndicatorsChange(
    chartId: string,
    indicators: readonly BuiltinIndicatorInstance[],
  ): void {
    this.charts.update((list) =>
      list.map((c) => (c.id === chartId ? { ...c, indicators } : c)),
    );
  }

  private sanitizeIndicators(raw: unknown): BuiltinIndicatorInstance[] {
    if (!Array.isArray(raw)) {
      return [];
    }
    const out: BuiltinIndicatorInstance[] = [];
    for (const entry of raw) {
      if (typeof entry !== 'object' || entry === null) {
        continue;
      }
      const rec = entry as Record<string, unknown>;
      const id = rec['id'];
      const type = rec['type'];
      if (typeof id !== 'string' || typeof type !== 'string') {
        continue;
      }
      const params: Record<string, number> = {};
      const rawParams = rec['params'];
      if (typeof rawParams === 'object' && rawParams !== null) {
        for (const [key, value] of Object.entries(
          rawParams as Record<string, unknown>,
        )) {
          if (typeof value === 'number' && Number.isFinite(value)) {
            params[key] = value;
          }
        }
      }
      const styles: Record<string, IndicatorSeriesStyle> = {};
      const rawStyles = rec['seriesStyles'];
      if (typeof rawStyles === 'object' && rawStyles !== null) {
        for (const [key, value] of Object.entries(
          rawStyles as Record<string, unknown>,
        )) {
          if (typeof value !== 'object' || value === null) {
            continue;
          }
          const styleRec = value as Record<string, unknown>;
          const visible =
            typeof styleRec['visible'] === 'boolean'
              ? styleRec['visible']
              : undefined;
          const color =
            typeof styleRec['color'] === 'string' ? styleRec['color'] : undefined;
          const lineWidth =
            typeof styleRec['lineWidth'] === 'number' &&
            Number.isFinite(styleRec['lineWidth'])
              ? styleRec['lineWidth']
              : undefined;
          if (
            visible !== undefined ||
            color !== undefined ||
            lineWidth !== undefined
          ) {
            styles[key] = { visible, color, lineWidth };
          }
        }
      }
      out.push({
        id,
        type,
        params,
        visible: rec['visible'] !== false,
        seriesStyles: styles,
      });
    }
    return out;
  }

  protected openStockPicker(chartId: string): void {
    this.stockSearchQuery.set('');
    this.stockModalChartId.set(chartId);
  }

  protected closeStockPicker(): void {
    this.stockModalChartId.set(null);
  }

  protected selectStockForModalChart(symbol: string): void {
    const chartId = this.stockModalChartId();
    if (!chartId) {
      return;
    }
    this.onChartSymbolChange(chartId, symbol);
    this.stockModalChartId.set(null);
  }

  protected openStrategyPicker(chartId: string): void {
    this.strategyModalChartId.set(chartId);
  }

  protected closeStrategyPicker(): void {
    this.strategyModalChartId.set(null);
  }

  protected isStrategyAttached(chart: ChartConfig, strategyId: string): boolean {
    return chart.strategies.some((s) => s.strategyId === strategyId);
  }

  protected selectStrategyForModalChart(strategyId: string): void {
    const chartId = this.strategyModalChartId();
    if (!chartId) {
      return;
    }
    if (!strategyId) {
      this.charts.update((list) =>
        list.map((c) => (c.id === chartId ? { ...c, strategies: [] } : c)),
      );
      this.strategyModalChartId.set(null);
      return;
    }
    const selected = this.strategies().find((st) => st.id === strategyId);
    if (!selected?.latest_version_id) {
      this.strategyModalChartId.set(null);
      return;
    }
    const versionId = selected.latest_version_id;
    const attachment: StrategyAttachment = {
      id: `att-${selected.id}-${versionId}`,
      strategyId: selected.id,
      versionId,
      name: `${selected.name} (v${selected.current_version})`,
      version: selected.current_version,
      hidden: false,
      visibleTimeframes: [],
      seriesStyles: {},
      paramOverrides: {},
    };

    this.charts.update((list) =>
      list.map((c) => {
        if (c.id !== chartId) return c;
        if (c.strategies.some((s) => s.versionId === versionId)) {
          return c;
        }
        return { ...c, strategies: [...c.strategies, attachment] };
      }),
    );
    this.strategyModalChartId.set(null);
  }

  protected removeStrategyFromChart(chartId: string, attachmentId: string): void {
    this.charts.update((list) =>
      list.map((c) =>
        c.id === chartId
          ? { ...c, strategies: c.strategies.filter((s) => s.id !== attachmentId) }
          : c,
      ),
    );
  }

  protected toggleStrategyHidden(chartId: string, attachmentId: string): void {
    this.charts.update((list) =>
      list.map((c) =>
        c.id === chartId
          ? {
              ...c,
              strategies: c.strategies.map((s) =>
                s.id === attachmentId ? { ...s, hidden: !s.hidden } : s,
              ),
            }
          : c,
      ),
    );
  }

  protected updateStrategySettings(
    chartId: string,
    attachmentId: string,
    patch: Pick<StrategyAttachment, 'seriesStyles' | 'visibleTimeframes' | 'paramOverrides'>,
  ): void {
    this.charts.update((list) =>
      list.map((c) =>
        c.id === chartId
          ? {
              ...c,
              strategies: c.strategies.map((s) =>
                s.id === attachmentId ? { ...s, ...patch } : s,
              ),
            }
          : c,
      ),
    );
  }

  private loadWorkspace(): PersistedWorkspace {
    const fallback: PersistedWorkspace = {
      charts: [
        {
          id: 'chart-1',
          symbol: this.stockStore.symbol(),
          timeframe: this.timeframeStore.timeframe(),
          chartStyle: 'candles',
          strategies: [],
          indicators: [],
        },
      ],
      watchlistOpen: true,
      nextChartSeq: 2,
    };
    try {
      const raw = typeof localStorage !== 'undefined' ? localStorage.getItem(WORKSPACE_STORAGE_KEY) : null;
      if (!raw) return fallback;
      const parsed = JSON.parse(raw) as Partial<PersistedWorkspace>;
      const validCharts = (parsed.charts ?? [])
        .filter((c): c is ChartConfig => Boolean(c?.id && c?.symbol && c?.timeframe))
        .map((c) => ({
          id: c.id,
          symbol: c.symbol,
          timeframe: c.timeframe,
          chartStyle: c.chartStyle ?? 'candles',
          strategies: Array.isArray(c.strategies) ? c.strategies : [],
          indicators: this.sanitizeIndicators(c.indicators),
        }));
      if (validCharts.length === 0) return fallback;
      return {
        charts: validCharts,
        watchlistOpen: typeof parsed.watchlistOpen === 'boolean' ? parsed.watchlistOpen : true,
        nextChartSeq: typeof parsed.nextChartSeq === 'number' && parsed.nextChartSeq >= 2 ? parsed.nextChartSeq : validCharts.length + 1,
      };
    } catch {
      return fallback;
    }
  }

  private saveWorkspace(state: PersistedWorkspace): void {
    try {
      if (typeof localStorage !== 'undefined') {
        localStorage.setItem(WORKSPACE_STORAGE_KEY, JSON.stringify(state));
      }
    } catch {
      // Ignore storage quota or restricted-context failures.
    }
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
    if (!version && !strategyParam) {
      return;
    }

    let nextAttachment: StrategyAttachment | null = null;
    if (version) {
      const match = list.find((st) => st.latest_version_id === version);
      nextAttachment = {
        id: `att-${match?.id ?? 'link'}-${version}`,
        strategyId: match?.id ?? '',
        versionId: version,
        name: match ? `${match.name} (v${match.current_version})` : `Version ${version.slice(0, 8)}…`,
        version: match?.current_version,
        hidden: false,
        visibleTimeframes: [],
        seriesStyles: {},
        paramOverrides: {},
      };
    } else if (strategyParam) {
      const match = list.find((st) => st.id === strategyParam);
      if (match?.latest_version_id) {
        nextAttachment = {
          id: `att-${match.id}-${match.latest_version_id}`,
          strategyId: match.id,
          versionId: match.latest_version_id,
          name: `${match.name} (v${match.current_version})`,
          version: match.current_version,
          hidden: false,
          visibleTimeframes: [],
          seriesStyles: {},
          paramOverrides: {},
        };
      }
    }

    if (!nextAttachment) {
      return;
    }

    this.charts.update((charts) => {
      const first = charts[0];
      if (!first || first.strategies.some((s) => s.versionId === nextAttachment!.versionId)) {
        return charts;
      }
      return [{ ...first, strategies: [nextAttachment!] }, ...charts.slice(1)];
    });
  }
}
