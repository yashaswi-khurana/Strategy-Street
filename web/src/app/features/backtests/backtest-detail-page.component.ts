import { HttpClient, HttpContext } from '@angular/common/http';
import {
  ChangeDetectionStrategy,
  Component,
  DestroyRef,
  effect,
  inject,
  signal,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { ActivatedRoute, Router, RouterLink } from '@angular/router';
import { catchError, map, of } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { BacktestRunSummary } from '../../core/api/generated/models/backtest-run-summary';
import { UiStore } from '../../core/state/ui.store';
import { DistributionPanelComponent } from './distribution-panel.component';
import { ResultsTableComponent } from './results-table.component';
import { RunProgressService } from './run-progress.service';

@Component({
  selector: 'app-backtest-detail-page',
  standalone: true,
  imports: [RouterLink, ResultsTableComponent, DistributionPanelComponent],
  providers: [RunProgressService],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="detail-layout">
      <header class="page-card detail-header">
        <div>
          <h1>Backtest Run <code>{{ runId() }}</code></h1>
          <div class="status-row">
            <span
              class="status-chip"
              [attr.data-status]="progress.status()"
              data-testid="run-status-chip"
            >
              {{ progress.status() }}
            </span>
            @if (progress.isDegraded()) {
              <span class="degraded-hint" data-testid="polling-degraded-hint">
                WS degraded &mdash; polling every 5s
              </span>
            }
          </div>
        </div>

        <div class="header-actions">
          @if (progress.status() === 'FAILED' && progress.run()?.error) {
        <section class="page-card error-banner" role="alert" data-testid="run-error-banner">
          <strong>Backtest failed:</strong> {{ progress.run()?.error }}
        </section>
      }

      @if (!progress.isTerminal()) {
            <button
              type="button"
              class="btn-secondary"
              (click)="progress.cancel()"
              data-testid="cancel-run-btn"
            >
              Cancel Run
            </button>
          }
          <button
            type="button"
            class="btn-danger"
            [disabled]="deleting()"
            (click)="deleteRun()"
            data-testid="delete-run-btn"
          >
            {{ deleting() ? 'Deleting...' : 'Delete Run' }}
          </button>
          <a class="btn-secondary" routerLink="/backtests">All Runs</a>
        </div>
      </header>

      @if (progress.status() === 'FAILED' && progress.run()?.error) {
        <section class="page-card error-banner" role="alert" data-testid="run-error-banner">
          <strong>Backtest failed:</strong> {{ progress.run()?.error }}
        </section>
      }

      @if (!progress.isTerminal()) {
        <section class="page-card progress-card" data-testid="progress-panel">
          <div class="progress-meta">
            <span>
              Progress: {{ progress.done() }} / {{ progress.total() }}
              @if (progress.currentSymbol()) {
                ({{ progress.currentSymbol() }})
              }
            </span>
            <span>ETA: {{ progress.etaSeconds().toFixed(0) }}s ({{ progress.percent().toFixed(1) }}%)</span>
          </div>
          <div class="progress-track" role="progressbar" [attr.aria-valuenow]="progress.percent()" aria-valuemin="0" aria-valuemax="100">
            <div class="progress-fill" [style.width.%]="progress.percent()"></div>
          </div>
        </section>
      }

      @if (progress.coverageWarnings().length > 0) {
        <section class="page-card coverage-card" data-testid="coverage-warnings">
          <h3>Coverage Warnings</h3>
          <p class="muted">Under-covered symbols: {{ progress.coverageWarnings().join(', ') }}</p>
        </section>
      }

      @if (progress.isTerminal()) {
        <app-distribution-panel
          [summary]="summary()"
          [failedStocks]="progress.run()?.failed_stocks ?? 0"
        />
      }
      <app-results-table
        [runId]="runId()"
        [status]="progress.status()"
        [sectorId]="sectorFilter()"
        [done]="progress.done()"
      />
    </section>
  `,
  styles: [`
    .detail-layout {
      display: flex;
      flex-direction: column;
      gap: 0.9rem;
    }
    .detail-header {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 1rem;
    }
    .detail-header h1 {
      margin: 0 0 0.35rem;
      font-size: 1.15rem;
    }
    .status-row,
    .header-actions {
      display: flex;
      align-items: center;
      gap: 0.6rem;
    }
    .status-chip {
      padding: 0.2rem 0.6rem;
      border-radius: 999px;
      font-size: 0.75rem;
      font-weight: 700;
      background: var(--bg-elevated);
      border: 1px solid var(--border-subtle);
    }
    .status-chip[data-status='COMPLETED'] {
      color: var(--status-live);
    }
    .status-chip[data-status='CANCELLED'],
    .status-chip[data-status='FAILED'] {
      color: var(--status-offline);
    }
    .degraded-hint {
      color: var(--status-degraded);
      font-size: 0.8rem;
    }
    .progress-card {
      display: flex;
      flex-direction: column;
      gap: 0.5rem;
    }
    .progress-meta {
      display: flex;
      justify-content: space-between;
      font-size: 0.85rem;
    }
    .progress-track {
      height: 10px;
      border-radius: 999px;
      background: var(--bg-elevated);
      overflow: hidden;
    }
    .progress-fill {
      height: 100%;
      background: var(--accent-primary);
      transition: width 150ms ease;
    }
    .error-banner {
      border-color: rgba(239, 68, 68, 0.5);
      background: rgba(239, 68, 68, 0.14);
      color: #fca5a5;
      font-size: 0.85rem;
    }
    .coverage-card {
      border-color: var(--status-degraded);
    }
    .btn-danger {
      padding: 0.45rem 0.8rem;
      border-radius: 6px;
      border: 1px solid var(--status-offline);
      background: transparent;
      color: var(--status-offline);
      font-weight: 600;
      cursor: pointer;
    }
    .btn-danger:disabled {
      opacity: 0.5;
      cursor: not-allowed;
    }
  `],
})
export class BacktestDetailPageComponent {
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  private readonly http = inject(HttpClient);
  private readonly uiStore = inject(UiStore);
  private readonly destroyRef = inject(DestroyRef);
  protected readonly progress = inject(RunProgressService);

  protected readonly runId = signal<string>('');
  protected readonly sectorFilter = signal<number | null>(null);
  protected readonly summary = signal<BacktestRunSummary | null>(null);
  protected readonly deleting = signal<boolean>(false);

  constructor() {
    this.route.paramMap
      .pipe(
        map((p) => p.get('runId') ?? ''),
        takeUntilDestroyed(this.destroyRef),
      )
      .subscribe((id) => {
        this.runId.set(id);
        if (id) {
          this.progress.track(id);
        }
      });

    this.route.queryParams
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe((q) => {
        const s = Number(q['sector_id']);
        this.sectorFilter.set(Number.isInteger(s) && s > 0 ? s : null);
      });

    effect(
      () => {
        if (this.progress.status() === 'FAILED' && this.progress.run()?.error && this.runId()) {
          this.uiStore.showToast({
            severity: 'error',
            code: `RUN_${this.runId().slice(0, 8)}`,
            message: this.progress.run()!.error!,
            durationMs: 0,
          });
        }
        if (this.progress.isTerminal() && this.runId()) {
          this.http
            .get<BacktestRunSummary>(
              `/api/v1/backtests/${encodeURIComponent(this.runId())}/summary`,
              { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
            )
            .pipe(catchError(() => of(null)))
            .subscribe((s) => this.summary.set(s));
        }
      },
      { allowSignalWrites: true },
    );
  }

  protected deleteRun(): void {
    const id = this.runId();
    if (!id || this.deleting()) {
      return;
    }
    this.deleting.set(true);
    this.http.delete(`/api/v1/backtests/${encodeURIComponent(id)}`).subscribe({
      next: () => {
        this.deleting.set(false);
        void this.router.navigate(['/backtests']);
      },
      error: () => {
        this.deleting.set(false);
      },
    });
  }
}
