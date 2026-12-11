import {
  AreaSeries,
  CandlestickData,
  CandlestickSeries,
  ColorType,
  CrosshairMode,
  HistogramData,
  HistogramSeries,
  IChartApi,
  ISeriesApi,
  ISeriesMarkersPluginApi,
  LineSeries,
  Logical,
  LogicalRange,
  SeriesMarker,
  Time,
  UTCTimestamp,
  createChart,
  createSeriesMarkers,
} from 'lightweight-charts';

import {
  BarHoverEvent,
  ChartBar,
  EquityPoint,
  MarkerClickEvent,
  confidenceColor,
  OverlaySeriesConfig,
  RangeChangeEvent,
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

function toCandlePoint(bar: ChartBar): CandlestickData<UTCTimestamp> {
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
  return {
    time,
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
      ? 'rgba(100, 116, 139, 0.2)'
      : up
        ? 'rgba(34, 197, 94, 0.35)'
        : 'rgba(239, 68, 68, 0.35)',
  };
}

export class LightweightChartsAdapter implements ChartAdapter {
  private mainChart: IChartApi | null = null;
  private equityChart: IChartApi | null = null;

  private candleSeries: ISeriesApi<'Candlestick'> | null = null;
  private volumeSeries: ISeriesApi<'Histogram'> | null = null;
  private markersPlugin: ISeriesMarkersPluginApi<Time> | null = null;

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
        background: { type: ColorType.Solid, color: '#0f172a' },
        textColor: '#94a3b8',
      },
      grid: {
        vertLines: { color: 'rgba(40, 53, 77, 0.45)' },
        horzLines: { color: 'rgba(40, 53, 77, 0.45)' },
      },
      crosshair: { mode: CrosshairMode.Normal },
      localization: { timeFormatter: formatIstTick },
      timeScale: {
        timeVisible: true,
        secondsVisible: true,
        borderColor: '#28354d',
        tickMarkFormatter: formatIstTick,
      },
      rightPriceScale: { borderColor: '#28354d' },
      width: Math.max(300, mainContainer.clientWidth),
      height: mainContainer.clientHeight || 420,
    });

    this.candleSeries = this.mainChart.addSeries(CandlestickSeries, {
      upColor: '#22c55e',
      downColor: '#ef4444',
      borderUpColor: '#22c55e',
      borderDownColor: '#ef4444',
      wickUpColor: '#22c55e',
      wickDownColor: '#ef4444',
    });

    this.volumeSeries = this.mainChart.addSeries(HistogramSeries, {
      priceFormat: { type: 'volume' },
      priceScaleId: '',
    });
    this.volumeSeries.priceScale().applyOptions({
      scaleMargins: { top: 0.8, bottom: 0 },
    });

    this.markersPlugin = createSeriesMarkers(this.candleSeries, []);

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

  setData(bars: readonly ChartBar[]): void {
    if (!this.candleSeries || !this.volumeSeries) {
      return;
    }
    const prevRange =
      this.barIndexByTime.size > 0
        ? (this.mainChart?.timeScale().getVisibleRange() ?? null)
        : null;

    this.barIndexByTime.clear();
    for (const bar of bars) {
      this.barIndexByTime.set(bar.time, bar);
    }

    this.suppressRangeEvents = true;
    try {
      this.candleSeries.setData(bars.map(toCandlePoint));
      this.volumeSeries.setData(bars.map(toVolumePoint));
      if (prevRange && bars.length > 0 && this.mainChart) {
        try {
          this.mainChart.timeScale().setVisibleRange(prevRange);
        } catch {
          // Ignore if previous time range no longer overlaps the new dataset.
        }
      }
    } finally {
      this.suppressRangeEvents = false;
    }
    this.callbacks.onViewTransform?.();
  }

  pointToChart(x: number, y: number): { logical: number; price: number } | null {
    if (!this.mainChart || !this.candleSeries) {
      return null;
    }
    const logical = this.mainChart.timeScale().coordinateToLogical(x);
    const price = this.candleSeries.coordinateToPrice(y);
    if (logical === null || price === null) {
      return null;
    }
    return { logical, price };
  }

  chartToPoint(logical: number, price: number): { x: number; y: number } | null {
    if (!this.mainChart || !this.candleSeries) {
      return null;
    }
    const x = this.mainChart.timeScale().logicalToCoordinate(logical as Logical);
    const y = this.candleSeries.priceToCoordinate(price);
    if (x === null || y === null) {
      return null;
    }
    return { x, y };
  }

  updateBar(bar: ChartBar): void {
    if (!this.candleSeries || !this.volumeSeries) {
      return;
    }
    this.barIndexByTime.set(bar.time, bar);
    this.candleSeries.update(toCandlePoint(bar));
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
      if (!series) {
        series = this.mainChart.addSeries(LineSeries, {
          color: overlay.color,
          lineWidth: 2,
          title: overlay.name,
        });
        this.overlaySeries.set(overlay.id, series);
      } else {
        series.applyOptions({ color: overlay.color, title: overlay.name });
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

    subcharts.forEach((sub, idx) => {
      let series = this.subchartSeries.get(sub.id);
      if (!series) {
        series = this.mainChart!.addSeries(
          LineSeries,
          { color: sub.color, lineWidth: 2, title: sub.name },
          idx + 1,
        );
        this.subchartSeries.set(sub.id, series);
      } else {
        series.applyOptions({ color: sub.color, title: sub.name });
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
            ? '#22c55e'
            : '#ef4444',
      shape: m.side === 'BUY' ? 'arrowUp' : 'arrowDown',
      text:
        m.label ??
        (m.confidence !== undefined
          ? `${m.side} ${(m.confidence * 100).toFixed(0)}%`
          : `${m.side} ${m.qty}@${m.price.toFixed(2)}`),
    }));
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
    this.candleSeries = null;
    this.volumeSeries = null;
    this.equitySeries = null;
    this.drawdownSeries = null;
    this.mainChart?.remove();
    this.mainChart = null;
    this.equityChart?.remove();
    this.equityChart = null;
  }

  private mountEquityChart(container: HTMLElement): void {
    this.equityChart = createChart(container, {
      layout: {
        attributionLogo: false,
        background: { type: ColorType.Solid, color: '#0f172a' },
        textColor: '#94a3b8',
      },
      grid: {
        vertLines: { color: 'rgba(40, 53, 77, 0.35)' },
        horzLines: { color: 'rgba(40, 53, 77, 0.35)' },
      },
      localization: { timeFormatter: formatIstTick },
      timeScale: {
        timeVisible: true,
        borderColor: '#28354d',
        tickMarkFormatter: formatIstTick,
      },
      rightPriceScale: { borderColor: '#28354d' },
      width: Math.max(300, container.clientWidth),
      height: Math.max(130, container.clientHeight || 150),
    });

    this.equitySeries = this.equityChart.addSeries(AreaSeries, {
      lineColor: '#38bdf8',
      topColor: 'rgba(56, 189, 248, 0.3)',
      bottomColor: 'rgba(56, 189, 248, 0.02)',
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
