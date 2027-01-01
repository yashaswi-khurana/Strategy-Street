import { ChartBar } from './chart.models';
import { LightweightChartsAdapter } from './lightweight-charts.adapter';

function makeBars(count: number, startTime: number): ChartBar[] {
  return Array.from({ length: count }, (_, i) => {
    const close = 100 + i;
    return {
      time: startTime + i * 300,
      open: close - 0.5,
      high: close + 1,
      low: close - 1,
      close,
      volume: 10,
      isFilled: false,
    };
  });
}

function setUpAdapter() {
  const timeScale = {
    getVisibleRange: jasmine.createSpy('getVisibleRange'),
    getVisibleLogicalRange: jasmine.createSpy('getVisibleLogicalRange'),
    setVisibleRange: jasmine.createSpy('setVisibleRange'),
    setVisibleLogicalRange: jasmine.createSpy('setVisibleLogicalRange'),
    scrollPosition: jasmine.createSpy('scrollPosition').and.returnValue(0),
    width: jasmine.createSpy('width').and.returnValue(500),
  };
  const adapter = new LightweightChartsAdapter();
  Object.assign(adapter, {
    mainChart: { timeScale: () => timeScale },
    mainSeries: { setData: jasmine.createSpy('mainSeries.setData') },
    volumeSeries: { setData: jasmine.createSpy('volumeSeries.setData') },
  });
  return { adapter, timeScale };
}

describe('LightweightChartsAdapter pan', () => {
  it('shifts the visible logical range by the pixel drag delta', () => {
    const { adapter, timeScale } = setUpAdapter();
    timeScale.getVisibleLogicalRange.and.returnValue({ from: 10, to: 60 });

    adapter.panByPixels?.(100);

    expect(timeScale.setVisibleLogicalRange).toHaveBeenCalledWith({
      from: 0,
      to: 50,
    });
  });
});

describe('LightweightChartsAdapter viewport preservation', () => {
  it('does not touch the viewport on the first data load', () => {
    const { adapter, timeScale } = setUpAdapter();
    adapter.setData(makeBars(100, 1_000_000));

    expect(timeScale.setVisibleRange).not.toHaveBeenCalled();
    expect(timeScale.setVisibleLogicalRange).not.toHaveBeenCalled();
  });

  it('slides the same-width window to the new end when replay shortens the series', () => {
    const { adapter, timeScale } = setUpAdapter();
    const full = makeBars(100, 1_000_000);
    adapter.setData(full);

    timeScale.getVisibleRange.and.returnValue({
      from: full[80]!.time,
      to: full[99]!.time,
    });
    timeScale.getVisibleLogicalRange.and.returnValue({ from: 78, to: 101 });
    adapter.setData(full.slice(0, 50));

    expect(timeScale.setVisibleRange).not.toHaveBeenCalled();
    expect(timeScale.setVisibleLogicalRange).toHaveBeenCalledWith({
      from: 27,
      to: 50,
    });
  });

  it('shifts the viewport indexes when older bars are prepended', () => {
    const { adapter, timeScale } = setUpAdapter();
    const loaded = makeBars(100, 1_000_000);
    adapter.setData(loaded);

    timeScale.getVisibleLogicalRange.and.returnValue({ from: 38, to: 82 });
    adapter.setData([...makeBars(10, 1_000_000 - 10 * 300), ...loaded]);

    expect(timeScale.setVisibleRange).not.toHaveBeenCalled();
    expect(timeScale.setVisibleLogicalRange).toHaveBeenCalledWith({
      from: 48,
      to: 92,
    });
  });

  it('follows a growing series when the viewport was on the last bar', () => {
    const { adapter, timeScale } = setUpAdapter();
    const loaded = makeBars(100, 1_000_000);
    adapter.setData(loaded);

    timeScale.getVisibleRange.and.returnValue({
      from: loaded[78]!.time,
      to: loaded[99]!.time,
    });
    timeScale.getVisibleLogicalRange.and.returnValue({ from: 78, to: 101 });
    adapter.setData([...loaded, ...makeBars(1, 1_000_000 + 100 * 300)]);

    expect(timeScale.setVisibleRange).not.toHaveBeenCalled();
    expect(timeScale.setVisibleLogicalRange).toHaveBeenCalledWith({
      from: 78,
      to: 101,
    });
  });

  it('keeps the visible time range when new bars arrive while scrolled back', () => {
    const { adapter, timeScale } = setUpAdapter();
    const loaded = makeBars(100, 1_000_000);
    adapter.setData(loaded);

    const visible = { from: loaded[10]!.time, to: loaded[40]!.time };
    timeScale.getVisibleRange.and.returnValue(visible);
    timeScale.getVisibleLogicalRange.and.returnValue({ from: 10, to: 42 });
    timeScale.scrollPosition.and.returnValue(-57);
    adapter.setData([...loaded, ...makeBars(1, 1_000_000 + 100 * 300)]);

    expect(timeScale.setVisibleRange).toHaveBeenCalledWith(visible);
    expect(timeScale.setVisibleLogicalRange).not.toHaveBeenCalled();
  });

  it('keeps a viewport scrolled ahead of the series when new bars arrive', () => {
    const { adapter, timeScale } = setUpAdapter();
    const loaded = makeBars(100, 1_000_000);
    adapter.setData(loaded);

    timeScale.getVisibleRange.and.returnValue({
      from: loaded[80]!.time,
      to: loaded[99]!.time,
    });
    timeScale.getVisibleLogicalRange.and.returnValue({ from: 118, to: 141 });
    timeScale.scrollPosition.and.returnValue(20);
    adapter.setData([...loaded, ...makeBars(1, 1_000_000 + 100 * 300)]);

    expect(timeScale.setVisibleRange).not.toHaveBeenCalled();
    expect(timeScale.setVisibleLogicalRange).toHaveBeenCalledWith({
      from: 118,
      to: 141,
    });
  });
});
