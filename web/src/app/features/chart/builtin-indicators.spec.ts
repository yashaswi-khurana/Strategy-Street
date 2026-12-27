import { ChartBar } from './chart.models';
import {
  INDICATOR_CATALOG,
  computeBuiltinIndicators,
  defaultIndicatorParams,
  getIndicatorDefinition,
} from './builtin-indicators';

function makeBars(count = 120): ChartBar[] {
  const bars: ChartBar[] = [];
  const start = Math.floor(Date.UTC(2026, 0, 5, 3, 45, 0) / 1000);
  for (let i = 0; i < count; i += 1) {
    const close = 100 + i * 0.35 + Math.sin(i / 4) * 1.4;
    bars.push({
      time: start + i * 300,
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
      const allSeries = def.overlay ? out.overlays : out.subcharts;
      const prefix = instances.find((i) => i.type === def.id)!.id;
      const matching = allSeries.filter((s) => s.id.startsWith(`${prefix}::`));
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
