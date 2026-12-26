import {
  ChartBar,
  OverlayPoint,
  OverlaySeriesConfig,
  SeriesLineStyle,
  SubchartConfig,
} from './chart.models';

export type IndicatorCategory = 'Trend' | 'Volatility' | 'Momentum' | 'Volume';

export interface IndicatorParamDef {
  key: string;
  label: string;
  default: number;
  min: number;
  max: number;
  step: number;
}

export interface IndicatorLineOutput {
  key: string;
  label: string;
  color: string;
  lineWidth?: number;
  lineStyle?: SeriesLineStyle;
  points: OverlayPoint[];
}

export interface IndicatorContext {
  bars: readonly ChartBar[];
  params: Record<string, number>;
}

export interface IndicatorDefinition {
  id: string;
  name: string;
  shortName: string;
  category: IndicatorCategory;
  overlay: boolean;
  description: string;
  params: readonly IndicatorParamDef[];
  compute(ctx: IndicatorContext): IndicatorLineOutput[];
}

export interface IndicatorLegendSeries {
  label: string;
  color: string;
}

export interface IndicatorInstanceSummary {
  title: string;
  overlay: boolean;
  series: IndicatorLegendSeries[];
}

export interface BuiltinIndicatorResult {
  overlays: OverlaySeriesConfig[];
  subcharts: SubchartConfig[];
  byInstance: Record<string, IndicatorInstanceSummary>;
}

const C_BLUE = '#2962ff';
const C_ORANGE = '#ff9800';
const C_TEAL = '#26a69a';
const C_RED = '#ef5350';
const C_PURPLE = '#ab47bc';
const C_CYAN = '#38bdf8';
const C_YELLOW = '#f0b90b';
const C_PINK = '#e91e63';
const C_STEEL = '#9aa4b2';

const IST_OFFSET_SEC = 5 * 3600 + 30 * 60;

function paramInt(
  ctx: IndicatorContext,
  key: string,
  fallback: number,
  min = 1,
  max = 1000,
): number {
  const raw = ctx.params[key];
  if (typeof raw !== 'number' || !Number.isFinite(raw)) {
    return fallback;
  }
  return Math.min(max, Math.max(min, Math.round(raw)));
}

function paramFloat(
  ctx: IndicatorContext,
  key: string,
  fallback: number,
  min = 0.01,
  max = 1000,
): number {
  const raw = ctx.params[key];
  if (typeof raw !== 'number' || !Number.isFinite(raw)) {
    return fallback;
  }
  return Math.min(max, Math.max(min, raw));
}

function emaSeries(values: readonly number[], period: number): number[] {
  const n = values.length;
  const out = new Array<number>(n).fill(Number.NaN);
  if (period < 1) {
    return out;
  }
  const alpha = 2 / (period + 1);
  let seedSum = 0;
  let seedCount = 0;
  let started = false;
  let prev = Number.NaN;
  for (let i = 0; i < n; i += 1) {
    const v = values[i]!;
    if (!Number.isFinite(v)) {
      continue;
    }
    if (!started) {
      seedSum += v;
      seedCount += 1;
      if (seedCount === period) {
        prev = seedSum / period;
        out[i] = prev;
        started = true;
      }
      continue;
    }
    prev = alpha * v + (1 - alpha) * prev;
    out[i] = prev;
  }
  return out;
}

function rmaSeries(values: readonly number[], period: number): number[] {
  const n = values.length;
  const out = new Array<number>(n).fill(Number.NaN);
  if (period < 1) {
    return out;
  }
  const alpha = 1 / period;
  let seedSum = 0;
  let seedCount = 0;
  let started = false;
  let prev = Number.NaN;
  for (let i = 0; i < n; i += 1) {
    const v = values[i]!;
    if (!Number.isFinite(v)) {
      continue;
    }
    if (!started) {
      seedSum += v;
      seedCount += 1;
      if (seedCount === period) {
        prev = seedSum / period;
        out[i] = prev;
        started = true;
      }
      continue;
    }
    prev = alpha * v + (1 - alpha) * prev;
    out[i] = prev;
  }
  return out;
}

