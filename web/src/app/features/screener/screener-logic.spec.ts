import {
  ScreenerResultRow,
  chunkSymbols,
  countBySignal,
  parseSymbolsCsv,
  rankScreenerRows,
  resolveUniverse,
  signalFilterOf,
} from './screener-logic';

const STOCKS = [
  { symbol: 'TCS', name: 'Tata Consultancy', sector: 'IT' },
  { symbol: 'INFY', name: 'Infosys', sector: 'IT' },
  { symbol: 'RELIANCE', name: 'Reliance Industries', sector: 'Energy' },
];

const RESULTS: ScreenerResultRow[] = [
  { symbol: 'WIPRO', signal: 0, state: 'HOLD', price: 100, bar_time: '' },
  { symbol: 'INFY', signal: -1, state: 'SELL', price: 99, bar_time: '' },
  { symbol: 'TCS', signal: 1, state: 'BUY', price: 101, bar_time: '' },
];

describe('screener logic', () => {
  it('counts results by signal state', () => {
    expect(countBySignal(RESULTS)).toEqual({ all: 3, buy: 1, sell: 1, hold: 1 });
    expect(signalFilterOf('BUY')).toBe('buy');
    expect(signalFilterOf('SELL')).toBe('sell');
    expect(signalFilterOf('HOLD')).toBe('hold');
  });

  it('orders actionable BUY then SELL then HOLD rows', () => {
    const rows = rankScreenerRows(RESULTS, 'all', '', STOCKS);
    expect(rows.map((row) => row.result.symbol)).toEqual(['TCS', 'INFY', 'WIPRO']);
    expect(rows[0]?.name).toBe('Tata Consultancy');
  });

  it('filters by signal state and search query', () => {
    expect(rankScreenerRows(RESULTS, 'sell', '', STOCKS).map((r) => r.result.symbol)).toEqual(['INFY']);
    expect(
      rankScreenerRows(RESULTS, 'all', 'reliance', STOCKS).map((r) => r.result.symbol),
    ).toEqual([]);
    expect(
      rankScreenerRows(RESULTS, 'all', 'tata', STOCKS).map((r) => r.result.symbol),
    ).toEqual(['TCS']);
  });

  it('chunks symbols into fixed-size batches', () => {
    expect(chunkSymbols(['A', 'B', 'C', 'D', 'E'], 2)).toEqual([
      ['A', 'B'],
      ['C', 'D'],
      ['E'],
    ]);
    expect(chunkSymbols([], 100)).toEqual([]);
  });

  it('parses symbol lists and resolves universes', () => {
    expect(parseSymbolsCsv(' tcs, infy,TCS ,')).toEqual(['TCS', 'INFY']);
    expect(resolveUniverse('all', STOCKS, '', '')).toEqual([
      'TCS',
      'INFY',
      'RELIANCE',
    ]);
    expect(resolveUniverse('sector', STOCKS, '', 'IT')).toEqual(['TCS', 'INFY']);
    expect(resolveUniverse('symbols', STOCKS, 'tcs, infy', '')).toEqual([
      'TCS',
      'INFY',
    ]);
    expect(
      resolveUniverse('club', STOCKS, '', '', ['TCS', 'INFY']),
    ).toEqual(['TCS', 'INFY']);
    expect(
      resolveUniverse('holdings', STOCKS, '', '', [], ['tcs', 'RELIANCE', 'TCS']),
    ).toEqual(['TCS', 'RELIANCE']);
  });
});
