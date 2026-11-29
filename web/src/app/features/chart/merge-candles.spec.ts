import { ChartBar, RawCandleInput } from './chart.models';
import { mergeCandles, normalizeCandle } from './merge-candles';

function makeBar(time: number, close = 100, isFilled = false): ChartBar {
  return {
    time,
    open: close - 1,
    high: close + 2,
    low: close - 2,
    close,
    volume: isFilled ? 0 : 1000,
    isFilled,
  };
}

describe('mergeCandles', () => {
  it('1. loads initial historical bars into empty series', () => {
    const res = mergeCandles([], [makeBar(1000, 10), makeBar(1300, 11)], { tf: '5m' });
    expect(res.bars.length).toBe(2);
    expect(res.appended.length).toBe(2);
    expect(res.updated.length).toBe(0);
    expect(res.ignoredCount).toBe(0);
  });

  it('2. deduplicates duplicate incoming buckets using last-write-wins', () => {
    const res = mergeCandles(
      [],
      [makeBar(1000, 10), makeBar(1000, 12), makeBar(1300, 15)],
      { tf: '5m' },
    );
    expect(res.bars.map((b) => b.time)).toEqual([1000, 1300]);
    expect(res.bars[0]?.close).toBe(12);
  });

  it('3. updates the last bar in place when same bucket arrives again', () => {
    const existing = [makeBar(1000, 10), makeBar(1300, 11)];
    const res = mergeCandles(existing, [makeBar(1300, 14)], { tf: '5m' });
    expect(res.bars.length).toBe(2);
    expect(res.bars[1]?.close).toBe(14);
    expect(res.updated.length).toBe(1);
    expect(res.appended.length).toBe(0);
  });

  it('4. appends newer buckets strictly in increasing order', () => {
    const existing = [makeBar(1000, 10)];
    const res = mergeCandles(existing, [makeBar(1300, 11), makeBar(1600, 12)], { tf: '5m' });
    expect(res.bars.map((b) => b.time)).toEqual([1000, 1300, 1600]);
    expect(res.appended.length).toBe(2);
  });

  it('5. ignores stale bars older than the newest when allowBackfill is false', () => {
    const existing = [makeBar(1000, 10), makeBar(1300, 11)];
    const res = mergeCandles(existing, [makeBar(700, 9), makeBar(1000, 99)], { tf: '5m' });
    expect(res.bars.map((b) => b.time)).toEqual([1000, 1300]);
    expect(res.bars[0]?.close).toBe(10);
    expect(res.ignoredCount).toBe(2);
  });

  it('6. sorts out-of-order incoming bars before stitching', () => {
    const existing = [makeBar(1000, 10)];
    const res = mergeCandles(existing, [makeBar(1600, 12), makeBar(1300, 11)], { tf: '5m' });
    expect(res.bars.map((b) => b.time)).toEqual([1000, 1300, 1600]);
  });

  it('7. forward-fills intra-session gaps when fillGaps is true', () => {
    const existing = [makeBar(300, 105)];
    const res = mergeCandles(existing, [makeBar(1200, 110)], {
      tf: '5m',
      fillGaps: true,
    });
    expect(res.bars.map((b) => b.time)).toEqual([300, 600, 900, 1200]);
    expect(res.bars[1]?.isFilled).toBeTrue();
    expect(res.bars[1]?.volume).toBe(0);
    expect(res.bars[1]?.close).toBe(105);
    expect(res.bars[2]?.isFilled).toBeTrue();
    expect(res.bars[3]?.isFilled).toBeFalse();
  });

  it('8. skips forward-fill across overnight session rollover exceeding maxGapSteps', () => {
    const existing = [makeBar(300, 105)];
    // 18 hours overnight gap (> 12 steps of 5m)
    const nextDay = 300 + 18 * 3600;
    const res = mergeCandles(existing, [makeBar(nextDay, 112)], {
      tf: '5m',
      fillGaps: true,
      maxGapSteps: 12,
    });
    expect(res.bars.map((b) => b.time)).toEqual([300, nextDay]);
  });

  it('9. merges historical backfill range without dropping live tail when allowBackfill is true', () => {
    const liveTail = [makeBar(1000, 10), makeBar(1300, 11), makeBar(1600, 12)];
    const backfill = [makeBar(400, 8), makeBar(700, 9)];
    const res = mergeCandles(liveTail, backfill, { tf: '5m', allowBackfill: true });
    expect(res.bars.map((b) => b.time)).toEqual([400, 700, 1000, 1300, 1600]);
    expect(res.appended.length).toBe(2);
  });

  it('10. updates overlapping bars during backfill merge', () => {
    const existing = [makeBar(1000, 10, true), makeBar(1300, 11)];
    const backfill = [makeBar(1000, 10.5, false)];
    const res = mergeCandles(existing, backfill, { tf: '5m', allowBackfill: true });
    expect(res.bars[0]?.isFilled).toBeFalse();
    expect(res.bars[0]?.close).toBe(10.5);
    expect(res.updated.length).toBe(1);
  });

  it('11. parses string OHLC values from REST/WS RawCandleInput', () => {
    const raw: RawCandleInput = {
      bucket_time: '2026-11-29T03:45:00Z',
      open: '3500.1250',
      high: '3512.5000',
      low: '3498.0000',
      close: '3510.2500',
      volume: 12450,
      is_filled: false,
      is_adjusted: true,
    };
    const bar = normalizeCandle(raw);
    expect(bar.open).toBeCloseTo(3500.125, 4);
    expect(bar.close).toBeCloseTo(3510.25, 4);
    expect(bar.isAdjusted).toBeTrue();
    expect(bar.isFilled).toBeFalse();
  });

  it('12. preserves is_filled flag from RawCandleInput', () => {
    const raw: RawCandleInput = {
      bucket_time: '2026-11-29T03:50:00Z',
      open: '3510.25',
      high: '3510.25',
      low: '3510.25',
      close: '3510.25',
      volume: 0,
      is_filled: true,
    };
    const res = mergeCandles([], [raw], { tf: '5m' });
    expect(res.bars[0]?.isFilled).toBeTrue();
  });

  it('13. filters invalid timestamps and NaN OHLC inputs safely', () => {
    const bad: RawCandleInput = {
      bucket_time: 'not-a-date',
      open: 'NaN',
      high: '100',
      low: '100',
      close: '100',
      volume: 0,
    };
    const res = mergeCandles([], [bad, makeBar(1000, 50)], { tf: '5m' });
    expect(res.bars.length).toBe(1);
    expect(res.bars[0]?.time).toBe(1000);
  });

  it('14. does not mutate the existing input array', () => {
    const existing = [makeBar(1000, 10)];
    const res = mergeCandles(existing, [makeBar(1000, 20), makeBar(1300, 30)], {
      tf: '5m',
    });
    expect(existing.length).toBe(1);
    expect(existing[0]?.close).toBe(10);
    expect(res.bars.length).toBe(2);
  });

  it('15. handles 1s timeframe step calculations accurately', () => {
    const existing = [makeBar(1000, 100)];
    const res = mergeCandles(existing, [makeBar(1003, 101)], {
      tf: '1s',
      fillGaps: true,
    });
    expect(res.bars.map((b) => b.time)).toEqual([1000, 1001, 1002, 1003]);
  });

  it('16. handles timeframe reset cleanly when existing is cleared', () => {
    const prev5m = [makeBar(300, 10), makeBar(600, 11)];
    expect(prev5m.length).toBe(2);
    const next15m = mergeCandles([], [makeBar(900, 20)], { tf: '15m' });
    expect(next15m.bars.length).toBe(1);
    expect(next15m.bars[0]?.time).toBe(900);
  });

  it('17. merges 20,000 bars with strictly increasing unique timestamps quickly', () => {
    const bars: ChartBar[] = [];
    for (let i = 0; i < 20_000; i += 1) {
      bars.push(makeBar(1_700_000_000 + i * 60, 100 + (i % 20)));
    }
    const t0 = performance.now();
    const res = mergeCandles([], bars, { tf: '1m' });
    const elapsed = performance.now() - t0;

    expect(res.bars.length).toBe(20_000);
    expect(elapsed).toBeLessThan(300);
  });
});