function smaSeries(values: readonly number[], period: number): number[] {
  const n = values.length;
  const out = new Array<number>(n).fill(Number.NaN);
  if (period < 1) {
    return out;
  }
  let sum = 0;
  let count = 0;
  for (let i = 0; i < n; i += 1) {
    const v = values[i]!;
    if (Number.isFinite(v)) {
      sum += v;
      count += 1;
    }
    if (i >= period) {
      const old = values[i - period]!;
      if (Number.isFinite(old)) {
        sum -= old;
        count -= 1;
      }
    }
    if (count === period && i >= period - 1) {
      out[i] = sum / period;
    }
  }
  return out;
}

function flexibleSma(values: readonly number[], period: number): number[] {
  const n = values.length;
  const out = new Array<number>(n).fill(Number.NaN);
  if (period < 1) {
    return out;
  }
  for (let i = period - 1; i < n; i += 1) {
    let sum = 0;
    let ok = true;
    for (let j = i - period + 1; j <= i; j += 1) {
      const v = values[j]!;
      if (!Number.isFinite(v)) {
        ok = false;
        break;
      }
      sum += v;
    }
    if (ok) {
      out[i] = sum / period;
    }
  }
  return out;
}

function wmaSeries(values: readonly number[], period: number): number[] {
  const n = values.length;
  const out = new Array<number>(n).fill(Number.NaN);
  const denom = (period * (period + 1)) / 2;
  for (let i = period - 1; i < n; i += 1) {
    let sum = 0;
    for (let k = 0; k < period; k += 1) {
      sum += values[i - period + 1 + k]! * (k + 1);
    }
    out[i] = sum / denom;
  }
  return out;
}

function vwmaSeries(
  close: readonly number[],
  volume: readonly number[],
  period: number,
): number[] {
  const n = close.length;
  const out = new Array<number>(n).fill(Number.NaN);
  let sumPv = 0;
  let sumV = 0;
  for (let i = 0; i < n; i += 1) {
    const pv = close[i]! * volume[i]!;
    sumPv += pv;
    sumV += volume[i]!;
    if (i >= period) {
      sumPv -= close[i - period]! * volume[i - period]!;
      sumV -= volume[i - period]!;
    }
    if (i >= period - 1 && sumV > 0) {
      out[i] = sumPv / sumV;
    }
  }
  return out;
}

function rollingStdDev(
  values: readonly number[],
  period: number,
  means: readonly number[],
): number[] {
  const n = values.length;
  const out = new Array<number>(n).fill(Number.NaN);
  for (let i = period - 1; i < n; i += 1) {
    const mean = means[i];
    if (mean === undefined || !Number.isFinite(mean)) {
      continue;
    }
    let variance = 0;
    for (let j = i - period + 1; j <= i; j += 1) {
      const diff = values[j]! - mean;
      variance += diff * diff;
    }
    out[i] = Math.sqrt(variance / period);
  }
  return out;
}

function rollingHighest(values: readonly number[], period: number): number[] {
  const n = values.length;
  const out = new Array<number>(n).fill(Number.NaN);
  for (let i = period - 1; i < n; i += 1) {
    let hi = -Infinity;
    for (let j = i - period + 1; j <= i; j += 1) {
      const v = values[j]!;
      if (v > hi) {
        hi = v;
      }
    }
    out[i] = hi;
  }
  return out;
}

function rollingLowest(values: readonly number[], period: number): number[] {
  const n = values.length;
  const out = new Array<number>(n).fill(Number.NaN);
  for (let i = period - 1; i < n; i += 1) {
    let lo = Infinity;
    for (let j = i - period + 1; j <= i; j += 1) {
      const v = values[j]!;
      if (v < lo) {
        lo = v;
      }
    }
    out[i] = lo;
  }
  return out;
}

function trueRangeSeries(
  high: readonly number[],
  low: readonly number[],
  close: readonly number[],
): number[] {
  const n = close.length;
  const out = new Array<number>(n).fill(Number.NaN);
  for (let i = 0; i < n; i += 1) {
    const prev = i > 0 ? close[i - 1]! : close[i]!;
    out[i] = Math.max(
      high[i]! - low[i]!,
      Math.abs(high[i]! - prev),
      Math.abs(low[i]! - prev),
    );
  }
  return out;
}

function atrSeries(
  high: readonly number[],
  low: readonly number[],
  close: readonly number[],
  period: number,
): number[] {
  return rmaSeries(trueRangeSeries(high, low, close), period);
}

