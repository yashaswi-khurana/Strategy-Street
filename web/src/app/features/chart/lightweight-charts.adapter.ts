import {
  AreaSeries,
  BarData,
  BarSeries,
  BaselineSeries,
  CandlestickData,
  CandlestickSeries,
  ColorType,
  CrosshairMode,
  HistogramData,
  HistogramSeries,
  IChartApi,
  ISeriesApi,
  ISeriesMarkersPluginApi,
  LineData,
  LineSeries,
  LineStyle,
  LineType,
  LineWidth,
  Logical,
  LogicalRange,
  SeriesMarker,
  SeriesType,
  SingleValueData,
  Time,
  UTCTimestamp,
  createChart,
  createSeriesMarkers,
} from 'lightweight-charts';

import {
  BarHoverEvent,
  ChartBar,
  ChartDisplayOptions,
  ChartStyle,
  DEFAULT_CHART_DISPLAY_OPTIONS,
  EquityPoint,
  MarkerClickEvent,
  confidenceColor,
  OverlaySeriesConfig,
  RangeChangeEvent,
  SeriesLineStyle,
  SubchartConfig,
  TradeMarker,
} from './chart.models';

export interface ChartAdapterCallbacks {
  onBarHover?: (event: BarHoverEvent) => void;
  onRangeChange?: (event: RangeChangeEvent) => void;
  onMarkerClick?: (event: MarkerClickEvent) => void;
  onViewTransform?: () => void;
}

export interface ChartAdapter {
  mount(
    mainContainer: HTMLElement,
    equityContainer: HTMLElement | null,
    callbacks: ChartAdapterCallbacks,
  ): void;
  setData(bars: readonly ChartBar[]): void;
  updateBar(bar: ChartBar): void;
  scheduleTickUpdate(bar: ChartBar): void;
  setOverlays(overlays: readonly OverlaySeriesConfig[]): void;
  setSubcharts(subcharts: readonly SubchartConfig[]): void;
  setMarkers(markers: readonly TradeMarker[]): void;
  setEquityCurve(points: readonly EquityPoint[]): void;
  setChartStyle?(style: ChartStyle): void;
  setDisplayOptions?(options: ChartDisplayOptions): void;
  takeScreenshot?(): string | null;
  zoomIn?(): void;
  zoomOut?(): void;
  resetView?(): void;
  panByPixels?(dx: number): void;
  pointToChart?(x: number, y: number): { logical: number; price: number } | null;
  chartToPoint?(logical: number, price: number): { x: number; y: number } | null;
  destroy(): void;
}

const IST_TIME_FORMATTER = new Intl.DateTimeFormat('en-IN', {
  timeZone: 'Asia/Kolkata',
  month: 'short',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  hour12: false,
});

function formatIstTick(time: Time): string {
  if (typeof time === 'number') {
    return IST_TIME_FORMATTER.format(new Date(time * 1000));
  }
  return String(time);
}

function toLineStyle(style?: SeriesLineStyle): LineStyle {
  if (style === 'dashed') return LineStyle.Dashed;
  if (style === 'dotted') return LineStyle.Dotted;
  return LineStyle.Solid;
}

function toLineWidth(width?: number): LineWidth {
  if (width === 1 || width === 2 || width === 3 || width === 4) {
    return width;
  }
  return 2;
}

function toHeikinAshi(bars: readonly ChartBar[]): ChartBar[] {
  const out: ChartBar[] = [];
  for (let i = 0; i < bars.length; i++) {
    const b = bars[i]!;
    const close = (b.open + b.high + b.low + b.close) / 4;
    const prev = out[i - 1];
    const open = prev ? (prev.open + prev.close) / 2 : (b.open + b.close) / 2;
    out.push({
      ...b,
      open,
      high: Math.max(b.high, open, close),
      low: Math.min(b.low, open, close),
      close,
    });
  }
  return out;
}

