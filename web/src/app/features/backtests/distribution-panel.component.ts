import { ChangeDetectionStrategy, Component, computed, input } from '@angular/core';

import { BacktestRunSummary } from '../../core/api/generated/models/backtest-run-summary';
import { StockMetric } from '../../core/api/generated/models/stock-metric';
import { MetricValueComponent } from '../../shared/metric-value/metric-value.component';

interface ReturnBucket {
  label: string;
  count: number;
  positive: boolean;
}

@Component({
  selector: 'app-distribution-panel',
  standalone: true,
  imports: [MetricValueComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="page-card dist-card">
      <div class="dist-stats">
        <div class="stat-box">
          <span class="muted">Profitable Stocks</span>
          <strong class="stat-pos">{{ profitableCount() }}</strong>
        </div>
        <div class="stat-box">
          <span class="muted">Losing Stocks</span>
          <strong class="stat-neg">{{ losingCount() }}</strong>
        </div>
        <div class="stat-box">
          <span class="muted">Insufficient Data</span>
          <strong>{{ insufficientCount() }}</strong>
        </div>
        <div class="stat-box">
          <span class="muted">Median Sharpe</span>
          <app-metric-value [value]="summary()?.median_sharpe" kind="ratio" [colorize]="false" />
        </div>
        <div class="stat-box">
          <span class="muted">Avg Return</span>
          <app-metric-value [value]="summary()?.avg_return_pct" kind="pct" />
        </div>
      </div>

      <div class="histogram" aria-label="Return distribution histogram">
        @for (b of buckets(); track b.label) {
          <div class="hist-col">
            <div class="hist-bar-wrap">
              <div
                class="hist-bar"
                [class.pos]="b.positive"
                [style.height.%]="barHeight(b.count)"
              ></div>
            </div>
            <span class="hist-count">{{ b.count }}</span>
            <span class="hist-label">{{ b.label }}</span>
          </div>
        }
      </div>
    </section>
  `,
  styles: [`
    .dist-card {
      display: flex;
      flex-direction: column;
      gap: 1rem;
    }
    .dist-stats {
      display: grid;
      grid-template-columns: repeat(5, minmax(0, 1fr));
      gap: 0.75rem;
    }
    .stat-box {
      display: flex;
      flex-direction: column;
      gap: 0.25rem;
      padding: 0.65rem;
      border-radius: 6px;
      background: var(--bg-elevated);
    }
    .stat-pos {
      color: var(--status-live);
    }
    .stat-neg {
      color: var(--status-offline);
    }
    .histogram {
      display: grid;
      grid-template-columns: repeat(6, minmax(0, 1fr));
      gap: 0.5rem;
      align-items: end;
      height: 120px;
      padding-top: 0.5rem;
    }
    .hist-col {
      display: flex;
      flex-direction: column;
      align-items: center;
      gap: 0.2rem;
      height: 100%;
    }
    .hist-bar-wrap {
      flex: 1;
      width: 100%;
      display: flex;
      align-items: flex-end;
      justify-content: center;
    }
    .hist-bar {
      width: 60%;
      min-height: 2px;
      border-radius: 4px 4px 0 0;
      background: var(--status-offline);
    }
    .hist-bar.pos {
      background: var(--status-live);
    }
    .hist-count {
      font-size: 0.75rem;
      font-weight: 600;
    }
    .hist-label {
      font-size: 0.7rem;
      color: var(--text-secondary);
    }
  `],
})
export class DistributionPanelComponent {
  readonly summary = input<BacktestRunSummary | null>(null);
  readonly metrics = input<readonly StockMetric[]>([]);
  readonly failedStocks = input<number>(0);

  protected readonly profitableCount = computed(() => {
    const s = this.summary();
    if (s) {
      return s.profitable_stocks;
    }
    return this.metrics().filter((m) => m.return_pct > 0).length;
  });

  protected readonly losingCount = computed(() => {
    const s = this.summary();
    if (s) {
      return Math.max(0, s.stock_count - s.profitable_stocks);
    }
    return this.metrics().filter((m) => m.return_pct <= 0).length;
  });

  protected readonly insufficientCount = computed(() => this.failedStocks());

  protected readonly buckets = computed<ReturnBucket[]>(() => {
    const list = this.metrics();
    const defs: Array<{ label: string; min: number; max: number; positive: boolean }> = [
      { label: '<-10%', min: -Infinity, max: -10, positive: false },
      { label: '-10..0%', min: -10, max: 0, positive: false },
      { label: '0..5%', min: 0, max: 5, positive: true },
      { label: '5..15%', min: 5, max: 15, positive: true },
      { label: '15..30%', min: 15, max: 30, positive: true },
      { label: '>30%', min: 30, max: Infinity, positive: true },
    ];
    return defs.map((d) => ({
      label: d.label,
      positive: d.positive,
      count: list.filter((m) => m.return_pct >= d.min && m.return_pct < d.max)
        .length,
    }));
  });

  protected barHeight(count: number): number {
    const max = Math.max(1, ...this.buckets().map((b) => b.count));
    return Math.round((count / max) * 100);
  }
}