function rsiSeries(close: readonly number[], period: number): number[] {
  const n = close.length;
  const gains = new Array<number>(n).fill(Number.NaN);
  const losses = new Array<number>(n).fill(Number.NaN);
  for (let i = 1; i < n; i += 1) {
    const delta = close[i]! - close[i - 1]!;
    gains[i] = Math.max(0, delta);
    losses[i] = Math.max(0, -delta);
  }
  const avgGain = rmaSeries(gains, period);
  const avgLoss = rmaSeries(losses, period);
  const out = new Array<number>(n).fill(Number.NaN);
  for (let i = 0; i < n; i += 1) {
    const gain = avgGain[i]!;
    const loss = avgLoss[i]!;
    if (!Number.isFinite(gain) || !Number.isFinite(loss)) {
      continue;
    }
    if (loss === 0) {
      out[i] = gain === 0 ? 50 : 100;
    } else {
      out[i] = 100 - 100 / (1 + gain / loss);
    }
  }
  return out;
}

function adxSeries(
  high: readonly number[],
  low: readonly number[],
  close: readonly number[],
  period: number,
): number[] {
  const n = close.length;
  const tr = trueRangeSeries(high, low, close);
  const plusDm = new Array<number>(n).fill(0);
  const minusDm = new Array<number>(n).fill(0);
  for (let i = 1; i < n; i += 1) {
    const up = high[i]! - high[i - 1]!;
    const down = low[i - 1]! - low[i]!;
    plusDm[i] = up > down && up > 0 ? up : 0;
    minusDm[i] = down > up && down > 0 ? down : 0;
  }
  const smoothTr = rmaSeries(tr, period);
  const smoothPlus = rmaSeries(plusDm, period);
  const smoothMinus = rmaSeries(minusDm, period);
  const dx = new Array<number>(n).fill(Number.NaN);
  for (let i = 0; i < n; i += 1) {
    const st = smoothTr[i]!;
    if (!Number.isFinite(st) || st <= 0) {
      continue;
    }
    const plusDi = 100 * (smoothPlus[i]! / st);
    const minusDi = 100 * (smoothMinus[i]! / st);
    const denom = plusDi + minusDi;
    dx[i] = denom > 0 ? (100 * Math.abs(plusDi - minusDi)) / denom : 0;
  }
  return rmaSeries(dx, period);
}

function vwapSeries(bars: readonly ChartBar[]): number[] {
  const out = new Array<number>(bars.length).fill(Number.NaN);
  let currentDay = Number.NaN;
  let cumValue = 0;
  let cumVolume = 0;
  for (let i = 0; i < bars.length; i += 1) {
    const b = bars[i]!;
    const day = Math.floor((b.time + IST_OFFSET_SEC) / 86400);
    if (day !== currentDay) {
      currentDay = day;
      cumValue = 0;
      cumVolume = 0;
    }
    const typical = (b.high + b.low + b.close) / 3;
    const vol = Number.isFinite(b.volume) ? b.volume : 0;
    cumValue += typical * vol;
    cumVolume += vol;
    if (cumVolume > 0) {
      out[i] = cumValue / cumVolume;
    }
  }
  return out;
}

function toPoints(
  bars: readonly ChartBar[],
  values: readonly number[],
): OverlayPoint[] {
  const points: OverlayPoint[] = [];
  for (let i = 0; i < bars.length; i += 1) {
    const value = values[i];
    if (value !== undefined && Number.isFinite(value)) {
      points.push({ time: bars[i]!.time, value });
    }
  }
  return points;
}

function series(
  bars: readonly ChartBar[],
  key: string,
  label: string,
  color: string,
  values: readonly number[],
  lineWidth = 2,
  lineStyle?: SeriesLineStyle,
): IndicatorLineOutput {
  return {
    key,
    label,
    color,
    lineWidth,
    lineStyle,
    points: toPoints(bars, values),
  };
}

function closeSeries(bars: readonly ChartBar[]): number[] {
  return bars.map((b) => b.close);
}
function highSeries(bars: readonly ChartBar[]): number[] {
  return bars.map((b) => b.high);
}
function lowSeries(bars: readonly ChartBar[]): number[] {
  return bars.map((b) => b.low);
}
function volumeSeries(bars: readonly ChartBar[]): number[] {
  return bars.map((b) => b.volume);
}

const PERIOD_PARAM: IndicatorParamDef = {
  key: 'period',
  label: 'Length',
  default: 20,
  min: 1,
  max: 500,
  step: 1,
};