function toSingleValuePoint(bar: ChartBar): SingleValueData<UTCTimestamp> {
  return { time: bar.time as UTCTimestamp, value: bar.close };
}

function toCandlePoint(bar: ChartBar, hollow = false): CandlestickData<UTCTimestamp> {
  const time = bar.time as UTCTimestamp;
  if (bar.isFilled) {
    return {
      time,
      open: bar.open,
      high: bar.high,
      low: bar.low,
      close: bar.close,
      color: 'rgba(148, 163, 184, 0.08)',
      borderColor: '#64748b',
      wickColor: '#64748b',
    };
  }
  if (hollow && bar.close >= bar.open) {
    return {
      time,
      open: bar.open,
      high: bar.high,
      low: bar.low,
      close: bar.close,
      color: 'rgba(0, 0, 0, 0)',
      borderColor: '#26a69a',
      wickColor: '#26a69a',
    };
  }
  return {
    time,
    open: bar.open,
    high: bar.high,
    low: bar.low,
    close: bar.close,
  };
}

function toBarPoint(bar: ChartBar): BarData<UTCTimestamp> {
  return {
    time: bar.time as UTCTimestamp,
    open: bar.open,
    high: bar.high,
    low: bar.low,
    close: bar.close,
  };
}

function toVolumePoint(bar: ChartBar): HistogramData<UTCTimestamp> {
  const up = bar.close >= bar.open;
  return {
    time: bar.time as UTCTimestamp,
    value: bar.volume,
    color: bar.isFilled
      ? 'rgba(120, 123, 134, 0.2)'
      : up
        ? 'rgba(38, 166, 154, 0.38)'
        : 'rgba(239, 83, 80, 0.38)',
  };
}

export class LightweightChartsAdapter implements ChartAdapter {
  private mainChart: IChartApi | null = null;
  private equityChart: IChartApi | null = null;

  private mainSeries: ISeriesApi<SeriesType> | null = null;
  private volumeSeries: ISeriesApi<'Histogram'> | null = null;
  private markersPlugin: ISeriesMarkersPluginApi<Time> | null = null;
  private chartStyle: ChartStyle = 'candles';
  private displayOptions: ChartDisplayOptions = { ...DEFAULT_CHART_DISPLAY_OPTIONS };
  private lastBars: readonly ChartBar[] = [];
  private lastChartMarkers: SeriesMarker<Time>[] = [];

  private equitySeries: ISeriesApi<'Area'> | null = null;
  private drawdownSeries: ISeriesApi<'Area'> | null = null;

  private readonly overlaySeries = new Map<string, ISeriesApi<'Line'>>();
  private readonly subchartSeries = new Map<string, ISeriesApi<'Line'>>();

  private barIndexByTime = new Map<number, ChartBar>();
  private markersByTime = new Map<number, TradeMarker[]>();
  private callbacks: ChartAdapterCallbacks = {};

  private resizeObserver: ResizeObserver | null = null;
  private pendingTickBar: ChartBar | null = null;
  private rafId: number | null = null;
  private syncingRange = false;
  private suppressRangeEvents = false;

