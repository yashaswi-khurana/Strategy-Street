import { TIMEFRAME_SECONDS, Timeframe } from '../../core/state/timeframe.store';
import { ChartBar, RawCandleInput } from './chart.models';

export interface MergeCandlesOptions {
  tf: Timeframe;
  allowBackfill?: boolean;
  fillGaps?: boolean;
  /** Optional max gap steps to forward-fill in a single jump (prevents multi-day overnight fills). */
  maxGapSteps?: number;
}

export interface MergeCandlesResult {
  bars: ChartBar[];
  updated: ChartBar[];
  appended: ChartBar[];
  ignoredCount: number;
}

const ORIGIN_2015_UTC_SEC = Date.UTC(2015, 0, 1, 3, 45, 0) / 1000; // 2015-01-01 09:15 IST
const IST_OFFSET_SEC = 5 * 3600 + 30 * 60;

/** Aligns a unix timestamp to the same bucket origin the backend aggregator uses. */
export function bucketTimeFor(epochSec: number, tf: Timeframe): number {
  if (tf === '1mo' || tf === '6mo' || tf === '1y') {
    const ist = new Date((epochSec + IST_OFFSET_SEC) * 1000);
    const year = ist.getUTCFullYear();
    const month =
      tf === '1mo'
        ? ist.getUTCMonth()
        : tf === '6mo'
          ? Math.floor(ist.getUTCMonth() / 6) * 6
          : 0;
    return Date.UTC(year, month, 1, 0, 0, 0) / 1000 - IST_OFFSET_SEC;
  }
  const step = TIMEFRAME_SECONDS[tf];
  const diff = epochSec - ORIGIN_2015_UTC_SEC;
  return epochSec - (((diff % step) + step) % step);
}

function toNum(v: number | string): number {
  return typeof v === 'number' ? v : Number.parseFloat(v);
}

export function normalizeCandle(input: RawCandleInput | ChartBar): ChartBar {
  if ('time' in input) {
    return { ...input };
  }
  const ms = Date.parse(input.bucket_time);
  const time = Number.isFinite(ms) ? Math.floor(ms / 1000) : 0;
  return {
    time,
    open: toNum(input.open),
    high: toNum(input.high),
    low: toNum(input.low),
    close: toNum(input.close),
    volume: input.volume,
    isFilled: Boolean(input.is_filled),
    isAdjusted: Boolean(input.is_adjusted),
  };
}

/**
 * Pure historical + live candle stitching function.
 * - Deduplicates by bucket timestamp (`time`).
 * - Updates the last bar in place when the same bucket arrives again.
 * - Appends newer buckets strictly in increasing order.
 * - Ignores stale bars older than the newest unless `allowBackfill` is true.
 * - Optionally forward-fills intra-session gaps with `isFilled: true` bars.
 */
export function mergeCandles(
  existing: readonly ChartBar[],
  incoming: ReadonlyArray<RawCandleInput | ChartBar>,
  options: MergeCandlesOptions,
): MergeCandlesResult {
  const stepSec = TIMEFRAME_SECONDS[options.tf];
  const allowBackfill = options.allowBackfill ?? false;
  const fillGaps = options.fillGaps ?? false;
  const maxGapSteps = options.maxGapSteps ?? 12;

  // Deduplicate incoming by time (last-write-wins) and sort ascending.
  const incomingByTime = new Map<number, ChartBar>();
  for (const raw of incoming) {
    const bar = normalizeCandle(raw);
    if (bar.time > 0 && Number.isFinite(bar.open) && Number.isFinite(bar.close)) {
      incomingByTime.set(bar.time, bar);
    }
  }
  const sortedIncoming = Array.from(incomingByTime.values()).sort(
    (a, b) => a.time - b.time,
  );

  if (allowBackfill) {
    const mergedMap = new Map<number, ChartBar>();
    for (const bar of existing) {
      mergedMap.set(bar.time, bar);
    }
    const updated: ChartBar[] = [];
    const appended: ChartBar[] = [];

    for (const bar of sortedIncoming) {
      if (mergedMap.has(bar.time)) {
        updated.push(bar);
      } else {
        appended.push(bar);
      }
      mergedMap.set(bar.time, bar);
    }

    const bars = Array.from(mergedMap.values()).sort((a, b) => a.time - b.time);
    return { bars, updated, appended, ignoredCount: 0 };
  }

  const bars: ChartBar[] = existing.map((b) => ({ ...b }));
  const updated: ChartBar[] = [];
  const appended: ChartBar[] = [];
  let ignoredCount = 0;

  for (const bar of sortedIncoming) {
    const last = bars[bars.length - 1];
    if (!last) {
      bars.push(bar);
      appended.push(bar);
      continue;
    }

    if (bar.time === last.time) {
      bars[bars.length - 1] = bar;
      updated.push(bar);
      continue;
    }

    if (bar.time < last.time) {
      ignoredCount += 1;
      continue;
    }

    // bar.time > last.time
    if (fillGaps && stepSec > 0) {
      const gapSteps = Math.floor((bar.time - last.time) / stepSec) - 1;
      if (gapSteps > 0 && gapSteps <= maxGapSteps) {
        for (let i = 1; i <= gapSteps; i += 1) {
          const filledTime = last.time + i * stepSec;
          const filledBar: ChartBar = {
            time: filledTime,
            open: last.close,
            high: last.close,
            low: last.close,
            close: last.close,
            volume: 0,
            isFilled: true,
            isAdjusted: last.isAdjusted,
          };
          bars.push(filledBar);
          appended.push(filledBar);
        }
      }
    }

    bars.push(bar);
    appended.push(bar);
  }

  return { bars, updated, appended, ignoredCount };
}
