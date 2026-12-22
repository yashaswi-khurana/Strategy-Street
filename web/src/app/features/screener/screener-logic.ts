export type SignalFilter = 'all' | 'buy' | 'sell' | 'hold';
export type UniverseMode = 'all' | 'symbols' | 'sector' | 'club' | 'holdings';

export interface ScreenerResultRow {
  symbol: string;
  signal: number;
  state: 'BUY' | 'SELL' | 'HOLD';
  price: number;
  bar_time: string;
  bars?: number;
}

export interface ScreenerErrorRow {
  symbol: string;
  error: string;
}

export interface ScreenerResponse {
  version_id: string;
  timeframe: string;
  generated_at: string;
  results?: ScreenerResultRow[];
  errors?: ScreenerErrorRow[];
  elapsed_ms?: number;
}

export interface StockInfo {
  id?: number;
  symbol: string;
  name?: string;
  sector?: string;
}

export interface RankedScreenerRow {
  result: ScreenerResultRow;
  filter: Exclude<SignalFilter, 'all'>;
  name: string;
  sector: string;
}

export interface SignalCounts {
  all: number;
  buy: number;
  sell: number;
  hold: number;
}

export function signalFilterOf(state: string): Exclude<SignalFilter, 'all'> {
  const normalized = state.trim().toUpperCase();
  if (normalized === 'BUY') return 'buy';
  if (normalized === 'SELL') return 'sell';
  return 'hold';
}

export function countBySignal(
  results: readonly ScreenerResultRow[],
): SignalCounts {
  const counts: SignalCounts = { all: results.length, buy: 0, sell: 0, hold: 0 };
  for (const row of results) {
    counts[signalFilterOf(row.state)] += 1;
  }
  return counts;
}

export function chunkSymbols(symbols: readonly string[], size: number): string[][] {
  const batch = Math.max(1, Math.floor(size));
  const out: string[][] = [];
  for (let i = 0; i < symbols.length; i += batch) {
    out.push(symbols.slice(i, i + batch));
  }
  return out;
}

export function parseSymbolsCsv(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(',')) {
    const symbol = part.trim().toUpperCase();
    if (!symbol || seen.has(symbol)) continue;
    seen.add(symbol);
    out.push(symbol);
  }
  return out;
}

export function resolveUniverse(
  mode: UniverseMode,
  stocks: readonly StockInfo[],
  symbolsCsv: string,
  sector: string,
  clubSymbols: readonly string[] = [],
  holdingsSymbols: readonly string[] = [],
): string[] {
  if (mode === 'symbols') return parseSymbolsCsv(symbolsCsv);
  if (mode === 'club') return parseSymbolsCsv(clubSymbols.join(','));
  if (mode === 'holdings') return parseSymbolsCsv(holdingsSymbols.join(','));
  if (mode === 'sector') {
    const seen = new Set<string>();
    const out: string[] = [];
    for (const stock of stocks) {
      if ((stock.sector ?? '') !== sector) continue;
      const symbol = stock.symbol.trim().toUpperCase();
      if (!symbol || seen.has(symbol)) continue;
      seen.add(symbol);
      out.push(symbol);
    }
    return out;
  }
  const seen = new Set<string>();
  const out: string[] = [];
  for (const stock of stocks) {
    const symbol = stock.symbol.trim().toUpperCase();
    if (!symbol || seen.has(symbol)) continue;
    seen.add(symbol);
    out.push(symbol);
  }
  return out;
}

function signalRank(state: string): number {
  const filter = signalFilterOf(state);
  if (filter === 'buy') return 0;
  if (filter === 'sell') return 1;
  return 2;
}

/**
 * Filter by signal/query and order the actionable rows first (BUY, SELL, HOLD).
 * Expected values are independent of input order.
 */
export function rankScreenerRows(
  results: readonly ScreenerResultRow[],
  filter: SignalFilter,
  query: string,
  stocks: readonly StockInfo[],
): RankedScreenerRow[] {
  const bySymbol = new Map(
    stocks.map((stock) => [stock.symbol.trim().toUpperCase(), stock]),
  );
  const needle = query.trim().toLowerCase();
  const rows: RankedScreenerRow[] = [];
  for (const result of results) {
    const signalFilter = signalFilterOf(result.state);
    if (filter !== 'all' && filter !== signalFilter) continue;
    const symbol = result.symbol.trim().toUpperCase();
    const stock = bySymbol.get(symbol);
    const name = stock?.name ?? '';
    const sector = stock?.sector ?? '';
    if (
      needle &&
      !symbol.toLowerCase().includes(needle) &&
      !name.toLowerCase().includes(needle)
    ) {
      continue;
    }
    rows.push({ result, filter: signalFilter, name, sector });
  }
  rows.sort(
    (a, b) =>
      signalRank(a.result.state) - signalRank(b.result.state) ||
      a.result.symbol.localeCompare(b.result.symbol),
  );
  return rows;
}
