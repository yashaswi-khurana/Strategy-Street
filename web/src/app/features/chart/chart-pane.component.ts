import {
  ChangeDetectionStrategy,
  Component,
  HostListener,
  computed,
  effect,
  inject,
  input,
  output,
  signal,
} from '@angular/core';

import { AVAILABLE_TIMEFRAMES, Timeframe } from '../../core/state/timeframe.store';
import { ChartDataService } from './chart-data.service';
import { ChartComponent } from './chart.component';
import { ChartMode, RangeChangeEvent, StrategySummary } from './chart.models';
import { SignalInspectorComponent } from './signal-inspector.component';

@Component({
  selector: 'app-chart-pane',
  standalone: true,
  imports: [ChartComponent, SignalInspectorComponent],
  providers: [ChartDataService],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    @if (enlarged()) {
      <div
        class="enlarge-backdrop"
        (click)="enlarged.set(false)"
        data-testid="chart-enlarge-backdrop"
      ></div>
    }

    <article
      class="chart-pane"
      [class.enlarged]="enlarged()"
      [attr.data-chart-id]="chartId()"
      data-testid="chart-pane"
    >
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
      >
        <ng-container chart-overlay-controls>
          <button
            type="button"
            class="hover-pill pane-top-left"
            (click)="openStockPicker.emit()"
            aria-label="Select stock"
            data-testid="chart-symbol-btn"
          >
            {{ symbol() }} &#9662;
          </button>

          <div class="pane-top-right">
            <button
              type="button"
              class="hover-pill"
              (click)="openStrategyPicker.emit()"
              data-testid="chart-strategy-btn"
            >
              Strategy: {{ strategyLabel() }}
            </button>

            @if (versionId()) {
              <button
                type="button"
                class="hover-pill"
                (click)="debugOpen.set(true)"
                data-testid="chart-debug-btn"
              >
                Debug
              </button>
            }

            <button
              type="button"
              class="hover-pill icon-pill"
              [attr.aria-label]="enlarged() ? 'Restore chart size' : 'Enlarge chart'"
              [title]="enlarged() ? 'Restore chart size' : 'Enlarge chart'"
              (click)="toggleEnlarge()"
              data-testid="chart-enlarge-btn"
            >
              {{ enlarged() ? '&#x2922;' : '&#x2921;' }}
            </button>

            @if (removable()) {
              <button
                type="button"
                class="hover-pill icon-pill danger"
                aria-label="Remove chart"
                title="Remove chart"
                (click)="remove.emit()"
                data-testid="remove-chart-btn"
              >
                &times;
              </button>
            }
          </div>

          <div
            class="tf-group pane-bottom-center"
            role="group"
            [attr.aria-label]="'Timeframe for ' + symbol()"
          >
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
        </ng-container>
      </app-chart>

      @if (debugOpen()) {
        <app-signal-inspector
          [versionId]="versionId()"
          [symbol]="symbol()"
          [timeframe]="timeframe()"
          [strategyLabel]="strategyLabel()"
          (close)="debugOpen.set(false)"
        />
      }
    </article>
  `,
  styles: [`
    :host {
      display: flex;
      min-width: 0;
      min-height: 0;
    }
    .enlarge-backdrop {
      position: fixed;
      inset: 0;
      z-index: 150;
      background: rgba(5, 8, 15, 0.72);
      backdrop-filter: blur(8px);
      overflow: auto;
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
    .chart-pane.enlarged {
      position: fixed;
      inset: 1.5rem;
      z-index: 160;
      overflow: auto;
      box-shadow: 0 24px 64px rgba(0, 0, 0, 0.65);
    }
    .hover-pill {
      pointer-events: auto;
      background: rgba(15, 23, 42, 0.88);
      border: 1px solid var(--border-subtle);
      color: var(--text-primary);
      border-radius: 8px;
      padding: 0.25rem 0.6rem;
      font-size: 0.75rem;
      font-weight: 600;
      cursor: pointer;
      backdrop-filter: blur(6px);
    }
    .hover-pill:hover {
      border-color: var(--accent-primary);
    }
    .hover-pill.icon-pill {
      width: 26px;
      height: 26px;
      padding: 0;
      display: inline-flex;
      align-items: center;
      justify-content: center;
      font-size: 0.9rem;
    }
    .hover-pill.danger:hover {
      color: #fca5a5;
      border-color: rgba(239, 68, 68, 0.5);
    }
    .pane-top-left {
      position: absolute;
      top: 0.45rem;
      left: 0.55rem;
      z-index: 20;
    }
    .pane-top-right {
      position: absolute;
      top: 0.45rem;
      right: 0.55rem;
      z-index: 20;
      display: inline-flex;
      align-items: center;
      gap: 0.35rem;
      pointer-events: none;
    }
    .pane-bottom-center {
      position: absolute;
      bottom: 2.25rem;
      left: 50%;
      transform: translateX(-50%);
      max-width: calc(100% - 1rem);
      z-index: 20;
      pointer-events: auto;
    }
    .tf-group {
      display: inline-flex;
      flex-wrap: wrap;
      background: rgba(15, 23, 42, 0.88);
      border: 1px solid var(--border-subtle);
      border-radius: 8px;
      padding: 2px;
      gap: 1px;
      backdrop-filter: blur(6px);
    }
    .tf-btn {
      background: transparent;
      border: none;
      color: var(--text-secondary);
      padding: 0.2rem 0.45rem;
      border-radius: 5px;
      font-size: 0.72rem;
      cursor: pointer;
    }
    .tf-btn.active {
      background: var(--accent-primary);
      color: #090d16;
      font-weight: 600;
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
  readonly openStockPicker = output<void>();
  readonly openStrategyPicker = output<void>();
  readonly remove = output<void>();

  protected readonly enlarged = signal<boolean>(false);
  protected readonly debugOpen = signal<boolean>(false);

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

  @HostListener('document:keydown.escape')
  protected onEscape(): void {
    this.debugOpen.set(false);
    this.enlarged.set(false);
  }

  protected toggleEnlarge(): void {
    this.enlarged.update((v) => !v);
  }

  protected onChartRangeChange(ev: RangeChangeEvent): void {
    if (ev.from < 10) {
      queueMicrotask(() => this.chartData.loadOlderHistory());
    }
  }
}
