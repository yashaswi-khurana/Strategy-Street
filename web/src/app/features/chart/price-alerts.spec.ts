import {
  PRICE_ALERTS_STORAGE_KEY,
  createPriceAlert,
  evaluatePriceAlerts,
  loadPriceAlerts,
  savePriceAlerts,
} from './price-alerts';

describe('price alerts', () => {
  beforeEach(() => localStorage.clear());
  afterEach(() => localStorage.clear());

  it('creates and persists alerts', () => {
    const alert = createPriceAlert('tcs', 'above', 2500.5, 1000, 'a1');
    expect(alert.symbol).toBe('TCS');
    expect(alert.condition).toBe('above');
    savePriceAlerts([alert]);
    const raw = localStorage.getItem(PRICE_ALERTS_STORAGE_KEY);
    expect(raw).toContain('"price":2500.5');
    expect(loadPriceAlerts()).toEqual([alert]);
  });

  it('fires above/below alerts only on a crossing and only once', () => {
    const above = createPriceAlert('TCS', 'above', 100, 1, 'a1');
    const below = createPriceAlert('TCS', 'below', 90, 2, 'a2');
    const other = createPriceAlert('INFY', 'above', 100, 3, 'a3');

    const first = evaluatePriceAlerts([above, below, other], 'TCS', 99, 101, 1000);
    expect(first.triggered.map((a) => a.id)).toEqual(['a1']);
    expect(first.alerts.find((a) => a.id === 'a1')?.triggeredAt).toBe(1000);
    expect(first.alerts.find((a) => a.id === 'a2')?.triggeredAt).toBeUndefined();
    expect(first.alerts.find((a) => a.id === 'a3')?.triggeredAt).toBeUndefined();

    const second = evaluatePriceAlerts(first.alerts, 'TCS', 99, 101, 2000);
    expect(second.triggered.length).toBe(0);

    const third = evaluatePriceAlerts(second.alerts, 'TCS', 91, 89, 3000);
    expect(third.triggered.map((a) => a.id)).toEqual(['a2']);
  });

  it('does not fire when price moves away from the level', () => {
    const above = createPriceAlert('TCS', 'above', 100, 1, 'a1');
    const out = evaluatePriceAlerts([above], 'TCS', 99, 99.5, 1000);
    expect(out.triggered.length).toBe(0);
    expect(out.alerts[0]?.triggeredAt).toBeUndefined();
  });
});
