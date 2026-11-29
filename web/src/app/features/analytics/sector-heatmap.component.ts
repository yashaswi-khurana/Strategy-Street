import {
  ChangeDetectionStrategy,
  Component,
  computed,
  input,
  output,
  signal,
} from '@angular/core';

import { SectorLeaderboardRow } from '../../core/api/generated/models/sector-leaderboard-row';
import {
  HEATMAP_METRICS,
  HeatmapMetricKey,
  mapSectorHeatmap,
} from './sector-heatmap.mapper';

@Component({
  selector: 'app-sector-heatmap',
  standalone: true,
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="page-card heatmap-card">
      <header class="heatmap-header">
        <div>
          <h3>Sector Heatmap</h3>
          <p class="muted">
            Scores are <strong>relative within this run</strong>
            (min {{ model().min.toFixed(2) }} &ndash; max {{ model().max.toFixed(2) }}).
          </p>
        </div>

        <label class="inline-field">
          <span class="muted">Scale by</span>
          <select
            class="select-input"
            [value]="scaleMetric()"
            (change)="onScaleChange($event)"
            aria-label="Heatmap colour scale metric"
          >
            @for (m of metrics; track m.key) {
              <option [value]="m.key">{{ m.label }}</option>
            }
          </select>
        </label>
      </header>

      <div class="table-scroll">
        <table class="heatmap-table" data-testid="sector-heatmap-table">
          <thead>
            <tr>
              <th>Sector</th>
              <th>Stocks</th>
              @for (m of metrics; track m.key) {
                <th>{{ m.label }}</th>
              }
            </tr>
          </thead>
          <tbody>
            @for (item of model().rows; track item.row.sector_name) {
              <tr
                [class.insufficient]="item.row.insufficient_data"
                [attr.data-insufficient]="item.row.insufficient_data"
              >
                <td class="sector-name">
                  <button
                    type="button"
                    class="sector-link"
                    (click)="sectorSelect.emit(item.row)"
                  >
                    {{ item.row.sector_name }}
                  </button>
                  @if (item.row.insufficient_data) {
                    <span class="insuff-tag">insufficient_data</span>
                  }
                </td>
                <td>{{ item.row.stock_count }}</td>
                @for (m of metrics; track m.key) {
                  <td
                    class="heat-cell"
                    [style.background]="item.cells[m.key].colour"
                    [title]="item.cells[m.key].tooltip"
                  >
                    <span class="cell-num">{{ item.cells[m.key].label }}</span>
                  </td>
                }
              </tr>
            }
          </tbody>
        </table>
      </div>
    </section>
  `,
  styles: [`
    .heatmap-card {
      display: flex;
      flex-direction: column;
      gap: 0.75rem;
    }
    .heatmap-header {
      display: flex;
      align-items: center;
      justify-content: space-between;
      flex-wrap: wrap;
      gap: 0.75rem;
    }
    .heatmap-header h3 {
      margin: 0 0 0.2rem;
      font-size: 1rem;
    }
    .inline-field {
      display: inline-flex;
      align-items: center;
      gap: 0.45rem;
    }
    .table-scroll {
      overflow-x: auto;
    }
    .heatmap-table {
      width: 100%;
      border-collapse: collapse;
      font-size: 0.85rem;
    }
    .heatmap-table th,
    .heatmap-table td {
      padding: 0.55rem 0.7rem;
      border: 1px solid var(--border-subtle);
      text-align: right;
    }
    .heatmap-table th:first-child,
    .heatmap-table td:first-child {
      text-align: left;
    }
    .sector-link {
      background: transparent;
      border: none;
      color: var(--text-primary);
      font-weight: 600;
      cursor: pointer;
      padding: 0;
      text-decoration: underline;
    }
    .insuff-tag {
      margin-left: 0.5rem;
      font-size: 0.7rem;
      color: var(--text-secondary);
      padding: 0.1rem 0.35rem;
      border-radius: 4px;
      background: var(--bg-elevated);
    }
    .heat-cell {
      font-variant-numeric: tabular-nums;
      color: var(--text-primary);
      font-weight: 600;
    }
    tr.insufficient .heat-cell {
      color: var(--text-secondary);
    }
  `],
})
export class SectorHeatmapComponent {
  readonly rows = input<readonly SectorLeaderboardRow[]>([]);
  readonly sectorSelect = output<SectorLeaderboardRow>();

  protected readonly metrics = HEATMAP_METRICS;
  protected readonly scaleMetric = signal<HeatmapMetricKey>('composite_score');

  protected readonly model = computed(() =>
    mapSectorHeatmap(this.rows(), this.scaleMetric()),
  );

  protected onScaleChange(event: Event): void {
    const sel = event.target as HTMLSelectElement;
    this.scaleMetric.set(sel.value as HeatmapMetricKey);
  }
}