  mount(
    mainContainer: HTMLElement,
    equityContainer: HTMLElement | null,
    callbacks: ChartAdapterCallbacks,
  ): void {
    this.destroy();
    this.callbacks = callbacks;

    this.mainChart = createChart(mainContainer, {
      layout: {
        attributionLogo: false,
        background: { type: ColorType.Solid, color: '#131722' },
        textColor: '#787b86',
      },
      grid: {
        vertLines: { color: 'rgba(42, 46, 57, 0.55)' },
        horzLines: { color: 'rgba(42, 46, 57, 0.55)' },
      },
      crosshair: {
        mode: CrosshairMode.Normal,
        vertLine: {
          color: '#758696',
          labelBackgroundColor: '#363a45',
        },
        horzLine: {
          color: '#758696',
          labelBackgroundColor: '#363a45',
        },
      },
      localization: { timeFormatter: formatIstTick },
      timeScale: {
        timeVisible: true,
        secondsVisible: true,
        borderColor: '#2a2e39',
        tickMarkFormatter: formatIstTick,
      },
      rightPriceScale: { borderColor: '#2a2e39' },
      width: Math.max(300, mainContainer.clientWidth),
      height: mainContainer.clientHeight || 420,
    });

    this.createMainSeries(this.chartStyle);

    this.volumeSeries = this.mainChart.addSeries(HistogramSeries, {
      priceFormat: { type: 'volume' },
      priceScaleId: '',
    });
    this.volumeSeries.priceScale().applyOptions({
      scaleMargins: { top: 0.8, bottom: 0 },
    });
    this.volumeSeries.applyOptions({ visible: this.displayOptions.volumeVisible });

    this.mainChart.subscribeCrosshairMove((param) => {
      if (typeof param.time !== 'number') {
        this.callbacks.onBarHover?.({ bar: null, markers: [] });
        return;
      }
      const bar = this.barIndexByTime.get(param.time) ?? null;
      const markers = this.markersByTime.get(param.time) ?? [];
      this.callbacks.onBarHover?.({ bar, markers });
    });

    this.mainChart.subscribeClick((param) => {
      if (typeof param.time !== 'number') {
        return;
      }
      const markers = this.markersByTime.get(param.time);
      const first = markers?.[0];
      if (first) {
        this.callbacks.onMarkerClick?.({ marker: first });
      }
    });

    this.mainChart.timeScale().subscribeVisibleLogicalRangeChange((range) => {
      this.handleMainRangeChange(range);
    });

    if (equityContainer) {
      this.mountEquityChart(equityContainer);
    }

    if (typeof ResizeObserver !== 'undefined') {
      this.resizeObserver = new ResizeObserver(() => {
        if (this.mainChart && mainContainer.clientWidth > 0) {
          this.mainChart.applyOptions({
            width: mainContainer.clientWidth,
            height: mainContainer.clientHeight || 420,
          });
          this.callbacks.onViewTransform?.();
        }
        if (this.equityChart && equityContainer && equityContainer.clientWidth > 0) {
          this.equityChart.applyOptions({
            width: equityContainer.clientWidth,
            height: Math.max(130, equityContainer.clientHeight || 150),
          });
        }
      });
      this.resizeObserver.observe(mainContainer);
      if (equityContainer) {
        this.resizeObserver.observe(equityContainer);
      }
    }
  }

  setChartStyle(style: ChartStyle): void {
    if (this.chartStyle === style) {
      return;
    }
    this.chartStyle = style;
    if (!this.mainChart) {
      return;
    }
    const prevRange = this.mainChart.timeScale().getVisibleRange();
    if (this.mainSeries) {
      this.mainChart.removeSeries(this.mainSeries);
      this.mainSeries = null;
      this.markersPlugin = null;
    }
    this.createMainSeries(style);
    if (this.lastBars.length > 0) {
      this.applyMainSeriesData(this.lastBars);
      if (prevRange) {
        try {
          this.mainChart.timeScale().setVisibleRange(prevRange);
        } catch {
          // Ignore when range doesn't overlap.
        }
      }
    }
    this.callbacks.onViewTransform?.();
  }

