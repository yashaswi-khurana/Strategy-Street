import { TradeMarker, confidenceColor, markerTooltip } from './chart.models';

describe('chart confidence styling', () => {
  const marker: TradeMarker = {
    id: 'm1',
    time: 1,
    side: 'BUY',
    price: 100,
    qty: 10,
    confidence: 0.9,
    calibratedProbability: 0.82,
    expectedValue: 12.5,
    stopPrice: 95,
    stopDistancePct: 0.05,
    probabilityStopHit: 0.18,
    maxLossAmount: 500,
  };

  it('colors high confidence greener than low confidence', () => {
    const high = confidenceColor(0.9);
    const low = confidenceColor(0.1);
    expect(high).not.toEqual(low);
    expect(high).toMatch(/^rgb\(/);
    expect(confidenceColor(undefined)).toBe('#94a3b8');
  });

  it('explains probability, stop and max loss in the tooltip', () => {
    const text = markerTooltip(marker);
    expect(text).toContain('P(win) 82%');
    expect(text).toContain('stop 95.00');
    expect(text).toContain('P(stop) 18%');
    expect(text).toContain('max loss ₹500.00');
  });
});
