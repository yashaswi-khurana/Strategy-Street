import { HttpClient, HttpContext, HttpParams } from '@angular/common/http';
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
  previous_bucket_time?: string;
  progress?: {
    bars_fetched: number;
    bars_expected: number;
  };
}

interface IndicatorsApiResponse {
  overlays?: OverlaySeriesConfig[];
  subcharts?: SubchartConfig[];
  version_id?: string;
  symbol?: string;
  timeframe?: string;
  bars?: number;
  warmup_bars?: number;
  skipped?: string[];
}

export type IndicatorStatus = 'idle' | 'loading' | 'ready' | 'empty' | 'error';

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
  private readonly _indicatorStatus = signal<IndicatorStatus>('idle');
  private readonly _indicatorError = signal<string>('');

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
  readonly indicatorStatus = this._indicatorStatus.asReadonly();
  readonly indicatorError = this._indicatorError.asReadonly();

  private indicatorRequestSeq = 0;
  private activeVersionId = '';

  private activeSymbol = '';
  private activeTf: Timeframe = '5m';
  private activeFromIso = '';
  private activeToIso = '';
  private oldestLoadedIso = '';
  private hasMoreHistory = true;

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
    this.oldestLoadedIso = fromIso;
    this.hasMoreHistory = tf !== '1s';

    this.fetchHistory(normalized, tf, fromIso, toIso, false);
    this.stream.watch(normalized, tf);
  }

  /** Lazy-loads the preceding historical window when the user scrolls left past the loaded bars. */
  loadOlderHistory(): void {
    const symbol = this.activeSymbol;
    const tf = this.activeTf;
    if (!symbol || tf === '1s' || this._loadingHistory() || !this.hasMoreHistory) {
      return;
    }

    const bars = this._bars();
    const firstBar = bars[0];
    const earliestMs = firstBar ? firstBar.time * 1000 : Date.parse(this.oldestLoadedIso);
    if (!Number.isFinite(earliestMs) || earliestMs <= 0) {
      return;
    }

    this.fetchOlderWindow(earliestMs - 1000);
  }

  /**
   * Fetches the window ending at ``toMs``. An empty window may come back with
   * ``previous_bucket_time``; we then jump straight to the previous available
   * bar instead of declaring history exhausted (the series has data gaps).
   */
  private fetchOlderWindow(toMs: number): void {
    const symbol = this.activeSymbol;
    const tf = this.activeTf;
    const fromMs = toMs - this.computeLookbackSec(tf) * 1000;
    const fromIso = new Date(fromMs).toISOString();
    const toIso = new Date(toMs).toISOString();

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
        const incoming = res.candles ?? [];
        if (incoming.length === 0) {
          const previousMs = res.previous_bucket_time
            ? Date.parse(res.previous_bucket_time)
            : Number.NaN;
          if (Number.isFinite(previousMs) && previousMs > 0 && previousMs < toMs) {
            // Include the previous bar itself in the jumped window.
            this.fetchOlderWindow(previousMs);
          } else {
            this.hasMoreHistory = false;
          }
          return;
        }
        this.oldestLoadedIso = fromIso;
        this.activeFromIso = fromIso;
        const merged = mergeCandles(this._bars(), incoming, {
          tf,
          allowBackfill: true,
          fillGaps: true,
        });
        this._bars.set(merged.bars);

        // Extend the strategy overlay over the newly loaded window. Recompute
        // the full loaded range so warmup bars stay correct at the left edge.
        if (this.activeVersionId) {
          this.loadStrategyIndicators(this.activeVersionId, symbol, tf, {
            preserve: true,
          });
        }
      });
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

  loadStrategyIndicators(
    versionId: string,
    symbol: string,
    tf: Timeframe,
    options: { preserve?: boolean } = {},
  ): void {
    const vid = versionId.trim();
    const seq = ++this.indicatorRequestSeq;
    this.activeVersionId = vid;
    if (!vid) {
      this._overlays.set([]);
      this._subcharts.set([]);
      this._indicatorStatus.set('idle');
      this._indicatorError.set('');
      return;
    }

    const params = new HttpParams()
      .set('symbol', symbol)
      .set('tf', tf)
      .set('from', this.activeFromIso)
      .set('to', this.activeToIso);

    // A lazy scroll-back keeps the existing lines on screen while extending.
    if (!options.preserve) {
      this._overlays.set([]);
      this._subcharts.set([]);
      this._indicatorStatus.set('loading');
    }
    this._indicatorError.set('');

    this.http
      .get<IndicatorsApiResponse>(
        `/api/v1/strategy-versions/${encodeURIComponent(vid)}/indicators`,
        {
          params,
          context: new HttpContext().set(SKIP_ERROR_TOAST, true),
        },
      )
      .subscribe({
        next: (res) => {
          if (seq !== this.indicatorRequestSeq) {
            return;
          }
          const overlays = res.overlays ?? [];
          const subcharts = res.subcharts ?? [];
          this._overlays.set(overlays);
          this._subcharts.set(subcharts);
          this._indicatorStatus.set(
            overlays.length + subcharts.length > 0 ? 'ready' : 'empty',
          );
          this._indicatorError.set('');
        },
        error: (err: unknown) => {
          if (seq !== this.indicatorRequestSeq) {
            return;
          }
          if (!options.preserve) {
            this._overlays.set([]);
            this._subcharts.set([]);
          }
          this._indicatorStatus.set('error');
          this._indicatorError.set(this.describeIndicatorError(err));
        },
      });
  }

  private describeIndicatorError(err: unknown): string {
    if (typeof err === 'object' && err !== null) {
      const body = (err as { error?: { error?: string; details?: { detail?: string } } })
        .error;
      const detail = body?.details?.detail || body?.error;
      if (detail) {
        return detail;
      }
    }
    return 'Could not compute strategy indicators. Is the engine running?';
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

  private computeLookbackSec(tf: Timeframe): number {
    const stepSec = TIMEFRAME_SECONDS[tf];
    // Cap 1s to 30 minutes; intraday timeframes look back at least 7 calendar days
    // (30 days for 1h/3h) so weekends and market holidays still show recent sessions.
    let lookbackSec = stepSec * 500;
    if (tf === '1s') {
      lookbackSec = 1800;
    } else if (tf === '1m' || tf === '5m' || tf === '10m' || tf === '15m' || tf === '30m') {
      lookbackSec = Math.max(lookbackSec, 7 * 86400);
    } else if (tf === '1h' || tf === '3h') {
      lookbackSec = Math.max(lookbackSec, 30 * 86400);
    }
    return lookbackSec;
  }

  private computeDefaultRange(tf: Timeframe): { fromIso: string; toIso: string } {
    const now = new Date();
    const toIso = now.toISOString();
    const lookbackSec = this.computeLookbackSec(tf);
    const fromIso = new Date(now.getTime() - lookbackSec * 1000).toISOString();
    return { fromIso, toIso };
  }
}