  private createMainSeries(style: ChartStyle): void {
    if (!this.mainChart) {
      return;
    }
    switch (style) {
      case 'bars':
        this.mainSeries = this.mainChart.addSeries(BarSeries, {
          upColor: this.displayOptions.upColor,
          downColor: this.displayOptions.downColor,
        });
        break;
      case 'line':
        this.mainSeries = this.mainChart.addSeries(LineSeries, {
          color: '#2962ff',
          lineWidth: 2,
        });
        break;
      case 'line_markers':
        this.mainSeries = this.mainChart.addSeries(LineSeries, {
          color: '#2962ff',
          lineWidth: 2,
          pointMarkersVisible: true,
        });
        break;
      case 'step_line':
        this.mainSeries = this.mainChart.addSeries(LineSeries, {
          color: '#2962ff',
          lineWidth: 2,
          lineType: LineType.WithSteps,
        });
        break;
      case 'area':
        this.mainSeries = this.mainChart.addSeries(AreaSeries, {
          lineColor: '#2962ff',
          topColor: 'rgba(41, 98, 255, 0.3)',
          bottomColor: 'rgba(41, 98, 255, 0.02)',
          lineWidth: 2,
        });
        break;
      case 'baseline':
        this.mainSeries = this.mainChart.addSeries(BaselineSeries, {
          baseValue: {
            type: 'price',
            price: this.lastBars[0]?.close ?? 0,
          },
          topLineColor: '#26a69a',
          topFillColor1: 'rgba(38, 166, 154, 0.25)',
          topFillColor2: 'rgba(38, 166, 154, 0.02)',
          bottomLineColor: '#ef5350',
          bottomFillColor1: 'rgba(239, 83, 80, 0.02)',
          bottomFillColor2: 'rgba(239, 83, 80, 0.25)',
        });
        break;
      case 'hollow_candles':
      case 'heikin_ashi':
      case 'candles':
      default:
        this.mainSeries = this.mainChart.addSeries(CandlestickSeries, {
          upColor: this.displayOptions.upColor,
          downColor: this.displayOptions.downColor,
          borderUpColor: this.displayOptions.upColor,
          borderDownColor: this.displayOptions.downColor,
          wickUpColor: this.displayOptions.upColor,
          wickDownColor: this.displayOptions.downColor,
        });
        break;
    }
    this.markersPlugin = createSeriesMarkers(this.mainSeries, this.lastChartMarkers);
  }

  private applyMainSeriesData(bars: readonly ChartBar[]): void {
    if (!this.mainSeries) {
      return;
    }
    if (this.chartStyle === 'bars') {
      (this.mainSeries as ISeriesApi<'Bar'>).setData(bars.map(toBarPoint));
    } else if (
      this.chartStyle === 'line' ||
      this.chartStyle === 'line_markers' ||
      this.chartStyle === 'step_line'
    ) {
      (this.mainSeries as ISeriesApi<'Line'>).setData(
        bars.map(toSingleValuePoint) as LineData<UTCTimestamp>[],
      );
    } else if (this.chartStyle === 'area') {
      (this.mainSeries as ISeriesApi<'Area'>).setData(bars.map(toSingleValuePoint));
    } else if (this.chartStyle === 'baseline') {
      const base = bars[0]?.close ?? 0;
      (this.mainSeries as ISeriesApi<'Baseline'>).applyOptions({
        baseValue: { type: 'price', price: base },
      });
      (this.mainSeries as ISeriesApi<'Baseline'>).setData(bars.map(toSingleValuePoint));
    } else if (this.chartStyle === 'heikin_ashi') {
      (this.mainSeries as ISeriesApi<'Candlestick'>).setData(
        toHeikinAshi(bars).map((b) => toCandlePoint(b, false)),
      );
    } else {
      const hollow = this.chartStyle === 'hollow_candles';
      (this.mainSeries as ISeriesApi<'Candlestick'>).setData(
        bars.map((b) => toCandlePoint(b, hollow)),
      );
    }
  }

