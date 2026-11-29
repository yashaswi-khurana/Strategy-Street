import { HttpClient, HttpContext } from '@angular/common/http';
import {
  ChangeDetectionStrategy,
  Component,
  effect,
  inject,
  input,
  signal,
} from '@angular/core';
import { catchError, of } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { MetricValueComponent } from '../../shared/metric-value/metric-value.component';

export interface BestStrategyEntry {
  strategy_id: string;
  strategy_name?: string;
  composite_score: number;
  return_pct?: number;
  sharpe_ratio?: number;
}

interface BestStrategiesApiPayload {
  symbol: string;
  timeframe: string;
  strategies: BestStrategyEntry[];
}

@Component({
  selector: 'app-best-strategy-card',
  standalone: true,
  imports: [MetricValueComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="page-card best-card" data-testid="best-strategy-card">
      <header class="best-header">
        <h3>Best Strategies for {{ symbol() }}</h3>
        <span class="pill">{{ timeframe() }}</span>
      </header>

      @if (strategies().length === 0) {
        <p class="muted">No ranked strategies available for {{ symbol() }}.</p>
      } @else {
        <ul class="best-list">
          @for (item of strategies(); track item.strategy_id) {
            <li class="best-row">
              <strong>{{ item.strategy_name ?? item.strategy_id }}</strong>
              <div class="best-metrics">
                <span>Score: <app-metric-value [value]="item.composite_score" kind="ratio" [colorize]="false" /></span>
                <span>Return: <app-metric-value [value]="item.return_pct" kind="pct" /></span>
              </div>
            </li>
          }
        </ul>
      }
    </section>
  `,
  styles: [`
    .best-card {
      display: flex;
      flex-direction: column;
      gap: 0.65rem;
    }
    .best-header {
      display: flex;
      align-items: center;
      justify-content: space-between;
    }
    .best-header h3 {
      margin: 0;
      font-size: 0.95rem;
    }
    .best-list {
      list-style: none;
      margin: 0;
      padding: 0;
      display: flex;
      flex-direction: column;
      gap: 0.45rem;
    }
    .best-row {
      display: flex;
      align-items: center;
      justify-content: space-between;
      padding: 0.5rem 0.7rem;
      border-radius: 6px;
      background: var(--bg-elevated);
    }
    .best-metrics {
      display: flex;
      gap: 0.85rem;
      font-size: 0.82rem;
    }
  `],
})
export class BestStrategyCardComponent {
  private readonly http = inject(HttpClient);

  readonly symbol = input.required<string>();
  readonly timeframe = input<string>('5m');

  protected readonly strategies = signal<readonly BestStrategyEntry[]>([]);

  constructor() {
    effect(
      () => {
        const sym = this.symbol().trim().toUpperCase();
        const tf = this.timeframe();
        if (!sym) {
          return;
        }
        this.http
          .get<BestStrategiesApiPayload>(
            `/api/v1/analytics/stocks/${encodeURIComponent(sym)}/best-strategies?timeframe=${encodeURIComponent(tf)}&limit=5`,
            { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
          )
          .pipe(catchError(() => of<BestStrategiesApiPayload>({ symbol: sym, timeframe: tf, strategies: [] })))
          .subscribe((res) => this.strategies.set(res.strategies ?? []));
      },
      { allowSignalWrites: true },
    );
  }
}
