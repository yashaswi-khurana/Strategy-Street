import { HttpClient, HttpContext } from '@angular/common/http';
import {
  ChangeDetectionStrategy,
  Component,
  effect,
  inject,
  input,
  signal,
  untracked,
} from '@angular/core';
import { RouterLink } from '@angular/router';
import { catchError, of } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { BacktestResultsPage } from '../../core/api/generated/models/backtest-results-page';
import { BacktestRunStatus } from '../../core/api/generated/models/backtest-run-status';
import { StockMetric } from '../../core/api/generated/models/stock-metric';
import {
  formatCount,
  formatPct,
  formatRatio,
} from '../../shared/metric-value/metric-format';
import { MetricValueComponent } from '../../shared/metric-value/metric-value.component';

export type SortColumn =
  | 'return_pct'
  | 'win_rate_pct'
  | 'profit_factor'
  | 'sharpe_ratio'
  | 'sortino_ratio'
  | 'calmar_ratio'
  | 'max_drawdown_pct'
  | 'total_trades';

export type SortDirection = 'asc' | 'desc';

export interface TradeRecord {
  symbol?: string;
  entry_time?: string;
  exit_time?: string;
  side?: string;
  qty?: number;
  entry_price?: number;
  exit_price?: number;
  gross_pnl?: number;
  charges?: number;
  net_pnl?: number;
  holding_bars?: number;
  is_win?: boolean;
  reason?: string;
  add_steps?: number;
}

interface SymbolResultTrades {
  trades?: TradeRecord[];
  trades_url?: string;
}

function escapeCsv(val: string): string {
  return val.includes(',') || val.includes('"')
    ? `"${val.replace(/"/g, '""')}"`
    : val;
}

function num(value: number | undefined): string {
  return value === undefined || !Number.isFinite(value) ? '' : String(value);
}

export function buildTradesCsv(
  symbol: string,
  trades: readonly TradeRecord[],
): string {
  const header = [
    'Symbol',
    'Entry Time',
    'Exit Time',
    'Side',
    'Qty',
    'Entry Price',
    'Exit Price',
    'Gross PnL',
    'Charges',
    'Net PnL',
    'Holding Bars',
    'Win',
    'Reason',
    'Add Steps',
  ].join(',');
  const lines = trades.map((t) =>
    [
      escapeCsv(t.symbol ?? symbol),
      escapeCsv(t.entry_time ?? ''),
      escapeCsv(t.exit_time ?? ''),
      escapeCsv(t.side ?? ''),
      num(t.qty),
      num(t.entry_price),
      num(t.exit_price),
      num(t.gross_pnl),
      num(t.charges),
      num(t.net_pnl),
      num(t.holding_bars),
      t.is_win === undefined ? '' : String(t.is_win),
      escapeCsv(t.reason ?? ''),
      num(t.add_steps),
    ].join(','),
  );
  return [header, ...lines].join('\n');
}

export function buildResultsCsv(rows: readonly StockMetric[]): string {
  const header = [
    'Symbol',
    'Sector',
    'Return %',
    'Win Rate %',
    'Profit Factor',
    'Sharpe',
    'Sortino',
    'Calmar',
    'MDD %',
    'Trades',
  ].join(',');

  const lines = rows.map((r) =>
    [
      escapeCsv(r.symbol),
      escapeCsv(r.sector_name ?? 'n/a'),
      escapeCsv(formatPct(r.return_pct)),
      escapeCsv(formatPct(r.win_rate_pct)),
      escapeCsv(formatRatio(r.profit_factor)),
      escapeCsv(formatRatio(r.sharpe_ratio)),
      escapeCsv(formatRatio(r.sortino_ratio)),
      escapeCsv(formatRatio(r.calmar_ratio)),
      escapeCsv(formatPct(r.max_drawdown_pct)),
      escapeCsv(formatCount(r.total_trades)),
    ].join(','),
  );

  return [header, ...lines].join('\n');
}