  setData(bars: readonly ChartBar[]): void {
    if (!this.mainSeries || !this.volumeSeries) {
      return;
    }
    const timeScale = this.mainChart?.timeScale() ?? null;
    const hasData = this.barIndexByTime.size > 0;
    const prevRange = hasData ? (timeScale?.getVisibleRange() ?? null) : null;
    const prevLogical = hasData
      ? (timeScale?.getVisibleLogicalRange() ?? null)
      : null;
    const prevLen = this.lastBars.length;
    const prevFirstTime = this.lastBars[0]?.time;
    const prevLastTime = this.lastBars[prevLen - 1]?.time;

    this.lastBars = bars;
    this.barIndexByTime.clear();
    for (const bar of bars) {
      this.barIndexByTime.set(bar.time, bar);
    }

    this.suppressRangeEvents = true;
    try {
      this.applyMainSeriesData(bars);
      this.volumeSeries.setData(bars.map(toVolumePoint));
      if (bars.length > 0 && timeScale && prevLogical) {
        const lastTime = bars[bars.length - 1]!.time;
        const prefixLen =
          prevFirstTime !== undefined
            ? bars.findIndex((bar) => bar.time === prevFirstTime)
            : -1;
        const dataShrunk =
          prevLastTime !== undefined && lastTime < prevLastTime;
        const endMoved =
          prevLastTime !== undefined && lastTime !== prevLastTime;
        const scrollPos = timeScale.scrollPosition();
        const atEdge = scrollPos >= -0.5 && scrollPos <= 1.5;
        if (prefixLen > 0) {
          // Older history prepended: shift the viewport by the same indexes.
          timeScale.setVisibleLogicalRange({
            from: (prevLogical.from + prefixLen) as Logical,
            to: (prevLogical.to + prefixLen) as Logical,
          });
        } else if (dataShrunk || (atEdge && endMoved)) {
          // Replay scrub/step moved the series end past the viewport: keep
          // the same window width and slide it to the new last bar.
          const width = Math.max(1, prevLogical.to - prevLogical.from);
          const to = bars.length;
          const from = Math.max(0, to - width);
          timeScale.setVisibleLogicalRange({
            from: from as Logical,
            to: to as Logical,
          });
        } else if (scrollPos > 1.5) {
          // Scrolled ahead of the last bar: re-assert the user's viewport.
          timeScale.setVisibleLogicalRange(prevLogical);
        } else if (prevRange) {
          try {
            timeScale.setVisibleRange(prevRange);
          } catch {
            // Ignore if previous time range no longer overlaps the new dataset.
          }
        }
      }
    } finally {
      this.suppressRangeEvents = false;
    }
    this.callbacks.onViewTransform?.();
  }

  pointToChart(x: number, y: number): { logical: number; price: number } | null {
    if (!this.mainChart || !this.mainSeries) {
      return null;
    }
    const logical = this.mainChart.timeScale().coordinateToLogical(x);
    const price = this.mainSeries.coordinateToPrice(y);
    if (logical === null || price === null) {
      return null;
    }
    return { logical, price };
  }

  chartToPoint(logical: number, price: number): { x: number; y: number } | null {
    if (!this.mainChart || !this.mainSeries) {
      return null;
    }
    const x = this.mainChart.timeScale().logicalToCoordinate(logical as Logical);
    const y = this.mainSeries.priceToCoordinate(price);
    if (x === null || y === null) {
      return null;
    }
    return { x, y };
  }

