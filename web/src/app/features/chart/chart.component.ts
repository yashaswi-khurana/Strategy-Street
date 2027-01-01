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

import { Timeframe } from '../../core/state/timeframe.store';
import {
  BackfillStatus,
  BarHoverEvent,
  ChartBar,
  ChartDisplayOptions,
  ChartMode,
  ChartStyle,
  DEFAULT_CHART_DISPLAY_OPTIONS,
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
  ChartDrawOverlayComponent,
  ChartDrawPoint,
  ScreenDrawPoint,
} from './chart-draw-overlay.component';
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
  imports: [ChartDrawOverlayComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="chart-wrapper">
      <div
        class="main-chart-stage"
        (wheel)="bumpViewVersion()"
        (pointerup)="bumpViewVersion()"
      >
        <div #mainChartContainer class="main-chart-canvas" data-testid="main-chart-canvas"></div>
        <app-chart-draw-overlay
          [pointToChart]="pointToChartFn"
          [chartToPoint]="chartToPointFn"
          [viewVersion]="viewVersion()"
          [storageKey]="drawingStorageKey()"
          [panByPixels]="panByPixelsFn"
        />
        <ng-content select="[chart-overlay-controls]" />
        <div class="chart-nav-controls" role="toolbar" aria-label="Chart view controls" data-testid="chart-nav-controls">
          <button type="button" class="chart-nav-btn" title="Zoom in" aria-label="Zoom in" (click)="zoomIn()" data-testid="chart-zoom-in">+</button>
          <button type="button" class="chart-nav-btn" title="Zoom out" aria-label="Zoom out" (click)="zoomOut()" data-testid="chart-zoom-out">&minus;</button>
          <button type="button" class="chart-nav-btn" title="Reset chart view" aria-label="Reset chart view" (click)="resetView()" data-testid="chart-reset-view">
            <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="M3 12a9 9 0 1 0 3-6.7L3 8"/>
              <path d="M3 3v5h5"/>
            </svg>
          </button>
          <button type="button" class="chart-nav-btn" title="Save chart image" aria-label="Save chart image" (click)="downloadScreenshot()" data-testid="chart-screenshot-btn">
            <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="M4 8a2 2 0 0 1 2-2h2l1.5-2h5L16 6h2a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2z"/>
              <circle cx="12" cy="13" r="3"/>
            </svg>
          </button>
        </div>
      </div>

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
    :host {
      display: flex;
      flex: 1;
      min-width: 0;
      min-height: 0;
    }
    .chart-wrapper {
      display: flex;
      flex-direction: column;
      gap: 0;
      flex: 1;
      min-width: 0;
      min-height: 0;
      background: var(--bg-canvas);
    }
    .main-chart-stage {
      position: relative;
      display: flex;
      flex: 1;
      min-width: 0;
      min-height: 0;
      width: 100%;
      overflow: hidden;
      padding-left: 40px;
    }
    .main-chart-canvas {
      width: 100%;
      flex: 1;
      min-width: 0;
      min-height: 0;
      overflow: hidden;
    }
    .equity-header {
      font-size: 0.72rem;
      font-weight: 600;
      letter-spacing: 0.03em;
      text-transform: uppercase;
      color: var(--text-secondary);
      padding: 0.25rem 0.6rem;
      background: var(--bg-surface);
      border-top: 1px solid var(--border-subtle);
    }
    .equity-chart-canvas {
      width: 100%;
      height: 150px;
      overflow: hidden;
      border-top: 1px solid var(--border-subtle);
    }
    .equity-chart-canvas.hidden {
      display: none;
    }
    .chart-nav-controls {
      position: absolute;
      right: 8px;
      bottom: 8px;
      z-index: 14;
      display: flex;
      flex-direction: column;
      gap: 2px;
      padding: 2px;
      border-radius: 4px;
      background: rgba(19, 23, 34, 0.82);
      border: 1px solid var(--border-subtle);
      box-shadow: 0 4px 12px rgba(0, 0, 0, 0.35);
    }
    .chart-nav-btn {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      width: 24px;
      height: 24px;
      padding: 0;
      border: none;
      border-radius: 3px;
      background: transparent;
      color: var(--text-secondary);
      font-size: 1rem;
      line-height: 1;
      cursor: pointer;
    }
    .chart-nav-btn:hover {
      background: var(--bg-hover);
      color: var(--text-primary);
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
  readonly chartStyle = input<ChartStyle>('candles');
  readonly mode = input<ChartMode>('live');
  readonly isLive = input<boolean>(false);
  readonly lastTickTime = input<string | null>(null);
  readonly backfillProgress = input<BackfillStatus | null>(null);
  readonly drawingStorageKey = input<string>('');
  readonly displayOptions = input<ChartDisplayOptions>(DEFAULT_CHART_DISPLAY_OPTIONS);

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
  protected readonly viewVersion = signal<number>(0);
  private readonly mounted = signal<boolean>(false);

  protected readonly pointToChartFn = (x: number, y: number): ChartDrawPoint | null =>
    this.adapter.pointToChart?.(x, y) ?? null;

  protected readonly chartToPointFn = (logical: number, price: number): ScreenDrawPoint | null =>
    this.adapter.chartToPoint?.(logical, price) ?? null;

  protected readonly panByPixelsFn = (dx: number): void => {
    this.adapter.panByPixels?.(dx);
  };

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

    effect(() => {
      const style = this.chartStyle();
      if (this.mounted()) {
        this.adapter.setChartStyle?.(style);
      }
    });

    effect(() => {
      const options = this.displayOptions();
      if (this.mounted()) {
        this.adapter.setDisplayOptions?.(options);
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
        onViewTransform: () => {
          this.bumpViewVersion();
        },
      },
    );
    this.mounted.set(true);
    this.adapter.setDisplayOptions?.(this.displayOptions());
  }

  protected zoomIn(): void {
    this.adapter.zoomIn?.();
    this.bumpViewVersion();
  }

  protected zoomOut(): void {
    this.adapter.zoomOut?.();
    this.bumpViewVersion();
  }

  protected resetView(): void {
    this.adapter.resetView?.();
    this.bumpViewVersion();
  }

  protected downloadScreenshot(): void {
    const dataUrl = this.adapter.takeScreenshot?.();
    if (!dataUrl || typeof document === 'undefined') {
      return;
    }
    const link = document.createElement('a');
    link.href = dataUrl;
    link.download = `${this.symbol()}-${this.timeframe()}.png`;
    link.click();
  }

  protected bumpViewVersion(): void {
    queueMicrotask(() => this.viewVersion.update((v) => v + 1));
  }

  ngOnDestroy(): void {
    this.mounted.set(false);
    this.adapter.destroy();
  }
}
