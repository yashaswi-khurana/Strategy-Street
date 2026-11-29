import { Timeframe } from '../../core/state/timeframe.store';

export type ChartMode = 'live' | 'backtest' | 'paper';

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
  data: readonly OverlayPoint[];
}

export interface SubchartConfig {
  id: string;
  name: string;
  color: string;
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
