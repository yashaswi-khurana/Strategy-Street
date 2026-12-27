import { Timeframe } from '../../core/state/timeframe.store';

export type ChartMode = 'live' | 'backtest' | 'paper';

export type ChartStyle =
  | 'candles'
  | 'hollow_candles'
  | 'bars'
  | 'line'
  | 'line_markers'
  | 'step_line'
  | 'area'
  | 'baseline'
  | 'heikin_ashi';

export const CHART_STYLES: ReadonlyArray<{ id: ChartStyle; label: string }> = [
  { id: 'bars', label: 'Bars' },
  { id: 'candles', label: 'Candles' },
  { id: 'hollow_candles', label: 'Hollow candles' },
  { id: 'line', label: 'Line' },
  { id: 'line_markers', label: 'Line with markers' },
  { id: 'step_line', label: 'Step line' },
  { id: 'area', label: 'Area' },
  { id: 'baseline', label: 'Baseline' },
  { id: 'heikin_ashi', label: 'Heikin Ashi' },
];

export type SeriesLineStyle = 'solid' | 'dashed' | 'dotted';

export interface SeriesStyleOverride {
  visible?: boolean;
  color?: string;
  lineWidth?: number;
  lineStyle?: SeriesLineStyle;
}

export interface IndicatorSeriesStyle {
  visible?: boolean;
  color?: string;
  lineWidth?: number;
}

export interface ChartDisplayOptions {
  gridVisible: boolean;
  volumeVisible: boolean;
  upColor: string;
  downColor: string;
}

export const DEFAULT_CHART_DISPLAY_OPTIONS: ChartDisplayOptions = {
  gridVisible: true,
  volumeVisible: true,
  upColor: '#26a69a',
  downColor: '#ef5350',
};

export interface BuiltinIndicatorInstance {
  id: string;
  type: string;
  params: Record<string, number>;
  visible?: boolean;
  seriesStyles?: Record<string, IndicatorSeriesStyle>;
}

export interface StrategyAttachment {
  id: string;
  strategyId: string;
  versionId: string;
  name: string;
  version?: number;
  hidden: boolean;
  /** Empty means visible on all timeframes. */
  visibleTimeframes: readonly Timeframe[];
  seriesStyles: Readonly<Record<string, SeriesStyleOverride>>;
  paramOverrides: Readonly<Record<string, string | number | boolean>>;
}

export interface ChartBar {
  time: number; // UTC epoch seconds
  open: number;
  high: number;
  low: number;
  close: number;
  volume: number;
  isFilled: boolean;
  isAdjusted?: boolean;
}

export interface RawCandleInput {
  bucket_time: string;
  open: number | string;
  high: number | string;
  low: number | string;
  close: number | string;
  volume: number;
  is_filled?: boolean;
  is_adjusted?: boolean;
}

export interface OverlayPoint {
  time: number;
  value: number;
}

export interface OverlaySeriesConfig {
  id: string;
  name: string;
  color: string;
  lineWidth?: number;
  lineStyle?: SeriesLineStyle;
  sourceVersionId?: string;
  data: readonly OverlayPoint[];
}

export interface SubchartConfig {
  id: string;
  name: string;
  color: string;
  lineWidth?: number;
  lineStyle?: SeriesLineStyle;
  sourceVersionId?: string;
  /** Series sharing a groupKey render in the same subchart pane. */
  groupKey?: string;
  data: readonly OverlayPoint[];
}

export interface TradeMarker {
  id: string;
  time: number;
  side: 'BUY' | 'SELL';
  price: number;
  qty: number;
  pnl?: number;
  label?: string;
  /** SS-053 calibrated confidence in [0, 1]; absent for legacy markers. */
  confidence?: number;
  calibratedProbability?: number;
  expectedValue?: number;
  stopPrice?: number;
  stopDistancePct?: number;
  probabilityStopHit?: number;
  maxLossAmount?: number;
}

