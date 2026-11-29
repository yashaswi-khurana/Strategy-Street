import { HttpClient, HttpContext } from '@angular/common/http';
import {
  ChangeDetectionStrategy,
  Component,
  OnInit,
  inject,
  signal,
} from '@angular/core';
import { FormsModule } from '@angular/forms';
import { Router } from '@angular/router';
import { catchError, of } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { SectorLeaderboardResponse } from '../../core/api/generated/models/sector-leaderboard-response';
import { SectorLeaderboardRow } from '../../core/api/generated/models/sector-leaderboard-row';
import { StockStore } from '../../core/state/stock.store';
import { TimeframeStore } from '../../core/state/timeframe.store';
import { BestStrategyCardComponent } from './best-strategy-card.component';
import {
  MatrixRow,
  MatrixStrategyColumn,
  MatrixViewComponent,
} from './matrix-view.component';
import { SectorHeatmapComponent } from './sector-heatmap.component';

@Component({
  selector: 'app-analytics-page',
  standalone: true,
  imports: [
    FormsModule,
    SectorHeatmapComponent,
    MatrixViewComponent,
    BestStrategyCardComponent,
  ],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="analytics-layout">
      <header class="page-card analytics-header">
        <div>
          <h1>Strategy Analytics</h1>
          <p class="muted">Sector scoring heatmap and stock &times; strategy performance matrix.</p>
        </div>

        <div class="controls">
          <label class="inline-field">
            <span class="muted">Strategy ID</span>
            <input
              type="text"
              class="text-input"
              [ngModel]="strategyId()"
              (ngModelChange)="strategyId.set($event)"
              placeholder="strategy-uuid"
            />
          </label>
          <button type="button" class="btn-primary" (click)="loadAnalytics()">
            Load
          </button>
        </div>
      </header>

      <app-best-strategy-card
        [symbol]="stockStore.symbol()"
        [timeframe]="timeframeStore.timeframe()"
      />

      <app-sector-heatmap
        [rows]="sectorRows()"
        (sectorSelect)="onSectorSelect($event)"
      />

      <app-matrix-view
        [strategies]="matrixStrategies()"
        [rows]="matrixRows()"
      />
    </section>
  `,
  styles: [`
    .analytics-layout {
      display: flex;
      flex-direction: column;
      gap: 0.9rem;
    }
    .analytics-header {
      display: flex;
      align-items: center;
      justify-content: space-between;
      flex-wrap: wrap;
      gap: 0.75rem;
    }
    .analytics-header h1 {
      margin: 0 0 0.2rem;
      font-size: 1.2rem;
    }
    .controls {
      display: flex;
      align-items: center;
      gap: 0.5rem;
    }
    .inline-field {
      display: inline-flex;
      align-items: center;
      gap: 0.4rem;
    }
  `],
})
export class AnalyticsPageComponent implements OnInit {
  private readonly http = inject(HttpClient);
  private readonly router = inject(Router);
  protected readonly stockStore = inject(StockStore);
  protected readonly timeframeStore = inject(TimeframeStore);

  protected readonly strategyId = signal<string>('default');
  protected readonly activeRunId = signal<string>('');
  protected readonly sectorRows = signal<readonly SectorLeaderboardRow[]>([]);
  protected readonly matrixStrategies = signal<readonly MatrixStrategyColumn[]>([]);
  protected readonly matrixRows = signal<readonly MatrixRow[]>([]);

  ngOnInit(): void {
    this.loadAnalytics();
  }

  protected loadAnalytics(): void {
    const id = this.strategyId().trim() || 'default';
    this.http
      .get<SectorLeaderboardResponse>(
        `/api/v1/analytics/sectors/${encodeURIComponent(id)}`,
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .pipe(
        catchError(() =>
          of<SectorLeaderboardResponse>({
            run: {},
            scoring_meta: {},
            sectors: [],
          }),
        ),
      )
      .subscribe((res) => {
        this.sectorRows.set(res.sectors ?? []);
        const runId = (res.run as Record<string, unknown>)?.['id'];
        if (typeof runId === 'string') {
          this.activeRunId.set(runId);
        }
      });
  }

  protected onSectorSelect(row: SectorLeaderboardRow): void {
    const runId = this.activeRunId();
    if (runId && row.sector_id) {
      void this.router.navigate(['/backtests', runId], {
        queryParams: { sector_id: row.sector_id },
      });
    }
  }
}
