import { HttpClient, HttpContext } from '@angular/common/http';
import { DestroyRef, Injectable, inject, signal } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { Observable, catchError, map, of } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { TIMEFRAME_SECONDS, Timeframe } from '../../core/state/timeframe.store';
import { Frame } from '../../core/ws/frames';
import { MarketStreamService } from '../../core/ws/market-stream.service';
import {
  BackfillStatus,
  ChartBar,
  EquityPoint,
  OverlaySeriesConfig,
  RawCandleInput,
  StockSearchResult,
  SubchartConfig,
  TradeMarker,
} from './chart.models';
import { mergeCandles } from './merge-candles';

interface CandlesApiResponse {
  candles: RawCandleInput[];
  backfill_pending?: boolean;
  progress?: {
    bars_fetched: number;
    bars_expected: number;
  };
}

interface IndicatorsApiResponse {
  overlays?: OverlaySeriesConfig[];
  subcharts?: SubchartConfig[];
}

interface BacktestSymbolResultApiResponse {
  trades?: Array<{
    id?: string;
    order_id?: string;
    entry_time?: string;
    exit_time?: string;
    time?: string;
    side?: string;
    qty?: number;
    price?: number;
    entry_price?: number;
    pnl?: number;
  }>;
  equity_curve?: Array<{
    time: string | number;
    equity: number;
    drawdown_pct?: number;
  }>;
}

export interface LiveBarUpdate {
  bar: ChartBar;
  isTick: boolean;
}

@Injectable({ providedIn: 'root' })
export class ChartDataService {
  private readonly http = inject(HttpClient);
  private readonly stream = inject(MarketStreamService);
  private readonly destroyRef = inject(DestroyRef);

  private readonly _bars = signal<readonly ChartBar[]>([]);
  private readonly _liveUpdate = signal<LiveBarUpdate | null>(null);
  private readonly _overlays = signal<readonly OverlaySeriesConfig[]>([]);
  private readonly _subcharts = signal<readonly SubchartConfig[]>([]);
  private readonly _markers = signal<readonly TradeMarker[]>([]);
  private readonly _equityCurve = signal<readonly EquityPoint[]>([]);
  private readonly _isLive = signal<boolean>(false);
  private readonly _lastTickTime = signal<string | null>(null);
  private readonly _backfillProgress = signal<BackfillStatus | null>(null);
  private readonly _loadingHistory = signal<boolean>(false);

  readonly bars = this._bars.asReadonly();
  readonly liveUpdate = this._liveUpdate.asReadonly();
  readonly overlays = this._overlays.asReadonly();
  readonly subcharts = this._subcharts.asReadonly();
  readonly markers = this._markers.asReadonly();
  readonly equityCurve = this._equityCurve.asReadonly();
  readonly isLive = this._isLive.asReadonly();
  readonly lastTickTime = this._lastTickTime.asReadonly();
  readonly backfillProgress = this._backfillProgress.asReadonly();
  readonly loadingHistory = this._loadingHistory.asReadonly();

  private activeSymbol = '';
  private activeTf: Timeframe = '5m';
  private activeFromIso = '';
  private activeToIso = '';

  constructor() {
    this.stream.frame$
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe((frame) => this.handleStreamFrame(frame));
  }

  activateView(symbol: string, tf: Timeframe): void {
    const normalized = symbol.trim().toUpperCase();
    if (!normalized) {
      return;
    }

    // Full reset on symbol or timeframe switch (no cross-timeframe contamination).
    this.activeSymbol = normalized;
    this.activeTf = tf;
    this._bars.set([]);
    this._liveUpdate.set(null);
    this._backfillProgress.set(null);
    this._isLive.set(false);
    this._lastTickTime.set(null);

    const { fromIso, toIso } = this.computeDefaultRange(tf);
    this.activeFromIso = fromIso;
    this.activeToIso = toIso;

    this.fetchHistory(normalized, tf, fromIso, toIso, false);
    this.stream.watch(normalized, tf);
  }

