import { ChartBar } from './chart.models';
import { LightweightChartsAdapter } from './lightweight-charts.adapter';

describe('LightweightChartsAdapter Performance', () => {
  it('renders 20,000 bars in < 300ms and handles incremental live updates cleanly', () => {
    const container = document.createElement('div');
    container.style.width = '1200px';
    container.style.height = '440px';
    document.body.appendChild(container);

    const adapter = new LightweightChartsAdapter();
    adapter.mount(container, null, {});

    const bars: ChartBar[] = [];
    const startTs = 1_700_000_000;
    for (let i = 0; i < 20_000; i += 1) {
      const base = 1000 + (i % 50);
      bars.push({
        time: startTs + i * 60,
        open: base,
        high: base + 5,
        low: base - 5,
        close: base + 2,
        volume: 1000 + i,
        isFilled: false,
      });
    }

    const t0 = performance.now();
    adapter.setData(bars);
    const renderMs = performance.now() - t0;

    expect(renderMs).toBeLessThan(300);

    // 60 incremental 1/s-style updates via updateBar (no full setData)
    const t1 = performance.now();
    for (let s = 1; s <= 60; s += 1) {
      adapter.updateBar({
        time: startTs + (20_000 + s) * 60,
        open: 1020,
        high: 1025,
        low: 1018,
        close: 1022 + (s % 3),
        volume: 500,
        isFilled: false,
      });
    }
    const liveUpdateMs = performance.now() - t1;
    expect(liveUpdateMs).toBeLessThan(200);

    adapter.destroy();
    container.remove();
  });
});
