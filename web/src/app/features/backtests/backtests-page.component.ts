import { HttpClient, HttpContext } from '@angular/common/http';
import {
  ChangeDetectionStrategy,
  Component,
  OnInit,
  inject,
  signal,
} from '@angular/core';
import { RouterLink } from '@angular/router';
import { catchError, of } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { BacktestRun } from '../../core/api/generated/models/backtest-run';
import { ListBacktestRunsResponse } from '../../core/api/generated/models/list-backtest-runs-response';

@Component({
  selector: 'app-backtests-page',
  standalone: true,
  imports: [RouterLink],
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
        <div class="runs-list">
          @for (run of runs(); track run.id) {
            <div class="run-row" [attr.data-testid]="'run-row-' + run.id">
              <a class="run-link" [routerLink]="['/backtests', run.id]">
                <div>
                  <strong>{{ run.id }}</strong>
                  <div class="muted">TF: {{ run.timeframe }} &middot; {{ run.completed_stocks }}/{{ run.total_stocks }} stocks</div>
                </div>
                <span class="status-chip" [attr.data-status]="run.status">{{ run.status }}</span>
              </a>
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
    .runs-list {
      display: flex;
      flex-direction: column;
      gap: 0.5rem;
    }
    .run-row {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 0.75rem;
      padding: 0.75rem 0.9rem;
      border-radius: 8px;
      background: var(--bg-elevated);
      border: 1px solid var(--border-subtle);
    }
    .run-link {
      display: flex;
      align-items: center;
      justify-content: space-between;
      flex: 1;
      text-decoration: none;
      color: var(--text-primary);
      gap: 0.75rem;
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
  protected readonly runs = signal<readonly BacktestRun[]>([]);
  protected readonly deletingId = signal<string | null>(null);

  ngOnInit(): void {
    this.http
      .get<ListBacktestRunsResponse>('/api/v1/backtests', {
        context: new HttpContext().set(SKIP_ERROR_TOAST, true),
      })
      .pipe(catchError(() => of<ListBacktestRunsResponse>({ runs: [] })))
      .subscribe((res) => this.runs.set(res.runs ?? []));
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
