import { Injectable, signal } from '@angular/core';

export type PriceAlertCondition = 'above' | 'below';

export interface PriceAlert {
  id: string;
  symbol: string;
  condition: PriceAlertCondition;
  price: number;
  createdAt: number;
  triggeredAt?: number;
}

export const PRICE_ALERTS_STORAGE_KEY = 'ss_price_alerts_v1';

function isAlert(value: unknown): value is PriceAlert {
  if (typeof value !== 'object' || value === null) {
    return false;
  }
  const rec = value as Record<string, unknown>;
  return (
    typeof rec['id'] === 'string' &&
    typeof rec['symbol'] === 'string' &&
    (rec['condition'] === 'above' || rec['condition'] === 'below') &&
    typeof rec['price'] === 'number' &&
    Number.isFinite(rec['price']) &&
    rec['price'] > 0 &&
    typeof rec['createdAt'] === 'number' &&
    (rec['triggeredAt'] === undefined ||
      (typeof rec['triggeredAt'] === 'number' &&
        Number.isFinite(rec['triggeredAt'])))
  );
}

export function loadPriceAlerts(): PriceAlert[] {
  try {
    const raw = localStorage.getItem(PRICE_ALERTS_STORAGE_KEY);
    if (!raw) {
      return [];
    }
    const parsed = JSON.parse(raw) as unknown;
    return Array.isArray(parsed) ? parsed.filter(isAlert).slice(-200) : [];
  } catch {
    return [];
  }
}

export function savePriceAlerts(alerts: readonly PriceAlert[]): void {
  try {
    localStorage.setItem(
      PRICE_ALERTS_STORAGE_KEY,
      JSON.stringify(alerts.slice(-200)),
    );
  } catch {
    // Ignore quota or restricted storage contexts.
  }
}

export function createPriceAlert(
  symbol: string,
  condition: PriceAlertCondition,
  price: number,
  now = Date.now(),
  id = `alert-${now.toString(36)}-${Math.random().toString(36).slice(2, 8)}`,
): PriceAlert {
  return {
    id,
    symbol: symbol.trim().toUpperCase(),
    condition,
    price,
    createdAt: now,
  };
}

export function evaluatePriceAlerts(
  alerts: readonly PriceAlert[],
  symbol: string,
  previousPrice: number,
  currentPrice: number,
  now = Date.now(),
): { alerts: PriceAlert[]; triggered: PriceAlert[] } {
  const normalized = symbol.trim().toUpperCase();
  let changed = false;
  const triggered: PriceAlert[] = [];
  const next = alerts.map((alert) => {
    if (
      alert.triggeredAt !== undefined ||
      alert.symbol !== normalized ||
      !Number.isFinite(previousPrice) ||
      !Number.isFinite(currentPrice)
    ) {
      return alert;
    }
    const crossedAbove =
      alert.condition === 'above' &&
      previousPrice <= alert.price &&
      currentPrice > alert.price;
    const crossedBelow =
      alert.condition === 'below' &&
      previousPrice >= alert.price &&
      currentPrice < alert.price;
    if (!crossedAbove && !crossedBelow) {
      return alert;
    }
    changed = true;
    const fired: PriceAlert = { ...alert, triggeredAt: now };
    triggered.push(fired);
    return fired;
  });
  return { alerts: changed ? next : [...alerts], triggered };
}


@Injectable({ providedIn: 'root' })
export class PriceAlertStore {
  private readonly _alerts = signal<readonly PriceAlert[]>(loadPriceAlerts());

  readonly alerts = this._alerts.asReadonly();

  add(symbol: string, condition: PriceAlertCondition, price: number): PriceAlert {
    const alert = createPriceAlert(symbol, condition, price);
    const next = [...this._alerts(), alert];
    this._alerts.set(next);
    savePriceAlerts(next);
    return alert;
  }

  remove(id: string): void {
    const next = this._alerts().filter((alert) => alert.id !== id);
    this._alerts.set(next);
    savePriceAlerts(next);
  }

  evaluate(
    symbol: string,
    previousPrice: number,
    currentPrice: number,
  ): PriceAlert[] {
    const { alerts: next, triggered } = evaluatePriceAlerts(
      this._alerts(),
      symbol,
      previousPrice,
      currentPrice,
    );
    if (triggered.length > 0) {
      this._alerts.set(next);
      savePriceAlerts(next);
    }
    return triggered;
  }
}
