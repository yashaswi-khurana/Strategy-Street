import { ChartBar } from './chart.models';
import {
  INDICATOR_CATALOG,
  computeBuiltinIndicators,
  defaultIndicatorParams,
  getIndicatorDefinition,
} from './builtin-indicators';

const DAY1 = Math.floor(Date.UTC(2026, 0, 5, 3, 45, 0) / 1000); // 09:15 IST
const DAY2 = DAY1 + 86400;

function makeBars(count = 120): ChartBar[] {
  const bars: ChartBar[] = [];
  for (let i = 0; i < count; i += 1) {
    const close = 100 + i * 0.35 + Math.sin(i / 4) * 1.4;
    bars.push({
      // 75 five-minute bars per IST session, then jump to the next session.
      time: DAY1 + i * 300 + Math.floor(i / 75) * 86400,
      open: close - 0.2,
      high: close + 0.6,
      low: close - 0.7,
      close,
      volume: 1000 + (i % 20) * 50,
      isFilled: false,
    });
  }
  return bars;
}

function barAt(time: number, high: number, low: number, close: number): ChartBar {
  return { time, open: close, high, low, close, volume: 1000, isFilled: false };
}

function pointsOf(
  typeId: string,
  bars: ChartBar[],
  params: Record<string, number> = {},
): Record<string, Array<{ time: number; value: number }>> {
  const def = getIndicatorDefinition(typeId)!;
  const out = def.compute({ bars, params: { ...defaultIndicatorParams(def), ...params } });
  return Object.fromEntries(out.map((line) => [line.key, line.points]));
}

