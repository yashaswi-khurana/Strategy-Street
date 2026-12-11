import {
  ChangeDetectionStrategy,
  Component,
  computed,
  effect,
  inject,
  input,
  output,
} from '@angular/core';

import { AVAILABLE_TIMEFRAMES, Timeframe } from '../../core/state/timeframe.store';
import { ChartDataService } from './chart-data.service';
import { ChartComponent } from './chart.component';
import { ChartMode, RangeChangeEvent, StrategySummary } from './chart.models';

@Component({
  selector: 'app-chart-pane',
  standalone: true,
  imports: [ChartComponent],
  providers: [ChartDataService],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <article class="chart-pane" [attr.data-chart-id]="chartId()" data-testid="chart-pane">
      <div class="pane-header">
        <div class="pane-controls">
          <label class="inline-field">
            <span class="muted">Stock</span>
            <select
              class="text-input compact"
              [value]="symbol()"
              (change)="onSymbolSelect($event)"
              aria-label="Stock for chart"
              data-testid="chart-symbol-select"
            >
              @for (sym of dropdownSymbols(); track sym) {
                <option [value]="sym" [selected]="sym === symbol()">{{ sym }}</option>
              }
            </select>
          </label>

          <button
            type="button"
            class="btn-secondary strategy-btn"
            (click)="openStrategyPicker.emit()"
            data-testid="chart-strategy-btn"
          >
            Strategy: {{ strategyLabel() }}
          </button>
        </div>

        @if (removable()) {
          <button
            type="button"
            class="remove-btn"
            aria-label="Remove chart"
            title="Remove chart"
            (click)="remove.emit()"
            data-testid="remove-chart-btn"
          >
            &times;
          </button>
        }
      </div>

      <div class="tf-group" role="group" [attr.aria-label]="'Timeframe for ' + symbol()">
        @for (tf of availableTimeframes; track tf) {
          <button
            type="button"
            class="tf-btn"
            [class.active]="tf === timeframe()"
            (click)="timeframeChange.emit(tf)"
            [attr.data-testid]="'chart-tf-' + tf"
          >
            {{ tf }}
          </button>
        }
      </div>

      @if (chartData.loadingOlder()) {
        <p class="indicator-status muted" data-testid="loading-older-bars">
          loading older bars&hellip;
        </p>
      } @else if (chartData.olderHistoryError()) {
        <p class="indicator-status error" role="alert" data-testid="older-bars-error">
          {{ chartData.olderHistoryError() }}
        </p>
      }

      @if (chartData.indicatorStatus() === 'loading') {
        <p class="indicator-status muted" data-testid="strategy-indicator-loading">
          Computing strategy indicators…
        </p>
      } @else if (chartData.indicatorStatus() === 'error') {
        <p class="indicator-status error" role="alert" data-testid="strategy-indicator-error">
          Strategy indicators unavailable: {{ chartData.indicatorError() }}
        </p>
      } @else if (chartData.indicatorStatus() === 'empty') {
        <p class="indicator-status muted" data-testid="strategy-indicator-empty">
          This strategy declares no plottable indicator columns.
        </p>
      } @else if (chartData.overlays().length > 0 || chartData.subcharts().length > 0) {
        <div class="indicator-legend" data-testid="strategy-legend">
          <span class="legend-label">{{ strategyLabel() }}</span>
          @for (overlay of chartData.overlays(); track overlay.id) {
            <span class="legend-chip">
              <i [style.background]="overlay.color"></i>{{ overlay.name }}
            </span>
          }
          @for (sub of chartData.subcharts(); track sub.id) {
            <span class="legend-chip">
              <i [style.background]="sub.color"></i>{{ sub.name }} (pane)
            </span>
          }
        </div>
      }

      <app-chart
        [symbol]="symbol()"
        [timeframe]="timeframe()"
        [bars]="chartData.bars()"
        [liveUpdate]="chartData.liveUpdate()"
        [overlays]="chartData.overlays()"
        [subcharts]="chartData.subcharts()"
        [markers]="chartData.markers()"
        [equityCurve]="chartData.equityCurve()"
        [mode]="chartMode()"
        [isLive]="chartData.isLive()"
        [lastTickTime]="chartData.lastTickTime()"
        [backfillProgress]="chartData.backfillProgress()"
        (rangeChange)="onChartRangeChange($event)"
      />
    </article>
  `,
  styles: [`
    :host {
      display: flex;
      min-height: 0;
    }
    .chart-pane {
      display: flex;
      flex-direction: column;
      gap: 0.5rem;
      padding: 0.75rem;
      border-radius: 10px;
      background: var(--bg-canvas);
      border: 1px solid var(--border-subtle);
      min-width: 0;
      min-height: 0;
      flex: 1;
    }
    .pane-header {
      display: flex;
      align-items: center;
      justify-content: space-between;
      flex-wrap: wrap;
      gap: 0.5rem;
    }
    .pane-controls {
      display: flex;
      align-items: center;
      flex-wrap: wrap;
      gap: 0.5rem;
    }
    .inline-field {
      display: inline-flex;
      align-items: center;
      gap: 0.4rem;
      font-size: 0.8rem;
    }
    select.text-input.compact {
      width: 140px;
    }
    .strategy-btn {
      padding: 0.38rem 0.7rem;
      font-size: 0.8rem;
    }
    .tf-group {
      display: inline-flex;
      flex-wrap: wrap;
      align-self: flex-start;
      background: var(--bg-elevated);
      border: 1px solid var(--border-subtle);
      border-radius: 6px;
      padding: 2px;
      gap: 1px;
    }
    .tf-btn {
      background: transparent;
      border: none;
      color: var(--text-secondary);
      padding: 0.2rem 0.45rem;
      border-radius: 4px;
      font-size: 0.74rem;
      cursor: pointer;
    }
    .tf-btn.active {
      background: var(--accent-primary);
      color: #090d16;
      font-weight: 600;
    }
    .remove-btn {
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
    .remove-btn:hover {
      color: #fca5a5;
      border-color: rgba(239, 68, 68, 0.5);
    }
    .indicator-status {
      margin: 0;
      font-size: 0.8rem;
    }
    .indicator-status.error {
      color: #f87171;
    }
    .indicator-legend {
      display: flex;
      align-items: center;
      flex-wrap: wrap;
      gap: 0.5rem;
      padding: 0.35rem 0.6rem;
      border-radius: 6px;
      background: var(--bg-elevated);
      border: 1px solid var(--border-subtle);
      font-size: 0.78rem;
    }
    .legend-label {
      font-weight: 600;
      color: var(--accent-primary);
      margin-right: 0.25rem;
    }
    .legend-chip {
      display: inline-flex;
      align-items: center;
      gap: 0.3rem;
      color: var(--text-primary);
    }
    .legend-chip i {
      display: inline-block;
      width: 10px;
      height: 10px;
      border-radius: 2px;
    }
  `],
})
export class ChartPaneComponent {
  protected readonly chartData = inject(ChartDataService);
  protected readonly availableTimeframes = AVAILABLE_TIMEFRAMES;

  readonly chartId = input.required<string>();
  readonly symbol = input.required<string>();
  readonly timeframe = input.required<Timeframe>();
  readonly watchlist = input.required<readonly string[]>();
  readonly strategies = input.required<readonly StrategySummary[]>();
  readonly strategyId = input<string>('');
  readonly versionId = input<string>('');
  readonly runId = input<string>('');
  readonly removable = input<boolean>(false);

  readonly symbolChange = output<string>();
  readonly timeframeChange = output<Timeframe>();
  readonly openStrategyPicker = output<void>();
  readonly remove = output<void>();

  protected readonly chartMode = computed<ChartMode>(() =>
    this.runId().trim() ? 'backtest' : 'live',
  );

  protected readonly dropdownSymbols = computed<readonly string[]>(() => {
    const sym = this.symbol().trim().toUpperCase();
    const list = this.watchlist();
    if (!sym || list.includes(sym)) {
      return list;
    }
    return [sym, ...list];
  });

  protected readonly strategyLabel = computed<string>(() => {
    const sid = this.strategyId().trim();
    if (sid) {
      const match = this.strategies().find((st) => st.id === sid);
      if (match) {
        return `${match.name} (v${match.current_version})`;
      }
    }
    const vid = this.versionId().trim();
    if (vid) {
      return `Version ${vid.slice(0, 8)}…`;
    }
    return 'None';
  });

  constructor() {
    effect(
      () => {
        const id = this.chartId();
        const symbol = this.symbol();
        const tf = this.timeframe();
        this.chartData.setSlotId(id);
        this.chartData.activateView(symbol, tf);
      },
      { allowSignalWrites: true },
    );

    effect(
      () => {
        const symbol = this.symbol();
        const tf = this.timeframe();
        const ver = this.versionId();
        this.chartData.loadStrategyIndicators(ver, symbol, tf);
      },
      { allowSignalWrites: true },
    );

    effect(
      () => {
        const symbol = this.symbol();
        const run = this.runId();
        this.chartData.loadBacktestResults(run, symbol);
      },
      { allowSignalWrites: true },
    );
  }

  protected onSymbolSelect(event: Event): void {
    const select = event.target as HTMLSelectElement;
    this.symbolChange.emit(select.value);
  }

  protected onChartRangeChange(ev: RangeChangeEvent): void {
    if (ev.from < 10) {
      queueMicrotask(() => this.chartData.loadOlderHistory());
    }
  }
}
