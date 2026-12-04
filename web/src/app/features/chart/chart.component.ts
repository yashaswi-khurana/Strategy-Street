import {
  AfterViewInit,
  ChangeDetectionStrategy,
  Component,
  ElementRef,
  InjectionToken,
  OnDestroy,
  ViewChild,
  effect,
  inject,
  input,
  output,
  signal,
} from '@angular/core';

import { Timeframe, isLiveOnlyTimeframe } from '../../core/state/timeframe.store';
import {
  BackfillStatus,
  BarHoverEvent,
  ChartBar,
  ChartMode,
  EquityPoint,
  MarkerClickEvent,
  OverlaySeriesConfig,
  RangeChangeEvent,
  SubchartConfig,
  TradeMarker,
  confidenceColor,
  markerTooltip,
} from './chart.models';
import { LiveBarUpdate } from './chart-data.service';
import {
  ChartAdapter,
  LightweightChartsAdapter,
} from './lightweight-charts.adapter';

export const CHART_ADAPTER_FACTORY = new InjectionToken<() => ChartAdapter>(
  'CHART_ADAPTER_FACTORY',
  {
    providedIn: 'root',
    factory: () => () => new LightweightChartsAdapter(),
  },
);

@Component({
  selector: 'app-chart',
  standalone: true,
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="chart-wrapper">
      <div class="chart-status-strip">
        <div class="strip-left">
          <span
            class="mode-badge"
            [attr.data-live]="isLive()"
            data-testid="chart-live-badge"
          >
            {{ isLive() ? 'LIVE' : 'HISTORICAL' }}
          </span>
          <span class="meta-text">{{ symbol() }} &middot; {{ timeframe() }} &middot; {{ mode() }}</span>
          @if (isLiveOnly()) {
            <span class="live-only-note" data-testid="live-only-note">
              live 1s feed &mdash; up to 35 days of history available
            </span>
          }
          @if (backfillProgress(); as bp) {
            <span class="backfill-pill" data-testid="backfill-pill">
              loading history&hellip; ({{ bp.barsFetched }}/{{ bp.barsExpected }})
            </span>
          }
        </div>

        <div class="strip-right">
          @if (lastTickTime(); as tickTs) {
            <span class="meta-text">Last tick (IST): {{ formatIst(tickTs) }}</span>
          }
        </div>
      </div>

      @if (hoverState().bar; as bar) {
        <div class="hover-readout" data-testid="hover-readout">
          <span>O: {{ bar.open.toFixed(2) }}</span>
          <span>H: {{ bar.high.toFixed(2) }}</span>
          <span>L: {{ bar.low.toFixed(2) }}</span>
          <span>C: {{ bar.close.toFixed(2) }}</span>
          <span>V: {{ bar.volume }}</span>
          @if (bar.isFilled) {
            <span class="filled-tooltip">Forward-filled (missing bar)</span>
          }
          @for (m of hoverState().markers; track m.id) {
            <span
              class="marker-tooltip"
              [attr.data-side]="m.side"
              [style.color]="
                m.confidence !== undefined ? confidenceColor(m.confidence) : null
              "
              [title]="markerTooltip(m)"
            >
              {{ markerTooltip(m) }}
            </span>
          }
        </div>
      }

      <div #mainChartContainer class="main-chart-canvas" data-testid="main-chart-canvas"></div>

      @if (equityCurve().length > 0) {
        <div class="equity-header">Equity &amp; Drawdown</div>
      }
      <div
        #equityChartContainer
        class="equity-chart-canvas"
        [class.hidden]="equityCurve().length === 0"
        data-testid="equity-chart-canvas"
      ></div>
    </div>
  `,
  styles: [`
    .chart-wrapper {
      display: flex;
      flex-direction: column;
      gap: 0.5rem;
    }
    .chart-status-strip {
      display: flex;
      align-items: center;
      justify-content: space-between;
      flex-wrap: wrap;
      gap: 0.5rem;
      padding: 0.45rem 0.75rem;
      border-radius: 8px;
      background: var(--bg-elevated);
      border: 1px solid var(--border-subtle);
      font-size: 0.8rem;
    }
    .strip-left,
    .strip-right {
      display: flex;
      align-items: center;
      gap: 0.6rem;
    }
    .mode-badge {
      padding: 0.15rem 0.5rem;
      border-radius: 999px;
      font-weight: 700;
      font-size: 0.7rem;
      background: rgba(148, 163, 184, 0.2);
      color: var(--text-secondary);
    }
    .mode-badge[data-live='true'] {
      background: rgba(34, 197, 94, 0.2);
      color: var(--status-live);
    }
    .live-only-note {
      color: var(--status-degraded);
      font-size: 0.75rem;
    }
    .backfill-pill {
      padding: 0.15rem 0.55rem;
      border-radius: 999px;
      background: rgba(56, 189, 248, 0.16);
      color: var(--accent-primary);
      font-size: 0.75rem;
    }
    .meta-text {
      color: var(--text-secondary);
    }
    .hover-readout {
      display: flex;
      flex-wrap: wrap;
      gap: 0.75rem;
      padding: 0.35rem 0.75rem;
      border-radius: 6px;
      background: rgba(15, 23, 42, 0.85);
      border: 1px solid var(--border-subtle);
      font-size: 0.78rem;
      font-family: monospace;
    }
    .filled-tooltip {
      color: var(--status-degraded);
    }
    .marker-tooltip[data-side='BUY'] {
      color: var(--status-live);
    }
    .marker-tooltip[data-side='SELL'] {
      color: var(--status-offline);
    }
    .main-chart-canvas {
      width: 100%;
      height: 440px;
      border-radius: 8px;
      overflow: hidden;
      border: 1px solid var(--border-subtle);
    }
    .equity-header {
      font-size: 0.78rem;
      color: var(--text-secondary);
      margin-top: 0.25rem;
    }
    .equity-chart-canvas {
      width: 100%;
      height: 150px;
      border-radius: 8px;
      overflow: hidden;
      border: 1px solid var(--border-subtle);
    }
    .equity-chart-canvas.hidden {
      display: none;
    }
  `],
})
export class ChartComponent implements AfterViewInit, OnDestroy {
  private readonly adapterFactory = inject(CHART_ADAPTER_FACTORY);
  private readonly adapter: ChartAdapter = this.adapterFactory();

  readonly symbol = input.required<string>();
  readonly timeframe = input.required<Timeframe>();
  readonly bars = input<readonly ChartBar[]>([]);
  readonly liveUpdate = input<LiveBarUpdate | null>(null);
  readonly overlays = input<readonly OverlaySeriesConfig[]>([]);
  readonly subcharts = input<readonly SubchartConfig[]>([]);
  readonly markers = input<readonly TradeMarker[]>([]);
  readonly equityCurve = input<readonly EquityPoint[]>([]);
  readonly mode = input<ChartMode>('live');
  readonly isLive = input<boolean>(false);
  readonly lastTickTime = input<string | null>(null);
  readonly backfillProgress = input<BackfillStatus | null>(null);

  readonly barHover = output<BarHoverEvent>();
  readonly rangeChange = output<RangeChangeEvent>();
  readonly markerClick = output<MarkerClickEvent>();

  @ViewChild('mainChartContainer', { static: true })
  private mainContainer!: ElementRef<HTMLElement>;

  @ViewChild('equityChartContainer', { static: true })
  private equityContainer!: ElementRef<HTMLElement>;

  protected readonly hoverState = signal<BarHoverEvent>({ bar: null, markers: [] });
  protected readonly confidenceColor = confidenceColor;
  protected readonly markerTooltip = markerTooltip;
  private readonly mounted = signal<boolean>(false);

  constructor() {
    effect(() => {
      const data = this.bars();
      if (this.mounted()) {
        this.adapter.setData(data);
      }
    });

    effect(() => {
      const update = this.liveUpdate();
      if (this.mounted() && update) {
        if (update.isTick) {
          this.adapter.scheduleTickUpdate(update.bar);
        } else {
          this.adapter.updateBar(update.bar);
        }
      }
    });

    effect(() => {
      const overlays = this.overlays();
      if (this.mounted()) {
        this.adapter.setOverlays(overlays);
      }
    });

    effect(() => {
      const subcharts = this.subcharts();
      if (this.mounted()) {
        this.adapter.setSubcharts(subcharts);
      }
    });

    effect(() => {
      const markers = this.markers();
      if (this.mounted()) {
        this.adapter.setMarkers(markers);
      }
    });

    effect(() => {
      const eq = this.equityCurve();
      if (this.mounted()) {
        this.adapter.setEquityCurve(eq);
      }
    });
  }

  ngAfterViewInit(): void {
    this.adapter.mount(
      this.mainContainer.nativeElement,
      this.equityContainer.nativeElement,
      {
        // lightweight-charts fires these synchronously while applying data,
        // which can happen inside an Angular effect. Writing signals there
        // throws NG0600 and aborts the effect flush, so defer to a microtask.
        onBarHover: (ev) => {
          queueMicrotask(() => {
            this.hoverState.set(ev);
            this.barHover.emit(ev);
          });
        },
        onRangeChange: (ev) => {
          queueMicrotask(() => this.rangeChange.emit(ev));
        },
        onMarkerClick: (ev) => {
          queueMicrotask(() => this.markerClick.emit(ev));
        },
      },
    );
    this.mounted.set(true);
  }

  ngOnDestroy(): void {
    this.mounted.set(false);
    this.adapter.destroy();
  }

  protected isLiveOnly(): boolean {
    return isLiveOnlyTimeframe(this.timeframe());
  }

  protected formatIst(iso: string): string {
    const ms = Date.parse(iso);
    if (!Number.isFinite(ms)) {
      return iso;
    }
    return new Intl.DateTimeFormat('en-IN', {
      timeZone: 'Asia/Kolkata',
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
      hour12: false,
    }).format(new Date(ms));
  }
}