  searchStocks(query: string): Observable<StockSearchResult[]> {
    const q = query.trim();
    if (!q) {
      return of([]);
    }
    return this.http
      .get<StockSearchResult[] | { stocks?: StockSearchResult[] }>(
        `/api/v1/stocks?q=${encodeURIComponent(q)}`,
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .pipe(
        map((res) => (Array.isArray(res) ? res : (res.stocks ?? []))),
        catchError(() => of([])),
      );
  }

  loadStrategyIndicators(versionId: string, symbol: string, tf: Timeframe): void {
    if (!versionId.trim()) {
      this._overlays.set([]);
      this._subcharts.set([]);
      return;
    }
    this.http
      .get<IndicatorsApiResponse>(
        `/api/v1/strategy-versions/${encodeURIComponent(versionId)}/indicators?symbol=${encodeURIComponent(symbol)}&tf=${encodeURIComponent(tf)}`,
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .pipe(catchError(() => of({ overlays: [], subcharts: [] })))
      .subscribe((res) => {
        this._overlays.set(res.overlays ?? []);
        this._subcharts.set(res.subcharts ?? []);
      });
  }

  loadBacktestResults(runId: string, symbol: string): void {
    if (!runId.trim()) {
      this._markers.set([]);
      this._equityCurve.set([]);
      return;
    }
    this.http
      .get<BacktestSymbolResultApiResponse>(
        `/api/v1/backtests/${encodeURIComponent(runId)}/results/${encodeURIComponent(symbol)}`,
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .pipe(catchError(() => of({ trades: [], equity_curve: [] })))
      .subscribe((res) => {
        const markers: TradeMarker[] = (res.trades ?? [])
          .map((t, idx): TradeMarker | null => {
            const rawTime = t.time ?? t.entry_time ?? '';
            const epoch = Math.floor(Date.parse(rawTime) / 1000);
            if (!Number.isFinite(epoch) || epoch <= 0) {
              return null;
            }
            const side: 'BUY' | 'SELL' =
              t.side?.toUpperCase() === 'SELL' ? 'SELL' : 'BUY';
            return {
              id: t.id ?? t.order_id ?? `bt-${idx}`,
              time: epoch,
              side,
              price: t.price ?? t.entry_price ?? 0,
              qty: t.qty ?? 0,
              pnl: t.pnl,
            };
          })
          .filter((m): m is TradeMarker => m !== null);

        this._markers.set(markers);

        const equity: EquityPoint[] = (res.equity_curve ?? [])
          .map((pt) => {
            const epoch =
              typeof pt.time === 'number'
                ? pt.time
                : Math.floor(Date.parse(pt.time) / 1000);
            if (!Number.isFinite(epoch) || epoch <= 0) {
              return null;
            }
            return {
              time: epoch,
              equity: pt.equity,
              drawdownPct: pt.drawdown_pct ?? 0,
            } satisfies EquityPoint;
          })
          .filter((p): p is EquityPoint => p !== null);

        this._equityCurve.set(equity);
      });
  }

  private fetchHistory(
    symbol: string,
    tf: Timeframe,
    fromIso: string,
    toIso: string,
    allowBackfill: boolean,
  ): void {
    this._loadingHistory.set(true);
    const url = `/api/v1/candles/${encodeURIComponent(symbol)}?tf=${encodeURIComponent(tf)}&from=${encodeURIComponent(fromIso)}&to=${encodeURIComponent(toIso)}`;
    this.http
      .get<CandlesApiResponse>(url, {
        context: new HttpContext().set(SKIP_ERROR_TOAST, true),
      })
      .pipe(catchError(() => of<CandlesApiResponse>({ candles: [] })))
      .subscribe((res) => {
        this._loadingHistory.set(false);
        if (this.activeSymbol !== symbol || this.activeTf !== tf) {
          return;
        }
        const merged = mergeCandles(this._bars(), res.candles ?? [], {
          tf,
          allowBackfill,
          fillGaps: true,
        });
        this._bars.set(merged.bars);
        if (res.backfill_pending && res.progress) {
          this._backfillProgress.set({
            barsFetched: res.progress.bars_fetched,
            barsExpected: res.progress.bars_expected,
            status: 'running',
          });
        }
      });
  }

  private handleStreamFrame(frame: Frame): void {
    if (!this.activeSymbol) {
      return;
    }

    switch (frame.type) {
      case 'SNAPSHOT': {
        if (frame.stock.toUpperCase() !== this.activeSymbol) {
          return;
        }
        const merged = mergeCandles(this._bars(), frame.candles, {
          tf: this.activeTf,
          fillGaps: true,
        });
        this._bars.set(merged.bars);
        this._isLive.set(true);
        this._lastTickTime.set(frame.ts);
        break;
      }

      case 'CANDLE': {
        if (
          frame.stock.toUpperCase() !== this.activeSymbol ||
          frame.tf !== this.activeTf
        ) {
          return;
        }
        const merged = mergeCandles(this._bars(), [frame.candle], {
          tf: this.activeTf,
          fillGaps: true,
        });
        this._bars.set(merged.bars);
        const latest = merged.bars[merged.bars.length - 1];
        if (latest) {
          this._liveUpdate.set({ bar: latest, isTick: false });
        }
        this._isLive.set(true);
        this._lastTickTime.set(frame.ts);
        break;
      }

      case 'TICK': {
        if (frame.stock.toUpperCase() !== this.activeSymbol) {
          return;
        }
        const current = this._bars();
        const last = current[current.length - 1];
        if (last) {
          const tickBar: ChartBar = {
            ...last,
            high: Math.max(last.high, frame.ltp),
            low: Math.min(last.low, frame.ltp),
            close: frame.ltp,
            volume: last.volume + (frame.volume ?? 0),
          };
          const updated = [...current.slice(0, -1), tickBar];
          this._bars.set(updated);
          this._liveUpdate.set({ bar: tickBar, isTick: true });
        }
        this._isLive.set(true);
        this._lastTickTime.set(frame.ts);
        break;
      }

      case 'TRADE': {
        if (frame.stock.toUpperCase() !== this.activeSymbol) {
          return;
        }
        const epoch = Math.floor(Date.parse(frame.ts) / 1000);
        const step = TIMEFRAME_SECONDS[this.activeTf];
        const bucketTime =
          step > 0 ? Math.floor(epoch / step) * step : epoch;
        const marker: TradeMarker = {
          id: frame.trade.order_id,
          time: bucketTime,
          side: frame.trade.side.toUpperCase() === 'SELL' ? 'SELL' : 'BUY',
          price: frame.trade.price,
          qty: frame.trade.qty,
        };
        this._markers.update((list) => [...list, marker]);
        break;
      }

      case 'BACKFILL_PROGRESS': {
        if (frame.stock.toUpperCase() !== this.activeSymbol) {
          return;
        }
        const status = frame.backfill.status ?? 'running';
        if (status === 'completed') {
          this._backfillProgress.set(null);
          this.fetchHistory(
            this.activeSymbol,
            this.activeTf,
            this.activeFromIso,
            this.activeToIso,
            true,
          );
        } else {
          this._backfillProgress.set({
            barsFetched: frame.backfill.bars_fetched,
            barsExpected: frame.backfill.bars_expected,
            status,
          });
        }
        break;
      }

      case 'INDICATOR': {
        if (frame.stock.toUpperCase() !== this.activeSymbol) {
          return;
        }
        const epoch = Math.floor(Date.parse(frame.ts) / 1000);
        const numericVal = Object.values(frame.value).find(
          (v): v is number => typeof v === 'number',
        );
        if (numericVal === undefined) {
          return;
        }
        this._overlays.update((overlays) => {
          const existingIdx = overlays.findIndex((o) => o.id === frame.name);
          if (existingIdx === -1) {
            return [
              ...overlays,
              {
                id: frame.name,
                name: frame.name,
                color: '#38bdf8',
                data: [{ time: epoch, value: numericVal }],
              },
            ];
          }
          return overlays.map((o, idx) =>
            idx === existingIdx
              ? { ...o, data: [...o.data, { time: epoch, value: numericVal }] }
              : o,
          );
        });
        break;
      }

      default:
        break;
    }
  }

  private computeDefaultRange(tf: Timeframe): { fromIso: string; toIso: string } {
    const now = new Date();
    const toIso = now.toISOString();
    const stepSec = TIMEFRAME_SECONDS[tf];
    // Cap 1s to 30 minutes (1800 bars); other timeframes request ~500 bars.
    const lookbackSec = tf === '1s' ? 1800 : stepSec * 500;
    const fromIso = new Date(now.getTime() - lookbackSec * 1000).toISOString();
    return { fromIso, toIso };
  }
}