  updateBar(bar: ChartBar): void {
    if (!this.mainSeries || !this.volumeSeries) {
      return;
    }
    this.barIndexByTime.set(bar.time, bar);
    const idx = this.lastBars.findIndex((b) => b.time === bar.time);
    if (idx >= 0) {
      this.lastBars = [
        ...this.lastBars.slice(0, idx),
        bar,
        ...this.lastBars.slice(idx + 1),
      ];
    } else {
      this.lastBars = [...this.lastBars, bar];
    }

    if (this.chartStyle === 'bars') {
      (this.mainSeries as ISeriesApi<'Bar'>).update(toBarPoint(bar));
    } else if (
      this.chartStyle === 'line' ||
      this.chartStyle === 'line_markers' ||
      this.chartStyle === 'step_line'
    ) {
      (this.mainSeries as ISeriesApi<'Line'>).update(toSingleValuePoint(bar));
    } else if (this.chartStyle === 'area') {
      (this.mainSeries as ISeriesApi<'Area'>).update(toSingleValuePoint(bar));
    } else if (this.chartStyle === 'baseline') {
      (this.mainSeries as ISeriesApi<'Baseline'>).update(toSingleValuePoint(bar));
    } else if (this.chartStyle === 'heikin_ashi') {
      const ha = toHeikinAshi(this.lastBars);
      const last = ha[ha.length - 1];
      if (last) {
        (this.mainSeries as ISeriesApi<'Candlestick'>).update(toCandlePoint(last, false));
      }
    } else {
      (this.mainSeries as ISeriesApi<'Candlestick'>).update(
        toCandlePoint(bar, this.chartStyle === 'hollow_candles'),
      );
    }
    this.volumeSeries.update(toVolumePoint(bar));
  }

  scheduleTickUpdate(bar: ChartBar): void {
    this.pendingTickBar = bar;
    if (this.rafId !== null) {
      return;
    }
    if (typeof requestAnimationFrame === 'undefined') {
      const next = this.pendingTickBar;
      this.pendingTickBar = null;
      if (next) {
        this.updateBar(next);
      }
      return;
    }
    this.rafId = requestAnimationFrame(() => {
      this.rafId = null;
      const next = this.pendingTickBar;
      this.pendingTickBar = null;
      if (next) {
        this.updateBar(next);
      }
    });
  }

  setOverlays(overlays: readonly OverlaySeriesConfig[]): void {
    if (!this.mainChart) {
      return;
    }
    const activeIds = new Set(overlays.map((o) => o.id));
    for (const [id, series] of this.overlaySeries.entries()) {
      if (!activeIds.has(id)) {
        this.mainChart.removeSeries(series);
        this.overlaySeries.delete(id);
      }
    }

    for (const overlay of overlays) {
      let series = this.overlaySeries.get(overlay.id);
      const opts = {
        color: overlay.color,
        lineWidth: toLineWidth(overlay.lineWidth),
        lineStyle: toLineStyle(overlay.lineStyle),
        title: overlay.name,
      };
      if (!series) {
        series = this.mainChart.addSeries(LineSeries, opts);
        this.overlaySeries.set(overlay.id, series);
      } else {
        series.applyOptions(opts);
      }
      series.setData(
        overlay.data.map((pt) => ({ time: pt.time as UTCTimestamp, value: pt.value })),
      );
    }
  }

  setSubcharts(subcharts: readonly SubchartConfig[]): void {
    if (!this.mainChart) {
      return;
    }
    const activeIds = new Set(subcharts.map((s) => s.id));
    for (const [id, series] of this.subchartSeries.entries()) {
      if (!activeIds.has(id)) {
        this.mainChart.removeSeries(series);
        this.subchartSeries.delete(id);
      }
    }

    const paneByGroup = new Map<string, number>();
    let nextPane = 1;
    subcharts.forEach((sub) => {
      let pane = nextPane;
      if (sub.groupKey) {
        const existing = paneByGroup.get(sub.groupKey);
        if (existing !== undefined) {
          pane = existing;
        } else {
          nextPane += 1;
          paneByGroup.set(sub.groupKey, pane);
        }
      } else {
        nextPane += 1;
      }
      let series = this.subchartSeries.get(sub.id);
      const opts = {
        color: sub.color,
        lineWidth: toLineWidth(sub.lineWidth),
        lineStyle: toLineStyle(sub.lineStyle),
        title: sub.name,
      };
      if (!series) {
        series = this.mainChart!.addSeries(LineSeries, opts, pane);
        this.subchartSeries.set(sub.id, series);
      } else {
        series.applyOptions(opts);
      }
      series.setData(
        sub.data.map((pt) => ({ time: pt.time as UTCTimestamp, value: pt.value })),
      );
    });
  }

