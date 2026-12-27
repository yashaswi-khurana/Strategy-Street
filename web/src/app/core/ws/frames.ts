export type ConnectionState = 'connecting' | 'live' | 'degraded' | 'offline';

export interface WsCandle {
  stock_id: number;
  bucket_time: string;
  open: string;
  high: string;
  low: string;
  close: string;
  volume: number;
}

export interface WsTradePayload {
  order_id: string;
  side: string;
  qty: number;
  price: number;
}

export interface WsPaperStatsPayload {
  deployment_id: string;
  equity: number;
  win_rate_pct: number;
  trades: number;
  day_pnl: number;
}

export interface WsBackfillPayload {
  bars_fetched: number;
  bars_expected: number;
  status?: string;
}

export interface WsBacktestProgressPayload {
  run_id: string;
  done: number;
  total: number;
  percent: number;
  current_symbol?: string;
  eta_seconds: number;
  status: string;
}

export interface WsErrorPayload {
  code: string;
  message: string;
}

interface BaseFrame {
  seq: number;
  ts: string;
}

export interface SnapshotFrame extends BaseFrame {
  type: 'SNAPSHOT';
  stock: string;
  tf: string;
  candles: WsCandle[];
}

export interface CandleFrame extends BaseFrame {
  type: 'CANDLE';
  stock: string;
  tf: string;
  candle: WsCandle;
}

export interface TickFrame extends BaseFrame {
  type: 'TICK';
  stock: string;
  ltp: number;
  volume?: number;
  oi?: number;
  buy_qty?: number;
  sell_qty?: number;
}

export interface IndicatorFrame extends BaseFrame {
  type: 'INDICATOR';
  stock: string;
  name: string;
  strategy_id?: string;
  value: Record<string, unknown>;
}

export interface TradeFrame extends BaseFrame {
  type: 'TRADE';
  stock: string;
  trade: WsTradePayload;
}

export interface PaperStatsFrame extends BaseFrame {
  type: 'PAPER_STATS';
  stock?: string;
  paper_stats: WsPaperStatsPayload;
}

export interface BackfillProgressFrame extends BaseFrame {
  type: 'BACKFILL_PROGRESS';
  stock: string;
  tf: string;
  backfill: WsBackfillPayload;
}

export interface BacktestProgressFrame extends BaseFrame {
  type: 'BACKTEST_PROGRESS';
  backtest_progress: WsBacktestProgressPayload;
}

export interface ErrorFrame extends BaseFrame {
  type: 'ERROR';
  error: WsErrorPayload;
}

export interface PongFrame extends BaseFrame {
  type: 'PONG';
}

export type Frame =
  | SnapshotFrame
  | CandleFrame
  | TickFrame
  | IndicatorFrame
  | TradeFrame
  | PaperStatsFrame
  | BackfillProgressFrame
  | BacktestProgressFrame
  | ErrorFrame
  | PongFrame;

export type FrameType = Frame['type'];

export type ClientMessage =
  | {
      type: 'SUBSCRIBE_VIEW';
      stock: string;
      tf: string;
      strategy_id?: string;
    }
  | {
      type: 'UNSUBSCRIBE_VIEW';
      stock: string;
    }
  | {
      type: 'PING';
    };

const KNOWN_FRAME_TYPES: ReadonlySet<string> = new Set<FrameType>([
  'SNAPSHOT',
  'CANDLE',
  'TICK',
  'INDICATOR',
  'TRADE',
  'PAPER_STATS',
  'BACKFILL_PROGRESS',
  'BACKTEST_PROGRESS',
  'ERROR',
  'PONG',
]);

export function parseFrame(raw: string): Frame | null {
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return null;
  }

  if (typeof parsed !== 'object' || parsed === null) {
    return null;
  }

  const record = parsed as Record<string, unknown>;
  const type = record['type'];
  const seq = record['seq'];
  const ts = record['ts'];

  if (
    typeof type !== 'string' ||
    !KNOWN_FRAME_TYPES.has(type) ||
    typeof seq !== 'number' ||
    !Number.isFinite(seq) ||
    typeof ts !== 'string'
  ) {
    return null;
  }

  return parsed as Frame;
}
