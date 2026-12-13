import { HttpClient, HttpContext } from '@angular/common/http';
import {
  ChangeDetectionStrategy,
  Component,
  OnInit,
  inject,
  signal,
} from '@angular/core';
import { RouterLink } from '@angular/router';
import { catchError, forkJoin, map, of } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { BacktestRun } from '../../core/api/generated/models/backtest-run';
import { ListBacktestRunsResponse } from '../../core/api/generated/models/list-backtest-runs-response';
import { StockMetric } from '../../core/api/generated/models/stock-metric';
import { UiStore } from '../../core/state/ui.store';
import { MetricValueComponent } from '../../shared/metric-value/metric-value.component';

interface StrategyListItem {
  id: string;
  name: string;
  latest_version_id?: string;
}

interface RunSummary {
  pnl: number | null;
  stocks: string;
}

@Component({
  selector: 'app-backtests-page',
  standalone: true,
  imports: [RouterLink, MetricValueComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="page-card runs-page">
      <header class="page-header">
        <div>
          <h1>Backtest Runs</h1>
          <p class="muted">Monitor live multi-stock runs and inspect historical performance.</p>
        </div>
        <a class="btn-primary" routerLink="/strategies">Run from Strategies</a>
      </header>

      @if (runs().length === 0) {
        <div class="skeleton-panel">
          <p>No backtest runs found. Launch a run from Strategies.</p>
        </div>
      } @else {
        <div class="runs-grid" data-testid="runs-grid">
          @for (run of runs(); track run.id) {
            <article class="run-card" [attr.data-testid]="'run-row-' + run.id">
              <a class="run-card-body" [routerLink]="['/backtests', run.id]">
                <div class="card-top">
                  <strong class="strategy-title">{{ strategyLabel(run) }}</strong>
                  <span class="status-chip" [attr.data-status]="run.status">{{ run.status }}</span>
                </div>

                <div class="card-meta">
                  <div>
                    <span class="meta-label">Stocks</span>
                    <span class="meta-val">{{ stockLabel(run) }}</span>
                  </div>
                  <div>
                    <span class="meta-label">Timeframe</span>
                    <span class="meta-val">{{ run.timeframe }}</span>
                  </div>
                  <div>
                    <span class="meta-label">P&amp;L</span>
                    @if (summaries()[run.id]?.pnl !== null && summaries()[run.id]?.pnl !== undefined) {
                      <app-metric-value [value]="summaries()[run.id]!.pnl" kind="money" />
                    } @else {
                      <span class="meta-val muted">&mdash;</span>
                    }
                  </div>
                </div>

                @if (run.status === 'FAILED' && run.error) {
                  <p class="run-error" data-testid="run-error">{{ run.error }}</p>
                }

                <div class="run-id muted">{{ run.id.slice(0, 8) }}&hellip;</div>
              </a>

              <div class="card-actions">
                <button
                  type="button"
                  class="btn-danger"
                  [disabled]="deletingId() === run.id"
                  (click)="deleteRun(run.id)"
                  [attr.data-testid]="'delete-run-' + run.id"
                >
                  {{ deletingId() === run.id ? 'Deleting...' : 'Delete' }}
                </button>
              </div>
            </article>
          }
        </div>
      }
    </section>
  `,
  styles: [`
    .runs-page {
      display: flex;
      flex-direction: column;
      gap: 0.9rem;
    }
    .runs-grid {
      display: grid;
      grid-template-columns: repeat(auto-fill, minmax(280px, 1fr));
      gap: 0.85rem;
    }
    .run-card {
      display: flex;
      flex-direction: column;
      justify-content: space-between;
      gap: 0.75rem;
      padding: 0.9rem;
      border-radius: 10px;
      background: var(--bg-elevated);
      border: 1px solid var(--border-subtle);
    }
    .run-card:hover {
      border-color: var(--accent-primary);
    }
    .run-card-body {
      display: flex;
      flex-direction: column;
      gap: 0.7rem;
      text-decoration: none;
      color: var(--text-primary);
    }
    .card-top {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 0.5rem;
    }
    .strategy-title {
      font-size: 0.95rem;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .card-meta {
      display: grid;
      grid-template-columns: repeat(3, minmax(0, 1fr));
      gap: 0.5rem;
    }
    .meta-label {
      display: block;
      font-size: 0.7rem;
      color: var(--text-secondary);
      text-transform: uppercase;
      letter-spacing: 0.04em;
    }
    .meta-val {
      font-size: 0.85rem;
      font-weight: 600;
    }
    .run-id {
      font-family: monospace;
      font-size: 0.74rem;
    }
    .run-error {
      margin: 0;
      padding: 0.4rem 0.55rem;
      border-radius: 6px;
      background: rgba(239, 68, 68, 0.14);
      border: 1px solid rgba(239, 68, 68, 0.4);
      color: #fca5a5;
      font-size: 0.76rem;
    }
    .card-actions {
      display: flex;
      justify-content: flex-end;
      border-top: 1px solid var(--border-subtle);
      padding-top: 0.55rem;
    }
    .btn-danger {
      padding: 0.35rem 0.7rem;
      border-radius: 6px;
      border: 1px solid var(--status-offline);
      background: transparent;
      color: var(--status-offline);
      font-size: 0.8rem;
      font-weight: 600;
      cursor: pointer;
    }
    .btn-danger:disabled {
      opacity: 0.5;
      cursor: not-allowed;
    }
    .status-chip {
      padding: 0.2rem 0.55rem;
      border-radius: 999px;
      font-size: 0.72rem;
      font-weight: 700;
      background: var(--bg-surface);
      border: 1px solid var(--border-subtle);
    }
    .status-chip[data-status='COMPLETED'] {
      color: var(--status-live);
    }
    .status-chip[data-status='RUNNING'] {
      color: var(--accent-primary);
    }
    .status-chip[data-status='FAILED'],
    .status-chip[data-status='CANCELLED'] {
      color: var(--status-offline);
    }
  `],
})
export class BacktestsPageComponent implements OnInit {
  private readonly http = inject(HttpClient);
  private readonly uiStore = inject(UiStore);
  protected readonly runs = signal<readonly BacktestRun[]>([]);
  protected readonly deletingId = signal<string | null>(null);
  protected readonly strategyByVersion = signal<Readonly<Record<string, string>>>({});
  protected readonly summaries = signal<Readonly<Record<string, RunSummary>>>({});

  ngOnInit(): void {
    const ctx = new HttpContext().set(SKIP_ERROR_TOAST, true);

    this.http
      .get<{ strategies?: StrategyListItem[] }>('/api/v1/strategies', { context: ctx })
      .pipe(catchError(() => of({ strategies: [] })))
      .subscribe((res) => {
        const lookup: Record<string, string> = {};
        for (const st of res.strategies ?? []) {
          if (st.latest_version_id) {
            lookup[st.latest_version_id] = st.name;
          }
        }
        this.strategyByVersion.set(lookup);
      });

    this.http
      .get<ListBacktestRunsResponse>('/api/v1/backtests', { context: ctx })
      .pipe(catchError(() => of<ListBacktestRunsResponse>({ runs: [] })))
      .subscribe((res) => {
        const list = res.runs ?? [];
        this.runs.set(list);
        for (const run of list) {
          if (run.status === 'FAILED' && run.error) {
            this.uiStore.showToast({
              severity: 'error',
              code: `RUN_${run.id.slice(0, 8)}`,
              message: `${this.strategyLabel(run)} (${this.stockLabel(run)} ${run.timeframe}): ${run.error}`,
              durationMs: 0,
            });
          }
        }
        this.loadRunSummaries(list, ctx);
      });
  }

  protected strategyLabel(run: BacktestRun): string {
    return (
      this.strategyByVersion()[run.strategy_version_id] ??
      `Version ${run.strategy_version_id.slice(0, 8)}`
    );
  }

  protected stockLabel(run: BacktestRun): string {
    const summaryStocks = this.summaries()[run.id]?.stocks;
    if (summaryStocks) {
      return summaryStocks;
    }
    const syms = (run.universe_filter as { symbols?: string[] } | undefined)?.symbols;
    if (syms && syms.length > 0) {
      return syms.length <= 2 ? syms.join(', ') : `${syms[0]} +${syms.length - 1}`;
    }
    return `${run.completed_stocks}/${run.total_stocks}`;
  }

  private loadRunSummaries(runs: readonly BacktestRun[], ctx: HttpContext): void {
    const completed = runs.filter((r) => r.status === 'COMPLETED');
    if (completed.length === 0) {
      return;
    }
    const requests = Object.fromEntries(
      completed.map((run) => [
        run.id,
        this.http
          .get<{ results?: StockMetric[] }>(
            `/api/v1/backtests/${encodeURIComponent(run.id)}/results?limit=50`,
            { context: ctx },
          )
          .pipe(
            map((res): RunSummary => {
              const rows = res.results ?? [];
              const pnl =
                rows.length > 0
                  ? rows.reduce((sum, row) => sum + (row.net_pnl ?? 0), 0)
                  : null;
              const syms = rows.map((r) => r.symbol).filter(Boolean);
              const stocks =
                syms.length === 0
                  ? ''
                  : syms.length <= 2
                    ? syms.join(', ')
                    : `${syms[0]} +${syms.length - 1}`;
              return { pnl, stocks };
            }),
            catchError(() => of<RunSummary>({ pnl: null, stocks: '' })),
          ),
      ]),
    );
    forkJoin(requests).subscribe((mapRes) => this.summaries.set(mapRes));
  }

  protected deleteRun(runId: string): void {
    if (this.deletingId()) {
      return;
    }
    this.deletingId.set(runId);
    this.http.delete(`/api/v1/backtests/${encodeURIComponent(runId)}`).subscribe({
      next: () => {
        this.runs.update((list) => list.filter((r) => r.id !== runId));
        this.deletingId.set(null);
      },
      error: () => {
        this.deletingId.set(null);
      },
    });
  }
}