@Component({
  selector: 'app-results-table',
  standalone: true,
  imports: [RouterLink, MetricValueComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="page-card results-card">
      <header class="results-header">
        <div>
          <h3>Per-Stock Results</h3>
          @if (status() === 'CANCELLED') {
            <p class="partial-note" data-testid="partial-results-note">
              Run was cancelled — showing partial results collected before cancellation.
            </p>
          }
        </div>
        <button
          type="button"
          class="btn-secondary"
          [disabled]="rows().length === 0"
          (click)="exportCsv()"
          data-testid="export-csv-btn"
        >
          Export CSV
        </button>
      </header>

      <div class="table-scroll">
        <table class="data-table" data-testid="results-table">
          <thead>
            <tr>
              <th>Symbol</th>
              <th>
                <button type="button" class="sort-btn" (click)="toggleSort('return_pct')">
                  Return % {{ sortIndicator('return_pct') }}
                </button>
              </th>
              <th>
                <button type="button" class="sort-btn" (click)="toggleSort('win_rate_pct')">
                  Win % {{ sortIndicator('win_rate_pct') }}
                </button>
              </th>
              <th>
                <button type="button" class="sort-btn" (click)="toggleSort('profit_factor')">
                  PF {{ sortIndicator('profit_factor') }}
                </button>
              </th>
              <th>
                <button type="button" class="sort-btn" (click)="toggleSort('sharpe_ratio')">
                  Sharpe {{ sortIndicator('sharpe_ratio') }}
                </button>
              </th>
              <th>
                <button type="button" class="sort-btn" (click)="toggleSort('sortino_ratio')">
                  Sortino {{ sortIndicator('sortino_ratio') }}
                </button>
              </th>
              <th>
                <button type="button" class="sort-btn" (click)="toggleSort('calmar_ratio')">
                  Calmar {{ sortIndicator('calmar_ratio') }}
                </button>
              </th>
              <th>
                <button type="button" class="sort-btn" (click)="toggleSort('max_drawdown_pct')">
                  MDD % {{ sortIndicator('max_drawdown_pct') }}
                </button>
              </th>
              <th>
                <button type="button" class="sort-btn" (click)="toggleSort('total_trades')">
                  Trades {{ sortIndicator('total_trades') }}
                </button>
              </th>
              <th>Trades CSV</th>
              <th>Chart</th>
            </tr>
          </thead>
          <tbody>
            @if (rows().length === 0) {
              <tr>
                <td colspan="11" class="muted empty-cell">No stock results available.</td>
              </tr>
            } @else {
              @for (row of rows(); track row.id) {
                <tr>
                  <td>
                    <a
                      class="chart-link"
                      [routerLink]="['/backtests', row.backtest_run_id, 'stocks', row.symbol]"
                      title="Day/week/month/year returns"
                    >
                      <strong>{{ row.symbol }}</strong>
                    </a>
                    @if (row.data_from) {
                      <div class="partial-data" data-testid="partial-history-note">
                        partial history &mdash; data available from {{ row.data_from.slice(0, 10) }}
                      </div>
                    }
                    @if (row.error) {
                      <div class="stock-error" role="alert" data-testid="stock-error-note">
                        {{ row.error }}
                      </div>
                    }
                  </td>
                  <td><app-metric-value [value]="row.return_pct" kind="pct" /></td>
                  <td><app-metric-value [value]="row.win_rate_pct" kind="pct" [colorize]="false" /></td>
                  <td><app-metric-value [value]="row.profit_factor" kind="ratio" [colorize]="false" /></td>
                  <td><app-metric-value [value]="row.sharpe_ratio" kind="ratio" [colorize]="false" /></td>
                  <td><app-metric-value [value]="row.sortino_ratio" kind="ratio" [colorize]="false" /></td>
                  <td><app-metric-value [value]="row.calmar_ratio" kind="ratio" [colorize]="false" /></td>
                  <td><app-metric-value [value]="row.max_drawdown_pct" kind="pct" [colorize]="false" /></td>
                  <td><app-metric-value [value]="row.total_trades" kind="count" [colorize]="false" /></td>
                  <td class="trade-cell">
                    <button
                      type="button"
                      class="trade-link"
                      [disabled]="!row.trades_uri || downloading() === row.symbol"
                      [attr.title]="row.trades_uri ? 'Download executed trades as CSV' : 'No trade artifact for this run'"
                      (click)="downloadTrades(row)"
                      data-testid="trades-csv-btn"
                    >
                      {{ downloading() === row.symbol ? '…' : 'CSV ↓' }}
                    </button>
                  </td>
                  <td>
                    <a
                      class="chart-link"
                      [routerLink]="['/chart']"
                      [queryParams]="{ symbol: row.symbol, tf: row.timeframe, runId: row.backtest_run_id }"
                    >
                      Chart &rarr;
                    </a>
                  </td>
                </tr>
              }
            }
          </tbody>
        </table>
      </div>

      <footer class="pagination-bar">
        <button
          type="button"
          class="btn-secondary"
          [disabled]="cursorHistory().length === 0"
          (click)="prevPage()"
          data-testid="prev-page-btn"
        >
          &larr; Previous
        </button>
        <span class="muted">Showing {{ rows().length }} rows</span>
        <button
          type="button"
          class="btn-secondary"
          [disabled]="!hasMore()"
          (click)="nextPage()"
          data-testid="next-page-btn"
        >
          Next &rarr;
        </button>
      </footer>
    </section>
  `,
  styles: [`
    .results-card {
      display: flex;
      flex-direction: column;
      gap: 0.75rem;
    }
    .results-header {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 1rem;
    }
    .results-header h3 {
      margin: 0;
      font-size: 1rem;
    }
    .partial-note {
      margin: 0.25rem 0 0;
      color: var(--status-degraded);
      font-size: 0.82rem;
    }
    .partial-data {
      color: var(--status-degraded);
      font-size: 0.72rem;
      white-space: normal;
      min-width: 180px;
    }
    .stock-error {
      color: var(--status-offline);
      font-size: 0.72rem;
      white-space: normal;
      max-width: 280px;
    }
    .table-scroll {
      overflow-x: auto;
    }
    .data-table {
      width: 100%;
      border-collapse: collapse;
      font-size: 0.84rem;
    }
    .data-table th,
    .data-table td {
      padding: 0.5rem 0.6rem;
      border-bottom: 1px solid var(--border-subtle);
      text-align: right;
      white-space: nowrap;
    }
    .data-table th:first-child,
    .data-table td:first-child,
    .data-table th:last-child,
    .data-table td:last-child {
      text-align: left;
    }
    .sort-btn {
      background: transparent;
      border: none;
      color: var(--text-secondary);
      font-weight: 600;
      cursor: pointer;
      padding: 0;
    }
    .chart-link {
      color: var(--accent-primary);
      text-decoration: none;
    }
    .trade-cell {
      text-align: left !important;
    }
    .trade-link {
      background: transparent;
      border: none;
      color: var(--accent-primary);
      cursor: pointer;
      padding: 0;
    }
    .trade-link:disabled {
      color: var(--text-secondary);
      cursor: default;
    }
    .empty-cell {
      text-align: center !important;
      padding: 1.5rem !important;
    }
    .pagination-bar {
      display: flex;
      align-items: center;
      justify-content: space-between;
    }
  `],
})
export class ResultsTableComponent {
  private readonly http = inject(HttpClient);

  readonly runId = input.required<string>();
  readonly status = input<BacktestRunStatus>('COMPLETED');
  readonly sectorId = input<number | null>(null);
  readonly done = input<number>(0);

  protected readonly rows = signal<readonly StockMetric[]>([]);
  protected readonly sortBy = signal<SortColumn>('sharpe_ratio');
  protected readonly sortDir = signal<SortDirection>('desc');
  protected readonly currentCursor = signal<string>('');
  protected readonly nextCursor = signal<string>('');
  protected readonly hasMore = signal<boolean>(false);
  protected readonly cursorHistory = signal<readonly string[]>([]);
  protected readonly downloading = signal<string | null>(null);
  private lastQueryKey = '';

  constructor() {
    effect(
      () => {
        const id = this.runId();
        const sector = this.sectorId();
        // Track completion ticks/status so live rows refetch as stocks finish.
        this.status();
        this.done();
        if (!id) {
          return;
        }
        untracked(() => {
          const key = `${id}:${sector ?? ''}`;
          if (key !== this.lastQueryKey) {
            this.lastQueryKey = key;
            this.cursorHistory.set([]);
            this.currentCursor.set('');
          }
          this.loadPage(
            id,
            this.sortBy(),
            this.sortDir(),
            this.currentCursor(),
            sector,
          );
        });
      },
      { allowSignalWrites: true },
    );
  }

  protected toggleSort(col: SortColumn): void {
    if (this.sortBy() === col) {
      this.sortDir.set(this.sortDir() === 'desc' ? 'asc' : 'desc');
    } else {
      this.sortBy.set(col);
      this.sortDir.set('desc');
    }
    this.cursorHistory.set([]);
    this.currentCursor.set('');
    this.loadPage(
      this.runId(),
      this.sortBy(),
      this.sortDir(),
      '',
      this.sectorId(),
    );
  }

  protected sortIndicator(col: SortColumn): string {
    if (this.sortBy() !== col) {
      return '';
    }
    return this.sortDir() === 'desc' ? '▼' : '▲';
  }

  protected nextPage(): void {
    const next = this.nextCursor();
    if (!next || !this.hasMore()) {
      return;
    }
    this.cursorHistory.update((h) => [...h, this.currentCursor()]);
    this.currentCursor.set(next);
    this.loadPage(
      this.runId(),
      this.sortBy(),
      this.sortDir(),
      next,
      this.sectorId(),
    );
  }

  protected prevPage(): void {
    const history = this.cursorHistory();
    if (history.length === 0) {
      return;
    }
    const prev = history[history.length - 1] ?? '';
    this.cursorHistory.set(history.slice(0, -1));
    this.currentCursor.set(prev);
    this.loadPage(
      this.runId(),
      this.sortBy(),
      this.sortDir(),
      prev,
      this.sectorId(),
    );
  }

  protected exportCsv(): void {
    const csv = buildResultsCsv(this.rows());
    const blob = new Blob([csv], { type: 'text/csv;charset=utf-8;' });
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = `backtest-${this.runId()}-${this.sortBy()}.csv`;
    link.click();
    URL.revokeObjectURL(url);
  }

  protected downloadTrades(row: StockMetric): void {
    this.downloading.set(row.symbol);
    const done = () => this.downloading.set(null);
    this.http
      .get<SymbolResultTrades>(
        `/api/v1/backtests/${encodeURIComponent(this.runId())}/results/${encodeURIComponent(row.symbol)}`,
      )
      .pipe(catchError(() => of<SymbolResultTrades>({})))
      .subscribe((res) => {
        const inline = res.trades ?? [];
        if (inline.length > 0) {
          this.saveTradesCsv(row.symbol, inline);
          done();
          return;
        }
        if (!res.trades_url) {
          done();
          return;
        }
        this.http
          .get<{ trades?: TradeRecord[] }>(res.trades_url)
          .pipe(catchError(() => of({} as { trades?: TradeRecord[] })))
          .subscribe((artifact) => {
            this.saveTradesCsv(row.symbol, artifact.trades ?? []);
            done();
          });
      });
  }

  private saveTradesCsv(symbol: string, trades: readonly TradeRecord[]): void {
    if (trades.length === 0) {
      return;
    }
    const blob = new Blob([buildTradesCsv(symbol, trades)], {
      type: 'text/csv;charset=utf-8;',
    });
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = `backtest-${this.runId()}-${symbol}-trades.csv`;
    link.click();
    URL.revokeObjectURL(url);
  }

  private loadPage(
    runId: string,
    sort: SortColumn,
    dir: SortDirection,
    cursor: string,
    sectorId: number | null,
  ): void {
    const params = new URLSearchParams({
      sort,
      dir,
      limit: '50',
    });
    if (cursor) {
      params.set('cursor', cursor);
    }
    if (sectorId !== null) {
      params.set('sector_id', String(sectorId));
    }

    this.http
      .get<BacktestResultsPage>(
        `/api/v1/backtests/${encodeURIComponent(runId)}/results?${params.toString()}`,
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .pipe(
        catchError(() =>
          of<BacktestResultsPage>({ has_more: false, results: [] }),
        ),
      )
      .subscribe((page) => {
        this.rows.set(page.results ?? []);
        this.hasMore.set(Boolean(page.has_more));
        this.nextCursor.set(page.next_cursor ?? '');
      });
  }
}