const INDICATOR_DEFINITIONS: readonly IndicatorDefinition[] = [
  {
    id: 'sma',
    name: 'Simple Moving Average',
    shortName: 'SMA',
    category: 'Trend',
    overlay: true,
    description: 'Arithmetic mean of the last N closes.',
    params: [PERIOD_PARAM],
    compute: ({ bars, params }) => {
      const len = paramInt({ bars, params }, 'period', 20);
      const values = smaSeries(closeSeries(bars), len);
      return [series(bars, 'sma', `SMA ${len}`, C_BLUE, values)];
    },
  },
  {
    id: 'ema',
    name: 'Exponential Moving Average',
    shortName: 'EMA',
    category: 'Trend',
    overlay: true,
    description: 'Recency-weighted moving average.',
    params: [PERIOD_PARAM],
    compute: ({ bars, params }) => {
      const len = paramInt({ bars, params }, 'period', 20);
      const values = emaSeries(closeSeries(bars), len);
      return [series(bars, 'ema', `EMA ${len}`, C_ORANGE, values)];
    },
  },
  {
    id: 'wma',
    name: 'Weighted Moving Average',
    shortName: 'WMA',
    category: 'Trend',
    overlay: true,
    description: 'Linearly weighted moving average.',
    params: [PERIOD_PARAM],
    compute: ({ bars, params }) => {
      const len = paramInt({ bars, params }, 'period', 20);
      const values = wmaSeries(closeSeries(bars), len);
      return [series(bars, 'wma', `WMA ${len}`, C_PURPLE, values)];
    },
  },
  {
    id: 'vwap',
    name: 'VWAP',
    shortName: 'VWAP',
    category: 'Volume',
    overlay: true,
    description: 'Session volume-weighted average price (IST sessions).',
    params: [],
    compute: ({ bars }) => [
      series(bars, 'vwap', 'VWAP', C_YELLOW, vwapSeries(bars), 2),
    ],
  },
  {
    id: 'bollinger',
    name: 'Bollinger Bands',
    shortName: 'BB',
    category: 'Volatility',
    overlay: true,
    description: 'SMA basis with upper/lower standard deviation bands.',
    params: [
      PERIOD_PARAM,
      { key: 'stdDev', label: 'Std Dev', default: 2, min: 0.1, max: 10, step: 0.1 },
    ],
    compute: ({ bars, params }) => {
      const ctx = { bars, params };
      const len = paramInt(ctx, 'period', 20);
      const mult = paramFloat(ctx, 'stdDev', 2);
      const closes = closeSeries(bars);
      const basis = smaSeries(closes, len);
      const dev = rollingStdDev(closes, len, basis);
      const upper = basis.map((v, i) =>
        Number.isFinite(v) && Number.isFinite(dev[i]!)
          ? v + mult * dev[i]!
          : Number.NaN,
      );
      const lower = basis.map((v, i) =>
        Number.isFinite(v) && Number.isFinite(dev[i]!)
          ? v - mult * dev[i]!
          : Number.NaN,
      );
      return [
        series(bars, 'basis', `BB Basis ${len}`, C_STEEL, basis, 1),
        series(bars, 'upper', `BB Upper ${mult}`, C_CYAN, upper, 1),
        series(bars, 'lower', `BB Lower ${mult}`, C_CYAN, lower, 1),
      ];
    },
  },
  {
    id: 'donchian',
    name: 'Donchian Channels',
    shortName: 'DC',
    category: 'Volatility',
    overlay: true,
    description: 'Highest high / lowest low channel over N bars.',
    params: [PERIOD_PARAM],
    compute: ({ bars, params }) => {
      const len = paramInt({ bars, params }, 'period', 20);
      const high = rollingHighest(highSeries(bars), len);
      const low = rollingLowest(lowSeries(bars), len);
      const mid = high.map((v, i) =>
        Number.isFinite(v) && Number.isFinite(low[i]!)
          ? (v + low[i]!) / 2
          : Number.NaN,
      );
      return [
        series(bars, 'upper', `DC Upper ${len}`, C_TEAL, high, 1),
        series(bars, 'mid', `DC Mid ${len}`, C_STEEL, mid, 1),
        series(bars, 'lower', `DC Lower ${len}`, C_TEAL, low, 1),
      ];
    },
  },
  {
    id: 'supertrend',
    name: 'Supertrend',
    shortName: 'Supertrend',
    category: 'Trend',
    overlay: true,
    description: 'ATR trailing stop that flips with trend direction.',
    params: [
      { key: 'period', label: 'ATR Length', default: 10, min: 1, max: 200, step: 1 },
      { key: 'multiplier', label: 'Factor', default: 3, min: 0.1, max: 20, step: 0.1 },
    ],
    compute: ({ bars, params }) => {
      const ctx = { bars, params };
      const period = paramInt(ctx, 'period', 10);
      const mult = paramFloat(ctx, 'multiplier', 3);
      const high = highSeries(bars);
      const low = lowSeries(bars);
      const close = closeSeries(bars);
      const atr = atrSeries(high, low, close, period);
      const n = bars.length;
      const line = new Array<number>(n).fill(Number.NaN);
      let trend = 1;
      let prevUp = Number.NaN;
      let prevDn = Number.NaN;
      for (let i = 0; i < n; i += 1) {
        const a = atr[i]!;
        if (!Number.isFinite(a)) {
          continue;
        }
        const src = (high[i]! + low[i]!) / 2;
        const rawUp = src - mult * a;
        const rawDn = src + mult * a;
        const prevClose = i > 0 ? close[i - 1]! : close[i]!;
        const up = Number.isFinite(prevUp) && prevClose > prevUp ? Math.max(rawUp, prevUp) : rawUp;
        const dn = Number.isFinite(prevDn) && prevClose < prevDn ? Math.min(rawDn, prevDn) : rawDn;
        if (Number.isFinite(prevUp) && Number.isFinite(prevDn)) {
          if (trend === 1 && close[i]! < up) {
            trend = -1;
          } else if (trend === -1 && close[i]! > dn) {
            trend = 1;
          }
        }
        line[i] = trend === 1 ? up : dn;
        prevUp = up;
        prevDn = dn;
      }
      return [series(bars, 'supertrend', `Supertrend ${period} ${mult}`, C_TEAL, line)];
    },
  },
  {
    id: 'vwma',
    name: 'Volume Weighted Moving Average',
    shortName: 'VWMA',
    category: 'Volume',
    overlay: true,
    description: 'Moving average weighted by traded volume.',
    params: [PERIOD_PARAM],
    compute: ({ bars, params }) => {
      const len = paramInt({ bars, params }, 'period', 20);
      const values = vwmaSeries(closeSeries(bars), volumeSeries(bars), len);
      return [series(bars, 'vwma', `VWMA ${len}`, C_CYAN, values)];
    },
  },
  {
    id: 'keltner',
    name: 'Keltner Channels',
    shortName: 'KC',
    category: 'Volatility',
    overlay: true,
    description: 'EMA basis with ATR-scaled upper and lower bands.',
    params: [
      { key: 'period', label: 'EMA Length', default: 20, min: 1, max: 500, step: 1 },
      { key: 'atrPeriod', label: 'ATR Length', default: 10, min: 1, max: 200, step: 1 },
      { key: 'multiplier', label: 'Multiplier', default: 2, min: 0.1, max: 20, step: 0.1 },
    ],
    compute: ({ bars, params }) => {
      const ctx = { bars, params };
      const len = paramInt(ctx, 'period', 20);
      const atrLen = paramInt(ctx, 'atrPeriod', 10);
      const mult = paramFloat(ctx, 'multiplier', 2);
      const basis = emaSeries(closeSeries(bars), len);
      const atr = atrSeries(
        highSeries(bars),
        lowSeries(bars),
        closeSeries(bars),
        atrLen,
      );
      const upper = basis.map((v, i) =>
        Number.isFinite(v) && Number.isFinite(atr[i]!)
          ? v + mult * atr[i]!
          : Number.NaN,
      );
      const lower = basis.map((v, i) =>
        Number.isFinite(v) && Number.isFinite(atr[i]!)
          ? v - mult * atr[i]!
          : Number.NaN,
      );
      return [
        series(bars, 'basis', `KC Basis ${len}`, C_STEEL, basis, 1),
        series(bars, 'upper', `KC Upper ${mult}`, C_CYAN, upper, 1),
        series(bars, 'lower', `KC Lower ${mult}`, C_CYAN, lower, 1),
      ];
    },
  },
  {
    id: 'awesome',
    name: 'Awesome Oscillator',
    shortName: 'AO',
    category: 'Momentum',
    overlay: false,
    description: 'Difference between 5 and 34 period midpoint SMAs.',
    params: [],
    compute: ({ bars }) => {
      const mid = bars.map((b) => (b.high + b.low) / 2);
      const fast = smaSeries(mid, 5);
      const slow = smaSeries(mid, 34);
      const values = fast.map((v, i) =>
        Number.isFinite(v) && Number.isFinite(slow[i]!)
          ? v - slow[i]!
          : Number.NaN,
      );
      return [series(bars, 'ao', 'AO 5 34', C_TEAL, values)];
    },
  },
  {
    id: 'mfi',
    name: 'Money Flow Index',
    shortName: 'MFI',
    category: 'Volume',
    overlay: false,
    description: 'Volume-weighted RSI using typical price.',
    params: [{ key: 'period', label: 'Length', default: 14, min: 1, max: 200, step: 1 }],
    compute: ({ bars, params }) => {
      const len = paramInt({ bars, params }, 'period', 14);
      const n = bars.length;
      const positive = new Array<number>(n).fill(0);
      const negative = new Array<number>(n).fill(0);
      const out = new Array<number>(n).fill(Number.NaN);
      let prevTp = Number.NaN;
      for (let i = 0; i < n; i += 1) {
        const b = bars[i]!;
        const tp = (b.high + b.low + b.close) / 3;
        const flow = tp * b.volume;
        if (Number.isFinite(prevTp)) {
          if (tp > prevTp) {
            positive[i] = flow;
          } else if (tp < prevTp) {
            negative[i] = flow;
          }
        }
        prevTp = tp;
        if (i >= len) {
          const posSum = positive
            .slice(i - len + 1, i + 1)
            .reduce((a, c) => a + c, 0);
          const negSum = negative
            .slice(i - len + 1, i + 1)
            .reduce((a, c) => a + c, 0);
          out[i] =
            negSum === 0 ? (posSum === 0 ? 50 : 100) : 100 - 100 / (1 + posSum / negSum);
        }
      }
      return [series(bars, 'mfi', `MFI ${len}`, C_PURPLE, out)];
    },
  },
  {
    id: 'rsi',
    name: 'Relative Strength Index',
    shortName: 'RSI',
    category: 'Momentum',
    overlay: false,
    description: '0-100 momentum oscillator (Wilder smoothing).',
    params: [{ key: 'period', label: 'Length', default: 14, min: 1, max: 200, step: 1 }],
    compute: ({ bars, params }) => {
      const len = paramInt({ bars, params }, 'period', 14);
      return [series(bars, 'rsi', `RSI ${len}`, C_PURPLE, rsiSeries(closeSeries(bars), len))];
    },
  },
  {
    id: 'macd',
    name: 'MACD',
    shortName: 'MACD',
    category: 'Momentum',
    overlay: false,
    description: 'Moving average convergence/divergence and signal line.',
    params: [
      { key: 'fast', label: 'Fast Length', default: 12, min: 1, max: 200, step: 1 },
      { key: 'slow', label: 'Slow Length', default: 26, min: 2, max: 400, step: 1 },
      { key: 'signal', label: 'Signal Smoothing', default: 9, min: 1, max: 200, step: 1 },
    ],
    compute: ({ bars, params }) => {
      const ctx = { bars, params };
      const fast = paramInt(ctx, 'fast', 12);
      const slow = Math.max(fast + 1, paramInt(ctx, 'slow', 26, fast + 1, 400));
      const signalLen = paramInt(ctx, 'signal', 9);
      const closes = closeSeries(bars);
      const fastEma = emaSeries(closes, fast);
      const slowEma = emaSeries(closes, slow);
      const macd = fastEma.map((v, i) =>
        Number.isFinite(v) && Number.isFinite(slowEma[i]!)
          ? v - slowEma[i]!
          : Number.NaN,
      );
      const signal = emaSeries(macd, signalLen);
      return [
        series(bars, 'macd', `MACD ${fast} ${slow} ${signalLen}`, C_BLUE, macd),
        series(bars, 'signal', `MACD Signal ${signalLen}`, C_ORANGE, signal),
      ];
    },
  },
  {
    id: 'stochastic',
    name: 'Stochastic',
    shortName: 'Stoch',
    category: 'Momentum',
    overlay: false,
    description: 'Close location within the recent high-low range.',
    params: [
      { key: 'kPeriod', label: '%K Length', default: 14, min: 1, max: 200, step: 1 },
      { key: 'dPeriod', label: '%D Length', default: 3, min: 1, max: 100, step: 1 },
      { key: 'smooth', label: 'Smooth', default: 3, min: 1, max: 100, step: 1 },
    ],
    compute: ({ bars, params }) => {
      const ctx = { bars, params };
      const kPeriod = paramInt(ctx, 'kPeriod', 14);
      const dPeriod = paramInt(ctx, 'dPeriod', 3);
      const smooth = paramInt(ctx, 'smooth', 3);
      const high = highSeries(bars);
      const low = lowSeries(bars);
      const close = closeSeries(bars);
      const hh = rollingHighest(high, kPeriod);
      const ll = rollingLowest(low, kPeriod);
      const rawK = close.map((c, i) => {
        const hi = hh[i]!;
        const lo = ll[i]!;
        if (!Number.isFinite(hi) || !Number.isFinite(lo)) {
          return Number.NaN;
        }
        return hi === lo ? 50 : ((c - lo) / (hi - lo)) * 100;
      });
      const k = flexibleSma(rawK, smooth);
      const d = flexibleSma(k, dPeriod);
      return [
        series(bars, 'k', `Stoch %K ${kPeriod} ${smooth}`, C_BLUE, k),
        series(bars, 'd', `Stoch %D ${dPeriod}`, C_ORANGE, d),
      ];
    },
  },
  {
    id: 'cci',
    name: 'Commodity Channel Index',
    shortName: 'CCI',
    category: 'Momentum',
    overlay: false,
    description: 'Deviation of typical price from its moving average.',
    params: [{ key: 'period', label: 'Length', default: 20, min: 1, max: 200, step: 1 }],
    compute: ({ bars, params }) => {
      const len = paramInt({ bars, params }, 'period', 20);
      const typical = bars.map((b) => (b.high + b.low + b.close) / 3);
      const mean = smaSeries(typical, len);
      const cci = new Array<number>(bars.length).fill(Number.NaN);
      for (let i = len - 1; i < bars.length; i += 1) {
        const m = mean[i]!;
        if (!Number.isFinite(m)) {
          continue;
        }
        let devSum = 0;
        for (let j = i - len + 1; j <= i; j += 1) {
          devSum += Math.abs(typical[j]! - m);
        }
        const meanDev = devSum / len;
        cci[i] = meanDev > 0 ? (typical[i]! - m) / (0.015 * meanDev) : 0;
      }
      return [series(bars, 'cci', `CCI ${len}`, C_ORANGE, cci)];
    },
  },
  {
    id: 'williams_r',
    name: 'Williams %R',
    shortName: 'W%R',
    category: 'Momentum',
    overlay: false,
    description: 'Where close sits within the highest-high / lowest-low range.',
    params: [{ key: 'period', label: 'Length', default: 14, min: 1, max: 200, step: 1 }],
    compute: ({ bars, params }) => {
      const len = paramInt({ bars, params }, 'period', 14);
      const hh = rollingHighest(highSeries(bars), len);
      const ll = rollingLowest(lowSeries(bars), len);
      const values = bars.map((b, i) => {
        const hi = hh[i]!;
        const lo = ll[i]!;
        if (!Number.isFinite(hi) || !Number.isFinite(lo) || hi === lo) {
          return Number.isNaN(hi) ? Number.NaN : -50;
        }
        return ((hi - b.close) / (hi - lo)) * -100;
      });
      return [series(bars, 'wr', `W%R ${len}`, C_PURPLE, values)];
    },
  },
  {
    id: 'roc',
    name: 'Rate of Change',
    shortName: 'ROC',
    category: 'Momentum',
    overlay: false,
    description: 'Percent change in close versus N bars ago.',
    params: [
      { key: 'period', label: 'Length', default: 12, min: 1, max: 500, step: 1 },
    ],
    compute: ({ bars, params }) => {
      const len = paramInt({ bars, params }, 'period', 12);
      const close = closeSeries(bars);
      const values = close.map((c, i) => {
        if (i < len) {
          return Number.NaN;
        }
        const prev = close[i - len]!;
        return prev !== 0 ? ((c - prev) / prev) * 100 : Number.NaN;
      });
      return [series(bars, 'roc', `ROC ${len}`, C_CYAN, values)];
    },
  },
  {
    id: 'atr',
    name: 'Average True Range',
    shortName: 'ATR',
    category: 'Volatility',
    overlay: false,
    description: 'Wilder-smoothed true range volatility measure.',
    params: [{ key: 'period', label: 'Length', default: 14, min: 1, max: 200, step: 1 }],
    compute: ({ bars, params }) => {
      const len = paramInt({ bars, params }, 'period', 14);
      const values = atrSeries(highSeries(bars), lowSeries(bars), closeSeries(bars), len);
      return [series(bars, 'atr', `ATR ${len}`, C_YELLOW, values)];
    },
  },
  {
    id: 'adx',
    name: 'Average Directional Index',
    shortName: 'ADX',
    category: 'Trend',
    overlay: false,
    description: 'Trend strength from smoothed directional movement.',
    params: [{ key: 'period', label: 'Length', default: 14, min: 1, max: 200, step: 1 }],
    compute: ({ bars, params }) => {
      const len = paramInt({ bars, params }, 'period', 14);
      const values = adxSeries(highSeries(bars), lowSeries(bars), closeSeries(bars), len);
      return [series(bars, 'adx', `ADX ${len}`, C_PINK, values)];
    },
  },
  {
    id: 'obv',
    name: 'On Balance Volume',
    shortName: 'OBV',
    category: 'Volume',
    overlay: false,
    description: 'Cumulative volume adjusted by close direction.',
    params: [],
    compute: ({ bars }) => {
      const values = new Array<number>(bars.length).fill(Number.NaN);
      let obv = 0;
      for (let i = 0; i < bars.length; i += 1) {
        const b = bars[i]!;
        if (i > 0) {
          const prev = bars[i - 1]!.close;
          if (b.close > prev) {
            obv += b.volume;
          } else if (b.close < prev) {
            obv -= b.volume;
          }
        }
        values[i] = obv;
      }
      return [series(bars, 'obv', 'OBV', C_TEAL, values)];
    },
  },
];