describe('builtin indicators', () => {
  const bars = makeBars();

  it('computes every catalog indicator with finite points where expected', () => {
    const instances = INDICATOR_CATALOG.map((def, idx) => ({
      id: `inst-${idx}`,
      type: def.id,
      params: defaultIndicatorParams(def),
      visible: true,
    }));
    const out = computeBuiltinIndicators(bars, instances);
    expect(Object.keys(out.byInstance).length).toBe(INDICATOR_CATALOG.length);
    expect(out.overlays.length).toBeGreaterThan(0);
    expect(out.subcharts.length).toBeGreaterThan(0);
    for (const def of INDICATOR_CATALOG) {
      const summary = Object.values(out.byInstance).find((s) =>
        s.series.length >= 1 && s.title.length > 0,
      );
      expect(summary).toBeTruthy();
      const prefix = instances.find((i) => i.type === def.id)!.id;
      const matching = [...out.overlays, ...out.subcharts].filter((s) =>
        s.id.startsWith(`${prefix}::`),
      );
      expect(matching.length).toBeGreaterThan(0);
      expect(matching.some((s) => s.data.length > 0)).toBeTrue();
    }
  });

  it('computes SMA and EMA values and keeps RSI bounded', () => {
    const sma = getIndicatorDefinition('sma')!;
    const smaOut = sma.compute({
      bars,
      params: { period: 5 },
    });
    const firstSmaPoint = smaOut[0]!.points[0]!;
    const barsIndex = bars.findIndex((b) => b.time === firstSmaPoint.time);
    const expected =
      bars.slice(barsIndex - 4, barsIndex + 1).reduce((sum, b) => sum + b.close, 0) / 5;
    expect(firstSmaPoint.value).toBeCloseTo(expected, 6);

    const rsi = getIndicatorDefinition('rsi')!;
    const rsiOut = rsi.compute({ bars, params: { period: 14 } });
    for (const point of rsiOut[0]!.points) {
      expect(point.value).toBeGreaterThanOrEqual(0);
      expect(point.value).toBeLessThanOrEqual(100);
    }
  });

  it('orders Bollinger bands, honours visibility, and ignores unknown ids', () => {
    const bb = getIndicatorDefinition('bollinger')!;
    const out = computeBuiltinIndicators(bars, [
      { id: 'bb1', type: 'bollinger', params: { period: 20, stdDev: 2 }, visible: true },
      { id: 'hidden', type: 'ema', params: { period: 9 }, visible: false },
      { id: 'bogus', type: 'not-real', params: {}, visible: true },
    ]);
    const basis = out.overlays.find((s) => s.id === 'bb1::basis')!;
    const upper = out.overlays.find((s) => s.id === 'bb1::upper')!;
    const lower = out.overlays.find((s) => s.id === 'bb1::lower')!;
    const last = basis.data.length - 1;
    expect(upper.data[last]!.value).toBeGreaterThan(basis.data[last]!.value);
    expect(basis.data[last]!.value).toBeGreaterThan(lower.data[last]!.value);
    expect(out.overlays.some((s) => s.id.startsWith('hidden::'))).toBeFalse();
    expect(out.overlays.some((s) => s.id.startsWith('bogus::'))).toBeFalse();
    expect(out.byInstance['hidden']).toBeTruthy();
    expect(out.byInstance['bogus']).toBeUndefined();
  });

  it('applies per-series color and line width overrides', () => {
    const out = computeBuiltinIndicators(bars, [
      {
        id: 'ema1',
        type: 'ema',
        params: { period: 20 },
        visible: true,
        seriesStyles: { ema: { color: '#ff00aa', lineWidth: 3 } },
      },
    ]);
    const overlay = out.overlays.find((o) => o.id === 'ema1::ema')!;
    expect(overlay.color).toBe('#ff00aa');
    expect(overlay.lineWidth).toBe(3);
    expect(out.byInstance['ema1']?.series[0]?.color).toBe('#ff00aa');
  });

  it('computes Bollinger squeeze bands and bandwidth threshold', () => {
    const def = getIndicatorDefinition('bollinger_squeeze')!;
    const out = computeBuiltinIndicators(bars, [
      {
        id: 'bbs1',
        type: 'bollinger_squeeze',
        params: { period: 20, stdDev: 2, squeezeLookback: 60, squeezePercentile: 0.25 },
        visible: true,
      },
    ]);
    const mid = out.overlays.find((s) => s.id === 'bbs1::bb_mid')!;
    const upper = out.overlays.find((s) => s.id === 'bbs1::bb_upper')!;
    const lower = out.overlays.find((s) => s.id === 'bbs1::bb_lower')!;
    const width = out.subcharts.find((s) => s.id === 'bbs1::bb_width')!;
    const threshold = out.subcharts.find((s) => s.id === 'bbs1::squeeze_threshold')!;
    expect(mid.data.length).toBeGreaterThan(0);
    expect(upper.data[upper.data.length - 1]!.value).toBeGreaterThan(
      mid.data[mid.data.length - 1]!.value,
    );
    expect(mid.data[mid.data.length - 1]!.value).toBeGreaterThan(
      lower.data[lower.data.length - 1]!.value,
    );
    expect(width.data.length).toBeGreaterThan(0);
    expect(threshold.data.length).toBeGreaterThan(0);
    const lastThreshold = threshold.data[threshold.data.length - 1]!.value;
    const lastWidth = width.data.find((p) => p.time === threshold.data[threshold.data.length - 1]!.time)!.value;
    expect(lastWidth).toBeGreaterThanOrEqual(lastThreshold);
    expect(def.overlay).toBeTrue();
  });

  it('maps previous-day S/R to the next session and projects the next day', () => {
    const dayBars = [
      barAt(DAY1, 110, 90, 100),
      barAt(DAY1 + 300, 108, 95, 99),
      barAt(DAY2, 105, 95, 100),
      barAt(DAY2 + 300, 102, 94, 98),
    ];
    const def = getIndicatorDefinition('prev_day_sr')!;
    expect(def.compute({ bars: [], params: {} }).length).toBe(5);
    const lines = Object.fromEntries(
      def.compute({ bars: dayBars, params: {} }).map((line) => [
        line.key,
        line,
      ]),
    );
    expect(lines['prev_day_high']!.points.map((p) => p.value)).toEqual([110, 110]);
    expect(lines['prev_day_low']!.points.map((p) => p.value)).toEqual([90, 90]);
    expect(lines['prev_day_high']!.points[0]!.time).toBe(DAY2);
    expect(lines['next_day_high']!.points).toEqual([
      { time: DAY2 + 300, value: 105 },
    ]);
    expect(lines['next_day_low']!.points).toEqual([
      { time: DAY2 + 300, value: 94 },
    ]);
    expect(lines['day_range_pct']!.overlay).toBeFalse();
    expect(lines['day_range_pct']!.points[0]!.value).toBeCloseTo(22.2222, 3);

    const out = computeBuiltinIndicators(dayBars, [
      { id: 'pdsr1', type: 'prev_day_sr', params: {}, visible: true },
    ]);
    expect(out.overlays.map((o) => o.id)).toContain('pdsr1::next_day_high');
    expect(out.subcharts.map((s) => s.id)).toContain('pdsr1::day_range_pct');
  });

  it('computes cumulative volume delta from close position in range', () => {
    const cvd = getIndicatorDefinition('cvd')!;
    const out = cvd.compute({
      bars: [
        { time: 1, open: 8, high: 10, low: 8, close: 10, volume: 1000, isFilled: false },
        { time: 2, open: 10, high: 10, low: 8, close: 8, volume: 500, isFilled: false },
        { time: 3, open: 9, high: 9, low: 9, close: 9, volume: 100, isFilled: false },
      ],
      params: {},
    });
    const values = out[0]!.points.map((p) => p.value);
    expect(values[0]).toBeCloseTo(1000, 6);
    expect(values[1]).toBeCloseTo(500, 6);
    expect(values[2]).toBeCloseTo(600, 6);
  });

  it('computes floor pivot points from the previous IST session', () => {
    const out = pointsOf('pivot_points', [
      barAt(DAY1, 110, 90, 100),
      barAt(DAY2, 105, 95, 100),
    ]);
    expect(out['p']!.length).toBe(1);
    expect(out['p']![0]!.time).toBe(DAY2);
    expect(out['p']![0]!.value).toBeCloseTo(100, 6);
    expect(out['r1']![0]!.value).toBeCloseTo(110, 6);
    expect(out['s1']![0]!.value).toBeCloseTo(90, 6);
    expect(out['r2']![0]!.value).toBeCloseTo(120, 6);
    expect(out['s2']![0]!.value).toBeCloseTo(80, 6);
    expect(out['r3']![0]!.value).toBeCloseTo(130, 6);
    expect(out['s3']![0]!.value).toBeCloseTo(70, 6);
  });

  it('projects Fibonacci retracements and extensions from the latest swing', () => {
    const upBars = [
      barAt(DAY1, 92, 90, 91),
      barAt(DAY1 + 300, 99, 95, 97),
      barAt(DAY1 + 600, 104, 96, 100),
      barAt(DAY1 + 900, 108, 100, 104),
      barAt(DAY1 + 1200, 110, 102, 108),
    ];
    const up = pointsOf('fibonacci', upBars, { lookback: 10 });
    const atLast = (points: Array<{ time: number; value: number }>) =>
      points.find((p) => p.time === DAY1 + 1200)!.value;
    expect(atLast(up['fib_0']!)).toBeCloseTo(110, 6);
    expect(atLast(up['fib_236']!)).toBeCloseTo(110 - 20 * 0.236, 6);
    expect(atLast(up['fib_5']!)).toBeCloseTo(100, 6);
    expect(atLast(up['fib_618']!)).toBeCloseTo(110 - 20 * 0.618, 6);
    expect(atLast(up['fib_1']!)).toBeCloseTo(90, 6);
    expect(atLast(up['fib_ext_1272']!)).toBeCloseTo(90 + 20 * 1.272, 6);
    expect(atLast(up['fib_ext_1618']!)).toBeCloseTo(90 + 20 * 1.618, 6);

    const downBars = [
      barAt(DAY1, 110, 108, 109),
      barAt(DAY1 + 300, 105, 101, 103),
      barAt(DAY1 + 600, 104, 96, 100),
      barAt(DAY1 + 900, 100, 92, 96),
      barAt(DAY1 + 1200, 98, 90, 92),
    ];
    const down = pointsOf('fibonacci', downBars, { lookback: 10 });
    const atDownLast = (points: Array<{ time: number; value: number }>) =>
      points.find((p) => p.time === DAY1 + 1200)!.value;
    expect(atDownLast(down['fib_0']!)).toBeCloseTo(90, 6);
    expect(atDownLast(down['fib_5']!)).toBeCloseTo(100, 6);
    expect(atDownLast(down['fib_1']!)).toBeCloseTo(110, 6);
    expect(atDownLast(down['fib_ext_1618']!)).toBeCloseTo(110 - 20 * 1.618, 6);
  });

  it('tracks prior session pools, swing levels and equal highs', () => {
    const bars = [
      barAt(DAY1, 110, 90, 100),
      barAt(DAY1 + 300, 10, 9, 9.5),
      barAt(DAY1 + 600, 12, 8, 11),
      barAt(DAY1 + 900, 11, 9, 10.5),
      barAt(DAY1 + 1200, 12.05, 8.1, 11),
      barAt(DAY1 + 1500, 11, 9, 10.5),
      barAt(DAY1 + 1800, 12.6, 9, 12.5),
    ];
    const stateBars = bars.slice(1);
    const out = pointsOf('market_structure', stateBars, {
      swingLength: 1,
      tolerance: 0.5,
    });
    const lastTime = DAY1 + 1800;
    expect(out['swing_high']!.find((p) => p.time === lastTime)?.value).toBeCloseTo(
      12.05,
      6,
    );
    expect(out['swing_low']!.find((p) => p.time === lastTime)?.value).toBeCloseTo(
      8.1,
      6,
    );
    // Equal highs confirmed on bar index 4 (time DAY1 + 1500), then broken.
    expect(
      out['equal_high']!.find((p) => p.time === DAY1 + 1200),
    ).toBeUndefined();
    expect(
      out['equal_high']!.find((p) => p.time === DAY1 + 1500)?.value,
    ).toBeCloseTo(12.05, 6);
    expect(out['equal_high']!.find((p) => p.time === lastTime)).toBeUndefined();

    const pool = pointsOf('market_structure', [bars[0]!, barAt(DAY2, 105, 95, 100)], {
      swingLength: 1,
    });
    expect(pool['pdh']![0]!.value).toBeCloseTo(110, 6);
    expect(pool['pdl']![0]!.value).toBeCloseTo(90, 6);
  });

  it('computes volume profile POC and value area levels per bar', () => {
    const bars = [
      barAt(DAY1, 105, 100, 102.5),
      barAt(DAY1 + 300, 107.5, 105, 106),
      barAt(DAY1 + 600, 110, 100, 105),
    ];
    bars[0]!.volume = 100;
    bars[1]!.volume = 400;
    bars[2]!.volume = 100;
    const at = (points: Array<{ time: number; value: number }>) =>
      points.find((p) => p.time === DAY1 + 600)!.value;

    const base = pointsOf('volume_profile', bars, {
      lookback: 3,
      rows: 4,
      valueArea: 0.7,
    });
    // Highest volume row is [105, 107.5) -> POC at its midpoint; 425/600
    // already covers 70% of volume so VAH = VAL = POC.
    expect(at(base['poc']!)).toBeCloseTo(106.25, 6);
    expect(at(base['vah']!)).toBeCloseTo(106.25, 6);
    expect(at(base['val']!)).toBeCloseTo(106.25, 6);

    const wide = pointsOf('volume_profile', bars, {
      lookback: 3,
      rows: 4,
      valueArea: 0.9,
    });
    expect(at(wide['poc']!)).toBeCloseTo(106.25, 6);
    expect(at(wide['val']!)).toBeCloseTo(101.25, 6);
  });

  it('hides individual indicator series from the chart but keeps them in the legend', () => {
    const out = computeBuiltinIndicators(bars, [
      {
        id: 'bb1',
        type: 'bollinger',
        params: { period: 20, stdDev: 2 },
        visible: true,
        seriesStyles: { upper: { visible: false } },
      },
    ]);
    expect(out.overlays.some((o) => o.id === 'bb1::upper')).toBeFalse();
    expect(out.overlays.some((o) => o.id === 'bb1::basis')).toBeTrue();
    const series = out.byInstance['bb1']!.series;
    expect(series.find((s) => s.key === 'upper')?.visible).toBeFalse();
    expect(series.find((s) => s.key === 'basis')?.visible).toBeTrue();
  });

  it('groups multi-line subcharts under the same pane key', () => {
    const macd = getIndicatorDefinition('macd')!;
    const out = computeBuiltinIndicators(bars, [
      {
        id: 'macd1',
        type: 'macd',
        params: defaultIndicatorParams(macd),
        visible: true,
      },
    ]);
    expect(out.subcharts.length).toBe(2);
    expect(out.subcharts[0]!.groupKey).toBe('macd1');
    expect(out.subcharts[1]!.groupKey).toBe('macd1');
  });
});