  setMarkers(markers: readonly TradeMarker[]): void {
    this.markersByTime.clear();
    const sorted = [...markers].sort((a, b) => a.time - b.time);
    for (const m of sorted) {
      const list = this.markersByTime.get(m.time) ?? [];
      list.push(m);
      this.markersByTime.set(m.time, list);
    }

    if (!this.markersPlugin) {
      return;
    }
    const chartMarkers: SeriesMarker<Time>[] = sorted.map((m) => ({
      time: m.time as UTCTimestamp,
      position: m.side === 'BUY' ? 'belowBar' : 'aboveBar',
      color:
        m.confidence !== undefined
          ? confidenceColor(m.confidence)
          : m.side === 'BUY'
            ? '#26a69a'
            : '#ef5350',
      shape: m.side === 'BUY' ? 'arrowUp' : 'arrowDown',
      text:
        m.label ??
        (m.confidence !== undefined
          ? `${m.side} ${(m.confidence * 100).toFixed(0)}%`
          : `${m.side} ${m.qty}@${m.price.toFixed(2)}`),
    }));
    this.lastChartMarkers = chartMarkers;
    this.markersPlugin.setMarkers(chartMarkers);
  }

  setEquityCurve(points: readonly EquityPoint[]): void {
    if (!this.equitySeries || !this.drawdownSeries) {
      return;
    }
    this.equitySeries.setData(
      points.map((p) => ({ time: p.time as UTCTimestamp, value: p.equity })),
    );
    this.drawdownSeries.setData(
      points.map((p) => ({ time: p.time as UTCTimestamp, value: p.drawdownPct })),
    );
  }

  setDisplayOptions(options: ChartDisplayOptions): void {
    this.displayOptions = { ...options };
    const gridColor = options.gridVisible
      ? 'rgba(42, 46, 57, 0.55)'
      : 'rgba(0, 0, 0, 0)';
    this.mainChart?.applyOptions({
      grid: {
        vertLines: { color: gridColor },
        horzLines: { color: gridColor },
      },
    });
    this.volumeSeries?.applyOptions({ visible: options.volumeVisible });
    if (this.mainSeries) {
      if (this.chartStyle === 'bars') {
        (this.mainSeries as ISeriesApi<'Bar'>).applyOptions({
          upColor: options.upColor,
          downColor: options.downColor,
        });
      } else if (
        this.chartStyle === 'candles' ||
        this.chartStyle === 'hollow_candles' ||
        this.chartStyle === 'heikin_ashi'
      ) {
        (this.mainSeries as ISeriesApi<'Candlestick'>).applyOptions({
          upColor: options.upColor,
          downColor: options.downColor,
          borderUpColor: options.upColor,
          borderDownColor: options.downColor,
          wickUpColor: options.upColor,
          wickDownColor: options.downColor,
        });
      }
    }
  }

  takeScreenshot(): string | null {
    const canvas = this.mainChart?.takeScreenshot(false, false);
    if (!canvas) {
      return null;
    }
    try {
      return canvas.toDataURL('image/png');
    } catch {
      return null;
    }
  }

  zoomIn(): void {
    this.zoomBy(0.8);
  }

  zoomOut(): void {
    this.zoomBy(1.25);
  }

  resetView(): void {
    const timeScale = this.mainChart?.timeScale();
    if (!timeScale) {
      return;
    }
    timeScale.fitContent();
    this.callbacks.onViewTransform?.();
  }

  panByPixels(dx: number): void {
    const timeScale = this.mainChart?.timeScale();
    if (!timeScale || dx === 0) {
      return;
    }
    const range = timeScale.getVisibleLogicalRange();
    const width = timeScale.width();
    if (!range || width <= 0) {
      return;
    }
    const shift = (dx * (range.to - range.from)) / width;
    timeScale.setVisibleLogicalRange({
      from: (range.from - shift) as Logical,
      to: (range.to - shift) as Logical,
    });
  }