export function confidenceColor(confidence: number | undefined): string {
  if (confidence === undefined || !Number.isFinite(confidence)) {
    return '#94a3b8';
  }
  const clamped = Math.min(1, Math.max(0, confidence));
  const red = Math.round(239 - clamped * 205);
  const green = Math.round(68 + clamped * 127);
  return `rgb(${red}, ${green}, 68)`;
}

export function markerTooltip(marker: TradeMarker): string {
  const parts = [
    marker.qty > 0
      ? `${marker.side} ${marker.qty}@${marker.price.toFixed(2)}`
      : marker.side,
  ];
  if (marker.pnl !== undefined) {
    parts.push(`PnL: ${marker.pnl.toFixed(2)}`);
  }
  if (marker.calibratedProbability !== undefined) {
    parts.push(`P(win) ${(marker.calibratedProbability * 100).toFixed(0)}%`);
  }
  if (marker.expectedValue !== undefined) {
    parts.push(`EV ${marker.expectedValue.toFixed(2)}`);
  }
  if (marker.stopPrice !== undefined) {
    parts.push(`stop ${marker.stopPrice.toFixed(2)}`);
  }
  if (marker.stopDistancePct !== undefined) {
    parts.push(`dist ${(marker.stopDistancePct * 100).toFixed(2)}%`);
  }
  if (marker.probabilityStopHit !== undefined) {
    parts.push(`P(stop) ${(marker.probabilityStopHit * 100).toFixed(0)}%`);
  }
  if (marker.maxLossAmount !== undefined) {
    parts.push(`max loss ₹${marker.maxLossAmount.toFixed(2)}`);
  }
  return parts.join(' · ');
}

export interface EquityPoint {
  time: number;
  equity: number;
  drawdownPct: number;
}

export interface BackfillStatus {
  barsFetched: number;
  barsExpected: number;
  status: string;
}

export interface StockSearchResult {
  symbol: string;
  name?: string;
  exchange?: string;
}

export interface BarHoverEvent {
  bar: ChartBar | null;
  markers: readonly TradeMarker[];
}

export interface RangeChangeEvent {
  from: number;
  to: number;
}

export interface MarkerClickEvent {
  marker: TradeMarker;
}

export interface ChartLoadParams {
  symbol: string;
  tf: Timeframe;
  from?: string;
  to?: string;
}

export interface StrategySummary {
  id: string;
  name: string;
  description: string;
  current_version: number;
  latest_version_id?: string;
}

/** A single simulated fill surfaced by the signal inspector. */
export interface StrategyDebugFill {
  type: 'entry' | 'exit';
  reason: string;
  side: string;
  qty: number;
  price: number;
  charges: number;
  /** "entry" for an entry leg; "round_trip" for an exit (both legs). */
  charges_scope?: string;
  gross_pnl?: number;
  net_pnl?: number;
  holding_bars?: number;
  stop_price?: number | null;
  take_profit_price?: number | null;
}

export interface StrategyDebugPosition {
  side: string;
  qty: number;
  entry_price: number;
  entry_time: string;
  stop_price: number | null;
  take_profit_price: number | null;
}

/** One bar of the strategy debugger: inputs, decision, state and fills. */
export interface StrategyDebugBar {
  time: number;
  open: number;
  high: number;
  low: number;
  close: number;
  volume: number;
  /** The strategy's own signal on this bar. */
  signal: number;
  /** The lagged signal the simulator executed on this bar. */
  exec_signal: number;
  indicators: Record<string, number | null>;
  position: StrategyDebugPosition | null;
  equity: number;
  events: StrategyDebugFill[];
  /** Why a signal did not produce an order on this bar. */
  notes: string[];
}

export interface StrategyDebug {
  config: {
    timeframe: string;
    initial_capital: number;
    signal_lag_bars: number;
    sizing_rule: string;
    segment: string;
    cost_config_version: string;
  };
  summary: { trades: number; net_pnl: number };
  bars: StrategyDebugBar[];
}