export const INDICATOR_CATALOG: readonly IndicatorDefinition[] = INDICATOR_DEFINITIONS;

export function getIndicatorDefinition(
  typeId: string,
): IndicatorDefinition | undefined {
  return INDICATOR_DEFINITIONS.find((d) => d.id === typeId);
}

export function defaultIndicatorParams(
  def: IndicatorDefinition,
): Record<string, number> {
  const out: Record<string, number> = {};
  for (const p of def.params) {
    out[p.key] = p.default;
  }
  return out;
}

export function indicatorParamSummary(
  def: IndicatorDefinition,
  params: Record<string, number>,
): string {
  if (def.params.length === 0) {
    return '';
  }
  const parts = def.params.map((p) => {
    const raw = params[p.key];
    const value = typeof raw === 'number' && Number.isFinite(raw) ? raw : p.default;
    return `${p.label} ${value}`;
  });
  return parts.join(' · ');
}

export function computeBuiltinIndicators(
  bars: readonly ChartBar[],
  instances: readonly {
    id: string;
    type: string;
    params: Record<string, number>;
    visible?: boolean;
    seriesStyles?: Record<string, { color?: string; lineWidth?: number }>;
  }[],
): BuiltinIndicatorResult {
  const overlays: OverlaySeriesConfig[] = [];
  const subcharts: SubchartConfig[] = [];
  const byInstance: Record<string, IndicatorInstanceSummary> = {};

  for (const instance of instances) {
    const def = getIndicatorDefinition(instance.type);
    if (!def) {
      continue;
    }
    const params = { ...defaultIndicatorParams(def), ...instance.params };
    const lines = def.compute({ bars, params });
    const styles = instance.seriesStyles ?? {};
    byInstance[instance.id] = {
      title: lines[0]?.label ?? def.shortName,
      overlay: def.overlay,
      series: lines.map((l) => ({
        label: l.label,
        color: styles[l.key]?.color ?? l.color,
      })),
    };
    if (instance.visible === false) {
      continue;
    }
    for (const line of lines) {
      const id = `${instance.id}::${line.key}`;
      const color = styles[line.key]?.color ?? line.color;
      const lineWidth = styles[line.key]?.lineWidth ?? line.lineWidth ?? 2;
      if (def.overlay) {
        overlays.push({
          id,
          name: line.label,
          color,
          lineWidth,
          lineStyle: line.lineStyle ?? 'solid',
          data: line.points,
        });
      } else {
        subcharts.push({
          id,
          name: line.label,
          color,
          lineWidth,
          lineStyle: line.lineStyle ?? 'solid',
          groupKey: instance.id,
          data: line.points,
        });
      }
    }
  }
  return { overlays, subcharts, byInstance };
}