  private zoomBy(factor: number): void {
    const timeScale = this.mainChart?.timeScale();
    if (!timeScale) {
      return;
    }
    const range = timeScale.getVisibleLogicalRange();
    if (!range) {
      return;
    }
    const from = range.from as unknown as number;
    const to = range.to as unknown as number;
    const mid = (from + to) / 2;
    const originalHalf = (to - from) / 2;
    const scaledHalf = Math.max(0.25, originalHalf * factor);
    const half = factor < 1 ? Math.min(originalHalf, scaledHalf) : scaledHalf;
    timeScale.setVisibleLogicalRange({
      from: (mid - half) as Logical,
      to: (mid + half) as Logical,
    });
    this.callbacks.onViewTransform?.();
  }

  destroy(): void {
    if (this.rafId !== null && typeof cancelAnimationFrame !== 'undefined') {
      cancelAnimationFrame(this.rafId);
      this.rafId = null;
    }
    this.pendingTickBar = null;
    this.resizeObserver?.disconnect();
    this.resizeObserver = null;
    this.overlaySeries.clear();
    this.subchartSeries.clear();
    this.barIndexByTime.clear();
    this.markersByTime.clear();
    this.markersPlugin = null;
    this.mainSeries = null;
    this.volumeSeries = null;
    this.equitySeries = null;
    this.drawdownSeries = null;
    this.lastBars = [];
    this.lastChartMarkers = [];
    this.mainChart?.remove();
    this.mainChart = null;
    this.equityChart?.remove();
    this.equityChart = null;
  }

  private mountEquityChart(container: HTMLElement): void {
    this.equityChart = createChart(container, {
      layout: {
        attributionLogo: false,
        background: { type: ColorType.Solid, color: '#131722' },
        textColor: '#787b86',
      },
      grid: {
        vertLines: { color: 'rgba(42, 46, 57, 0.45)' },
        horzLines: { color: 'rgba(42, 46, 57, 0.45)' },
      },
      localization: { timeFormatter: formatIstTick },
      timeScale: {
        timeVisible: true,
        borderColor: '#2a2e39',
        tickMarkFormatter: formatIstTick,
      },
      rightPriceScale: { borderColor: '#2a2e39' },
      width: Math.max(300, container.clientWidth),
      height: Math.max(130, container.clientHeight || 150),
    });

    this.equitySeries = this.equityChart.addSeries(AreaSeries, {
      lineColor: '#2962ff',
      topColor: 'rgba(41, 98, 255, 0.28)',
      bottomColor: 'rgba(41, 98, 255, 0.02)',
      lineWidth: 2,
      title: 'Equity',
    });

    this.drawdownSeries = this.equityChart.addSeries(AreaSeries, {
      lineColor: '#f59e0b',
      topColor: 'rgba(245, 158, 11, 0.2)',
      bottomColor: 'rgba(245, 158, 11, 0.0)',
      lineWidth: 1,
      priceScaleId: 'left',
      title: 'Drawdown %',
    });

    this.equityChart.timeScale().subscribeVisibleLogicalRangeChange((range) => {
      if (this.syncingRange || !range || !this.mainChart) {
        return;
      }
      this.syncingRange = true;
      this.mainChart.timeScale().setVisibleLogicalRange(range);
      this.syncingRange = false;
    });
  }

  private handleMainRangeChange(range: LogicalRange | null): void {
    this.callbacks.onViewTransform?.();
    if (!range || this.suppressRangeEvents) {
      return;
    }
    this.callbacks.onRangeChange?.({ from: range.from, to: range.to });
    if (this.syncingRange || !this.equityChart) {
      return;
    }
    this.syncingRange = true;
    this.equityChart.timeScale().setVisibleLogicalRange(range);
    this.syncingRange = false;
  }
}
