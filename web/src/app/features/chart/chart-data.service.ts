import {
  HttpClient,
  HttpContext,
  HttpErrorResponse,
  HttpParams,
  HttpResponse,
} from '@angular/common/http';
import { DestroyRef, Injectable, inject, signal } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { Observable, Subject, catchError, forkJoin, map, of, takeUntil } from 'rxjs';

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
  StrategyDebug,
  SubchartConfig,
  TradeMarker,
} from './chart.models';
import { extractParamsFromCode } from '../strategy-studio/params-editor.component';
import { bucketTimeFor, mergeCandles, normalizeCandle } from './merge-candles';

interface CandlesApiResponse {
  candles: RawCandleInput[];
  backfill_pending?: boolean;
  previous_bucket_time?: string;
  partial?: boolean;
  persisted?: boolean;
  source?: string;
  data_as_of?: string;
  progress?: {
    bars_fetched: number;
    bars_expected: number;
  };
}

interface IndicatorsApiResponse {
  overlays?: OverlaySeriesConfig[];
  subcharts?: SubchartConfig[];
  signals?: Array<{ time: number; side: 'BUY' | 'SELL'; price?: number }>;
  version_id?: string;
  symbol?: string;
  timeframe?: string;
  bars?: number;
  warmup_bars?: number;
  skipped?: string[];
}

export type IndicatorStatus = 'idle' | 'loading' | 'ready' | 'empty' | 'error';

export interface StrategyIndicatorResult {
  status: IndicatorStatus;
  error: string;
  overlays: readonly OverlaySeriesConfig[];
  subcharts: readonly SubchartConfig[];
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
    exit_price?: number;
    pnl?: number;
    net_pnl?: number;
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

export interface OrderBookSplit {
  buyQty: number;
  sellQty: number;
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
  private readonly _orderBook = signal<OrderBookSplit | null>(null);
  private readonly _loadingHistory = signal<boolean>(false);
  private readonly _historyLoaded = signal<boolean>(false);
  private readonly _loadingOlder = signal<boolean>(false);
  private readonly _olderHistoryError = signal<string>('');
  private readonly _indicatorStatus = signal<IndicatorStatus>('idle');
  private readonly _indicatorError = signal<string>('');
  private readonly _strategyResults = signal<Readonly<Record<string, StrategyIndicatorResult>>>({});

  readonly bars = this._bars.asReadonly();
  readonly liveUpdate = this._liveUpdate.asReadonly();
  readonly overlays = this._overlays.asReadonly();
  readonly subcharts = this._subcharts.asReadonly();
  readonly markers = this._markers.asReadonly();
  readonly equityCurve = this._equityCurve.asReadonly();
  readonly isLive = this._isLive.asReadonly();
  readonly lastTickTime = this._lastTickTime.asReadonly();
  readonly backfillProgress = this._backfillProgress.asReadonly();
  readonly orderBook = this._orderBook.asReadonly();
  readonly loadingHistory = this._loadingHistory.asReadonly();
  readonly historyLoaded = this._historyLoaded.asReadonly();
  readonly loadingOlder = this._loadingOlder.asReadonly();
  readonly olderHistoryError = this._olderHistoryError.asReadonly();
  readonly indicatorStatus = this._indicatorStatus.asReadonly();
  readonly indicatorError = this._indicatorError.asReadonly();
  readonly strategyResults = this._strategyResults.asReadonly();

  /** Strategy-signal arrows; backtest trade markers win when they exist. */
  private signalMarkers: readonly TradeMarker[] = [];
  private tradeMarkers: readonly TradeMarker[] = [];

  private indicatorRequestSeq = 0;
  private activeVersionIds: readonly string[] = [];
  private slotId = '__primary__';

  private activeSymbol = '';
  private activeTf: Timeframe = '5m';
  private activeFromIso = '';
  private activeToIso = '';
  private oldestLoadedIso = '';
  private hasMoreHistory = true;

  private viewSeq = 0;
  private viewAbort: AbortController | null = null;
  private viewAbortTrigger = new Subject<void>();
  private scrollInFlight = false;
  private pendingOlder = false;
  private olderRetryTimer: ReturnType<typeof setTimeout> | null = null;
  private catchUpTimer: ReturnType<typeof setTimeout> | null = null;

  private readonly maxOlderAttempts = 4;
  private readonly olderRetryBaseMs = 500;
  private readonly olderRetryMaxMs = 8000;
  private readonly maxGapJumps = 8;
  private readonly retention1sMs = 35 * 86400 * 1000;

  constructor() {
    this.stream.frame$
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe((frame) => this.handleStreamFrame(frame));

    this.destroyRef.onDestroy(() => {
      this.cancelActiveViewRequests();
      if (this.slotId !== '__primary__') {
        this.stream.unwatchSlot?.(this.slotId);
      }
    });
  }

  setSlotId(slotId: string): void {
    this.slotId = slotId.trim() || '__primary__';
  }

  activateView(symbol: string, tf: Timeframe): void {
    const normalized = symbol.trim().toUpperCase();
    if (!normalized) {
      return;
    }

    // Full reset on symbol or timeframe switch (no cross-timeframe contamination).
    this.viewSeq += 1;
    const seq = this.viewSeq;
    this.cancelActiveViewRequests();
    this.viewAbort = new AbortController();
    this.viewAbort.signal.addEventListener(
      'abort',
      () => this.viewAbortTrigger.next(),
      { once: true },
    );

    this.activeSymbol = normalized;
    this.activeTf = tf;
    this._bars.set([]);
    this._liveUpdate.set(null);
    this._backfillProgress.set(null);
    this._orderBook.set(null);
    this._historyLoaded.set(false);
    this._isLive.set(false);
    this._lastTickTime.set(null);
    this._loadingOlder.set(false);
    this._olderHistoryError.set('');

    const { fromIso, toIso } = this.computeDefaultRange(tf);
    this.activeFromIso = fromIso;
    this.activeToIso = toIso;
    this.oldestLoadedIso = fromIso;
    // 1s history is retained for 35 days (SS-035), so scroll-back is allowed
    // up to that floor; other timeframes remain unbounded by the client.
    this.hasMoreHistory = true;

    this.fetchHistory(normalized, tf, fromIso, toIso, seq);
    if (this.slotId !== '__primary__' && typeof this.stream.watchSlot === 'function') {
      this.stream.watchSlot(this.slotId, normalized, tf);
    } else {
      this.stream.watch(normalized, tf);
    }
  }

  /** Lazy-loads the preceding historical window when the user scrolls left past the loaded bars. */
  loadOlderHistory(): void {
    const symbol = this.activeSymbol;
    const tf = this.activeTf;
    if (!symbol || !this.hasMoreHistory) {
      return;
    }

    // Single-flight: a second scroll while a request is in flight queues one
    // follow-up window. The next window is computed after the current one
    // merges, so rapid scrolling never requests the same window twice.
    if (this.scrollInFlight) {
      this.pendingOlder = true;
      this._loadingOlder.set(true);
      return;
    }

    // Do not compete with the initial DB load or a backfill refresh.
    if (this._loadingHistory()) {
      return;
    }

    const bars = this._bars();
    const firstBar = bars[0];
    const earliestMs = firstBar ? firstBar.time * 1000 : Date.parse(this.oldestLoadedIso);
    if (!Number.isFinite(earliestMs) || earliestMs <= 0) {
      return;
    }

    if (tf === '1s') {
      const floorMs = Date.now() - this.retention1sMs;
      if (earliestMs <= floorMs) {
        this.hasMoreHistory = false;
        return;
      }
    }

    this.startOlderScroll(earliestMs - 1000);
  }

  private startOlderScroll(toMs: number): void {
    this.scrollInFlight = true;
    this.pendingOlder = false;
    this._loadingOlder.set(true);
    this._olderHistoryError.set('');
    this.fetchOlderWindow(toMs, 0, 0, this.viewSeq);
  }

  /**
   * Fetches the window ending at ``toMs``. Empty 200 responses may carry
   * ``previous_bucket_time``; we jump to the previous bar instead of declaring
   * history exhausted. 202/429/503 are retried with bounded exponential
   * backoff, honoring Retry-After.
   */
  private fetchOlderWindow(toMs: number, attempt: number, gapJumps: number, seq: number): void {
    if (!this.isActiveView(seq)) {
      return;
    }

    const symbol = this.activeSymbol;
    const tf = this.activeTf;
    const lookbackSec = this.computeLookbackSec(tf);
    let fromMs = toMs - lookbackSec * 1000;

    if (tf === '1s') {
      const floorMs = Date.now() - this.retention1sMs;
      if (fromMs < floorMs) {
        fromMs = floorMs;
      }
      if (toMs <= fromMs) {
        this.hasMoreHistory = false;
        this.finishOlderScroll(true, seq);
        return;
      }
    }

    const fromIso = new Date(fromMs).toISOString();
    const toIso = new Date(toMs).toISOString();
    const url =
      `/api/v1/candles/${encodeURIComponent(symbol)}` +
      `?tf=${encodeURIComponent(tf)}` +
      `&from=${encodeURIComponent(fromIso)}` +
      `&to=${encodeURIComponent(toIso)}` +
      `&source=smart&persist=true`;

    this.http
      .get<CandlesApiResponse>(url, {
        observe: 'response',
        context: new HttpContext().set(SKIP_ERROR_TOAST, true),
      })
      .pipe(takeUntil(this.viewAbortTrigger))
      .subscribe({
        next: (res) =>
          this.handleOlderResponse(res, fromIso, toMs, attempt, gapJumps, seq),
        error: (err: unknown) =>
          this.handleOlderError(err, toMs, attempt, gapJumps, seq),
      });
  }

  private handleOlderResponse(
    response: HttpResponse<CandlesApiResponse>,
    fromIso: string,
    toMs: number,
    attempt: number,
    gapJumps: number,
    seq: number,
  ): void {
    if (!this.isActiveView(seq)) {
      return;
    }

    const body = response.body ?? { candles: [] };
    const incoming = body.candles ?? [];
    const partial = response.status === 202 || body.partial === true;

    if (partial) {
      if (incoming.length > 0) {
        this.mergeOlderBars(incoming, false);
      }
      if (attempt + 1 < this.maxOlderAttempts) {
        const delay = this.retryDelayMs(
          attempt,
          this.parseRetryAfter(response.headers.get('Retry-After')),
        );
        this.scheduleOlderRetry(toMs, attempt + 1, gapJumps, seq, delay);
      } else {
        this.finishOlderScroll(
          false,
          seq,
          'Older bars are still loading. Try again shortly.',
        );
      }
      return;
    }

    if (incoming.length === 0) {
      const previousMs = body.previous_bucket_time
        ? Date.parse(body.previous_bucket_time)
        : Number.NaN;
      if (
        Number.isFinite(previousMs) &&
        previousMs > 0 &&
        previousMs < toMs &&
        gapJumps < this.maxGapJumps
      ) {
        // Include the previous bar itself in the jumped window.
        this.fetchOlderWindow(previousMs, 0, gapJumps + 1, seq);
      } else {
        this.hasMoreHistory = false;
        this.finishOlderScroll(true, seq);
      }
      return;
    }

    this.mergeOlderBars(incoming, true, fromIso);
    this.finishOlderScroll(true, seq);
  }

  private handleOlderError(
    err: unknown,
    toMs: number,
    attempt: number,
    gapJumps: number,
    seq: number,
  ): void {
    if (!this.isActiveView(seq) || this.viewAbort?.signal.aborted) {
      return;
    }

    if (err instanceof HttpErrorResponse && (err.status === 429 || err.status === 503)) {
      if (attempt + 1 < this.maxOlderAttempts) {
        const delay = this.retryDelayMs(
          attempt,
          this.parseRetryAfter(err.headers?.get('Retry-After') ?? null),
        );
        this.scheduleOlderRetry(toMs, attempt + 1, gapJumps, seq, delay);
        return;
      }
      this.finishOlderScroll(
        false,
        seq,
        `Older bars are unavailable after ${this.maxOlderAttempts} attempts.`,
      );
      return;
    }

    const status = err instanceof HttpErrorResponse ? err.status : 0;
    this.finishOlderScroll(
      false,
      seq,
      status > 0
        ? `Could not load older bars (HTTP ${status}).`
        : 'Could not load older bars.',
    );
  }

  private scheduleOlderRetry(
    toMs: number,
    attempt: number,
    gapJumps: number,
    seq: number,
    delayMs: number,
  ): void {
    this.clearOlderRetryTimer();
    this._loadingOlder.set(true);
    this.olderRetryTimer = setTimeout(() => {
      this.olderRetryTimer = null;
      if (!this.isActiveView(seq)) {
        return;
      }
      this.fetchOlderWindow(toMs, attempt, gapJumps, seq);
    }, Math.max(0, delayMs));
  }

  private mergeOlderBars(
    incoming: ReadonlyArray<RawCandleInput | ChartBar>,
    complete: boolean,
    fromIso = '',
  ): void {
    const merged = mergeCandles(this._bars(), incoming, {
      tf: this.activeTf,
      allowBackfill: true,
      fillGaps: true,
    });
    this._bars.set(merged.bars);
    if (complete) {
      this.oldestLoadedIso = fromIso;
      this.activeFromIso = fromIso;
      if (incoming.length > 0 && this.activeVersionIds.length > 0) {
        // Extend strategy overlays over the newly loaded window. Recompute
        // the full loaded range so warmup bars stay correct at the left edge.
        this.loadStrategiesIndicators(
          this.activeVersionIds,
          this.activeSymbol,
          this.activeTf,
          { preserve: true },
        );
      }
    }
  }

  private finishOlderScroll(success: boolean, seq: number, error?: string): void {
    if (!this.isActiveView(seq)) {
      return;
    }

    this.scrollInFlight = false;
    const continueQueued = success && this.pendingOlder && this.hasMoreHistory;
    this.pendingOlder = false;

    if (continueQueued) {
      this.loadOlderHistory();
      if (!this.scrollInFlight) {
        this._loadingOlder.set(false);
      }
      return;
    }

    this._loadingOlder.set(false);
    if (success) {
      this._olderHistoryError.set('');
      return;
    }
    this._olderHistoryError.set(error ?? 'Could not load older bars.');
  }

  private isActiveView(seq: number): boolean {
    return (
      seq === this.viewSeq &&
      this.viewAbort !== null &&
      !this.viewAbort.signal.aborted
    );
  }

  private retryDelayMs(attempt: number, retryAfterMs: number | null): number {
    const backoff = Math.min(
      this.olderRetryMaxMs,
      this.olderRetryBaseMs * 2 ** attempt,
    );
    return Math.max(backoff, retryAfterMs ?? 0);
  }

  private parseRetryAfter(header: string | null): number | null {
    if (!header) {
      return null;
    }
    const seconds = Number(header);
    if (Number.isFinite(seconds) && seconds >= 0) {
      return seconds * 1000;
    }
    const date = Date.parse(header);
    if (Number.isFinite(date)) {
      return Math.max(0, date - Date.now());
    }
    return null;
  }

  private clearOlderRetryTimer(): void {
    if (this.olderRetryTimer !== null) {
      clearTimeout(this.olderRetryTimer);
      this.olderRetryTimer = null;
    }
  }

  private cancelActiveViewRequests(): void {
    this.clearOlderRetryTimer();
    if (this.catchUpTimer !== null) {
      clearTimeout(this.catchUpTimer);
      this.catchUpTimer = null;
    }
    this.viewAbort?.abort();
    this.viewAbort = null;
    this.viewAbortTrigger.complete();
    this.viewAbortTrigger = new Subject<void>();
    this.scrollInFlight = false;
    this.pendingOlder = false;
    this._loadingOlder.set(false);
    this._loadingHistory.set(false);
    this._olderHistoryError.set('');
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

  /** Fetches a comparison symbol aligned to the active view's price scale. */
  loadCompareSeries(
    symbol: string,
    tf: Timeframe,
  ): Observable<OverlaySeriesConfig | null> {
    const compare = symbol.trim().toUpperCase();
    if (!compare) {
      return of(null);
    }
    const params = new HttpParams()
      .set('tf', tf)
      .set('from', this.activeFromIso)
      .set('to', this.activeToIso)
      .set('source', 'smart');
    return this.http
      .get<CandlesApiResponse>(
        `/api/v1/candles/${encodeURIComponent(compare)}`,
        {
          params,
          context: new HttpContext().set(SKIP_ERROR_TOAST, true),
        },
      )
      .pipe(
        map((res) => {
          const parsed = (res.candles ?? [])
            .map((candle) => normalizeCandle(candle))
            .filter(
              (bar) =>
                bar.time > 0 &&
                Number.isFinite(bar.close) &&
                bar.close > 0,
            )
            .sort((a, b) => a.time - b.time);
          if (parsed.length === 0) {
            return null;
          }
          const primaryFirst = this._bars()[0]?.close;
          const base =
            primaryFirst !== undefined &&
            Number.isFinite(primaryFirst) &&
            primaryFirst > 0
              ? primaryFirst
              : parsed[0]!.close;
          const compareBase = parsed[0]!.close;
          const factor = compareBase > 0 ? base / compareBase : 1;
          return {
            id: `compare::${compare}`,
            name: `Compare ${compare}`,
            color: '#ab47bc',
            lineWidth: 2,
            data: parsed.map((bar) => ({
              time: bar.time,
              value: bar.close * factor,
            })),
          } satisfies OverlaySeriesConfig;
        }),
        catchError(() => of(null)),
      );
  }

  loadStrategyIndicators(
    versionId: string,
    symbol: string,
    tf: Timeframe,
    options: { preserve?: boolean } = {},
  ): void {
    const vid = versionId.trim();
    this.loadStrategiesIndicators(vid ? [vid] : [], symbol, tf, options);
  }

  /** Fetches indicator overlays/subcharts for one or more strategy versions in parallel. */
  loadStrategiesIndicators(
    versionIds: readonly string[],
    symbol: string,
    tf: Timeframe,
    options: { preserve?: boolean } = {},
  ): void {
    const uniqueVids = Array.from(
      new Set(versionIds.map((v) => v.trim()).filter((v) => v.length > 0)),
    );
    const seq = ++this.indicatorRequestSeq;
    this.activeVersionIds = uniqueVids;
    if (uniqueVids.length === 0) {
      this.signalMarkers = [];
      this.applyMarkers();
      this._overlays.set([]);
      this._subcharts.set([]);
      this._strategyResults.set({});
      this._indicatorStatus.set('idle');
      this._indicatorError.set('');
      return;
    }

    const params = new HttpParams()
      .set('symbol', symbol)
      .set('tf', tf)
      .set('from', this.activeFromIso)
      .set('to', this.activeToIso);

    if (!options.preserve) {
      this._overlays.set([]);
      this._subcharts.set([]);
      this._indicatorStatus.set('loading');
      const loadingMap: Record<string, StrategyIndicatorResult> = {};
      for (const vid of uniqueVids) {
        loadingMap[vid] = { status: 'loading', error: '', overlays: [], subcharts: [] };
      }
      this._strategyResults.set(loadingMap);
    }
    this._indicatorError.set('');

    const requests = uniqueVids.map((vid) =>
      this.http
        .get<IndicatorsApiResponse>(
          `/api/v1/strategy-versions/${encodeURIComponent(vid)}/indicators`,
          {
            params,
            context: new HttpContext().set(SKIP_ERROR_TOAST, true),
          },
        )
        .pipe(
          map((res) => ({ vid, ok: true as const, res })),
          catchError((err: unknown) => of({ vid, ok: false as const, err })),
        ),
    );

    forkJoin(requests).subscribe((responses) => {
      if (seq !== this.indicatorRequestSeq) {
        return;
      }
      const nextMap: Record<string, StrategyIndicatorResult> = {};
      const mergedOverlays: OverlaySeriesConfig[] = [];
      const mergedSubcharts: SubchartConfig[] = [];
      const mergedSignals: TradeMarker[] = [];
      let errorCount = 0;
      let lastError = '';

      for (const item of responses) {
        if (!item.ok) {
          errorCount += 1;
          lastError = this.describeIndicatorError(item.err);
          const prev = options.preserve ? this._strategyResults()[item.vid] : undefined;
          nextMap[item.vid] = prev
            ? { ...prev, status: 'error', error: lastError }
            : { status: 'error', error: lastError, overlays: [], subcharts: [] };
          if (prev) {
            mergedOverlays.push(...prev.overlays);
            mergedSubcharts.push(...prev.subcharts);
          }
          continue;
        }
        const overlays = (item.res.overlays ?? []).map((o) => ({
          ...o,
          id: uniqueVids.length > 1 ? `${item.vid}::${o.id}` : o.id,
          sourceVersionId: item.vid,
        }));
        const subcharts = (item.res.subcharts ?? []).map((s) => ({
          ...s,
          id: uniqueVids.length > 1 ? `${item.vid}::${s.id}` : s.id,
          sourceVersionId: item.vid,
        }));
        mergedOverlays.push(...overlays);
        mergedSubcharts.push(...subcharts);
        (item.res.signals ?? []).forEach((s, i) => {
          mergedSignals.push({
            id: `signal-${item.vid}-${i}`,
            time: s.time,
            side: s.side,
            price: s.price ?? 0,
            qty: 0,
            label: s.side,
          });
        });
        nextMap[item.vid] = {
          status: overlays.length + subcharts.length > 0 ? 'ready' : 'empty',
          error: '',
          overlays,
          subcharts,
        };
      }

      this._strategyResults.set(nextMap);
      this._overlays.set(mergedOverlays);
      this._subcharts.set(mergedSubcharts);
      this.signalMarkers = mergedSignals;
      this.applyMarkers();

      if (mergedOverlays.length + mergedSubcharts.length > 0) {
        this._indicatorStatus.set('ready');
        this._indicatorError.set('');
      } else if (errorCount === uniqueVids.length) {
        this._indicatorStatus.set('error');
        this._indicatorError.set(lastError);
      } else {
        this._indicatorStatus.set('empty');
        this._indicatorError.set('');
      }
    });
  }

  /** Fetches saved parameters for a strategy version, falling back to scanning python_code. */
  loadStrategyVersionParams(versionId: string): Observable<Record<string, string | number | boolean>> {
    const vid = versionId.trim();
    if (!vid) {
      return of({});
    }
    return this.http
      .get<{ parameters?: Record<string, unknown>; python_code?: string }>(
        `/api/v1/strategy-versions/${encodeURIComponent(vid)}`,
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .pipe(
        map((res) => {
          const fromCode = res.python_code ? extractParamsFromCode(res.python_code) : {};
          const out: Record<string, string | number | boolean> = { ...fromCode };
          for (const [k, v] of Object.entries(res.parameters ?? {})) {
            if (typeof v === 'string' || typeof v === 'number' || typeof v === 'boolean') {
              out[k] = v;
            }
          }
          return out;
        }),
        catchError(() => of({})),
      );
  }

  /** Bar-by-bar simulation trace for the signal inspector. */
  loadStrategyDebug(
    versionId: string,
    symbol: string,
    tf: Timeframe,
  ): Observable<StrategyDebug> {
    const vid = versionId.trim();
    let params = new HttpParams()
      .set('symbol', symbol)
      .set('tf', tf)
      .set('trace', '1');
    if (this.activeFromIso) {
      params = params.set('from', this.activeFromIso);
    }
    if (this.activeToIso) {
      params = params.set('to', this.activeToIso);
    }
    return this.http
      .get<{ debug?: StrategyDebug }>(
        `/api/v1/strategy-versions/${encodeURIComponent(vid)}/indicators`,
        {
          params,
          context: new HttpContext().set(SKIP_ERROR_TOAST, true),
        },
      )
      .pipe(map((res) => res.debug ?? {
        config: {
          timeframe: tf,
          initial_capital: 0,
          signal_lag_bars: 0,
          sizing_rule: '',
          segment: '',
          cost_config_version: '',
        },
        summary: { trades: 0, net_pnl: 0 },
        bars: [],
      }));
  }

  /** Trade fills beat signal conditions; old runs lose their trade artifacts. */
  private applyMarkers(): void {
    this._markers.set(
      this.tradeMarkers.length > 0 ? this.tradeMarkers : this.signalMarkers,
    );
  }

  private describeIndicatorError(err: unknown): string {
    if (typeof err === 'object' && err !== null) {
      const outer = (err as {
        error?: {
          error?: string | { message?: string; details?: { detail?: string } };
          message?: string;
          details?: { detail?: string };
        };
      }).error;
      const inner = outer?.error;
      const detail =
        (typeof inner === 'object' && inner !== null
          ? inner.details?.detail || inner.message
          : undefined) ||
        outer?.details?.detail ||
        (typeof inner === 'string' ? inner : undefined) ||
        outer?.message;
      if (typeof detail === 'string' && detail.trim()) {
        return detail;
      }
    }
    return 'Could not compute strategy indicators. Is the engine running?';
  }

  loadBacktestResults(runId: string, symbol: string): void {
    this.tradeMarkers = [];
    this.applyMarkers();
    if (!runId.trim()) {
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
        const step = TIMEFRAME_SECONDS[this.activeTf];
        const snapToBucket = (epoch: number): number =>
          step > 0 ? Math.floor(epoch / step) * step : epoch;

        const markers: TradeMarker[] = [];
        for (const [idx, t] of (res.trades ?? []).entries()) {
          const entrySide: 'BUY' | 'SELL' =
            t.side?.toUpperCase() === 'SELL' ? 'SELL' : 'BUY';
          const exitSide: 'BUY' | 'SELL' = entrySide === 'BUY' ? 'SELL' : 'BUY';
          const baseId = t.id ?? t.order_id ?? `bt-${idx}`;
          const qty = t.qty ?? 0;

          const rawEntry = t.time ?? t.entry_time ?? '';
          const entryEpoch = Math.floor(Date.parse(rawEntry) / 1000);
          if (Number.isFinite(entryEpoch) && entryEpoch > 0) {
            markers.push({
              id: `${baseId}-entry`,
              time: snapToBucket(entryEpoch),
              side: entrySide,
              price: t.price ?? t.entry_price ?? 0,
              qty,
              pnl: t.exit_time ? undefined : (t.net_pnl ?? t.pnl),
            });
          }

          if (t.exit_time) {
            const exitEpoch = Math.floor(Date.parse(t.exit_time) / 1000);
            if (Number.isFinite(exitEpoch) && exitEpoch > 0) {
              markers.push({
                id: `${baseId}-exit`,
                time: snapToBucket(exitEpoch),
                side: exitSide,
                price: t.exit_price ?? t.price ?? t.entry_price ?? 0,
                qty,
                pnl: t.net_pnl ?? t.pnl,
              });
            }
          }
        }

        this.tradeMarkers = markers;
        this.applyMarkers();

        if (markers.length > 0 && this.activeSymbol === symbol.toUpperCase()) {
          let maxMarkerTime = markers[0]!.time;
          for (const m of markers) {
            if (m.time > maxMarkerTime) maxMarkerTime = m.time;
          }
          const loaded = this._bars();
          const earliestLoaded = loaded[0]?.time;
          const latestLoaded = loaded[loaded.length - 1]?.time;
          const outsideLoaded =
            earliestLoaded === undefined ||
            latestLoaded === undefined ||
            maxMarkerTime < earliestLoaded ||
            markers[0]!.time > latestLoaded;
          if (outsideLoaded) {
            const lookbackSec = this.computeLookbackSec(this.activeTf);
            const jumpToIso = new Date((maxMarkerTime + Math.max(step, 3600)) * 1000).toISOString();
            const jumpFromIso = new Date((maxMarkerTime - lookbackSec) * 1000).toISOString();
            this.activeFromIso = jumpFromIso;
            this.activeToIso = jumpToIso;
            this.oldestLoadedIso = jumpFromIso;
            this._bars.set([]);
            this.fetchHistory(this.activeSymbol, this.activeTf, jumpFromIso, jumpToIso, this.viewSeq, true);
            if (this.activeVersionIds.length > 0) {
              this.loadStrategiesIndicators(this.activeVersionIds, this.activeSymbol, this.activeTf);
            }
          }
        }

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
    seq: number = this.viewSeq,
    gapJumped: boolean = false,
  ): void {
    this._loadingHistory.set(true);
    // The initial/backfill-refresh view is intentionally DB-only. Lazy
    // Scroll-back also prefers yfinance history with DB/Upstox fallback.
    const url =
      `/api/v1/candles/${encodeURIComponent(symbol)}` +
      `?tf=${encodeURIComponent(tf)}` +
      `&from=${encodeURIComponent(fromIso)}` +
      `&to=${encodeURIComponent(toIso)}` +
      `&source=smart`;
    this.http
      .get<CandlesApiResponse>(url, {
        context: new HttpContext().set(SKIP_ERROR_TOAST, true),
      })
      .pipe(
        catchError(() => of<CandlesApiResponse | null>(null)),
        takeUntil(this.viewAbortTrigger),
      )
      .subscribe((res) => {
        if (seq !== this.viewSeq) {
          return;
        }
        this._loadingHistory.set(false);
        this._historyLoaded.set(true);
        if (!res) {
          return;
        }
        if (this.activeSymbol !== symbol || this.activeTf !== tf) {
          return;
        }
        const candles = res.candles ?? [];
        if (candles.length === 0 && !gapJumped && res.previous_bucket_time) {
          const previousMs = Date.parse(res.previous_bucket_time);
          const toMs = Date.parse(toIso);
          if (
            Number.isFinite(previousMs) &&
            previousMs > 0 &&
            (!Number.isFinite(toMs) || previousMs < toMs)
          ) {
            const jumpToIso = new Date(previousMs).toISOString();
            const jumpFromIso = new Date(
              previousMs - this.computeLookbackSec(tf) * 1000,
            ).toISOString();
            this.activeFromIso = jumpFromIso;
            this.activeToIso = jumpToIso;
            this.oldestLoadedIso = jumpFromIso;
            if (this.activeVersionIds.length > 0) {
              this.loadStrategiesIndicators(this.activeVersionIds, symbol, tf);
            }
            this.fetchHistory(symbol, tf, jumpFromIso, jumpToIso, seq, true);
            return;
          }
        }
        const merged = mergeCandles(this._bars(), candles, {
          tf,
          allowBackfill: true,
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
        const latestBar = merged.bars[merged.bars.length - 1];
        if (latestBar && (gapJumped || res.backfill_pending)) {
          const latestMs = latestBar.time * 1000;
          const stepMs = Math.max(60_000, TIMEFRAME_SECONDS[tf] * 1000);
          if (Date.now() - latestMs > stepMs) {
            this.catchUpLatest(symbol, tf, latestMs, seq);
          }
        }
      });
  }

  /** Compare last DB bar against current time and top up from Upstox into DB (debounced). */
  private catchUpLatest(
    symbol: string,
    tf: Timeframe,
    latestMs: number,
    seq: number,
  ): void {
    if (this.catchUpTimer !== null) {
      clearTimeout(this.catchUpTimer);
    }
    this.catchUpTimer = setTimeout(() => {
      this.catchUpTimer = null;
      if (!this.isActiveView(seq)) {
        return;
      }
      const fromIso = new Date(latestMs).toISOString();
      const toIso = new Date().toISOString();
      const url =
        `/api/v1/candles/${encodeURIComponent(symbol)}` +
        `?tf=${encodeURIComponent(tf)}` +
        `&from=${encodeURIComponent(fromIso)}` +
        `&to=${encodeURIComponent(toIso)}` +
        `&source=smart&persist=true`;
      this.http
        .get<CandlesApiResponse>(url, {
          context: new HttpContext().set(SKIP_ERROR_TOAST, true),
        })
        .pipe(
          catchError(() => of<CandlesApiResponse | null>(null)),
          takeUntil(this.viewAbortTrigger),
        )
        .subscribe((res) => {
          if (!this.isActiveView(seq) || !res || !res.candles?.length) {
            return;
          }
          const merged = mergeCandles(this._bars(), res.candles, {
            tf,
            allowBackfill: true,
            fillGaps: true,
          });
          this._bars.set(merged.bars);
          this.activeToIso = toIso;
          if (this.activeVersionIds.length > 0) {
            this.loadStrategiesIndicators(this.activeVersionIds, symbol, tf, {
              preserve: true,
            });
          }
        });
    }, 1500);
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
        const merged = mergeCandles(this._bars(), frame.candles ?? [], {
          tf: this.activeTf,
          allowBackfill: true,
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
        // allowBackfill lets a closed CANDLE land on an older bucket after a
        // TICK already opened the next bucket's live bar.
        const merged = mergeCandles(
          this._bars(),
          frame.candle ? [frame.candle] : [],
          {
            tf: this.activeTf,
            allowBackfill: true,
          },
        );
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
        const ltp = frame.ltp;
        const tickSec = Math.floor(Date.parse(frame.ts) / 1000);
        if (!Number.isFinite(ltp) || !Number.isFinite(tickSec)) {
          return;
        }
        if (
          typeof frame.buy_qty === 'number' &&
          Number.isFinite(frame.buy_qty) &&
          typeof frame.sell_qty === 'number' &&
          Number.isFinite(frame.sell_qty)
        ) {
          this._orderBook.set({ buyQty: frame.buy_qty, sellQty: frame.sell_qty });
        }
        const current = this._bars();
        const last = current[current.length - 1];
        const bucketSec = bucketTimeFor(tickSec, this.activeTf);
        let tickBar: ChartBar;
        if (last && bucketSec === last.time) {
          tickBar = {
            ...last,
            high: Math.max(last.high, ltp),
            low: Math.min(last.low, ltp),
            close: ltp,
            volume: last.volume + (frame.volume ?? 0),
          };
          this._bars.set([...current.slice(0, -1), tickBar]);
        } else if (!last || bucketSec > last.time) {
          tickBar = {
            time: bucketSec,
            open: ltp,
            high: ltp,
            low: ltp,
            close: ltp,
            volume: frame.volume ?? 0,
            isFilled: false,
            isAdjusted: last?.isAdjusted ?? false,
          };
          this._bars.set([...current, tickBar]);
        } else {
          return;
        }
        this._liveUpdate.set({ bar: tickBar, isTick: true });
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
    // Cap the initial 1s window to 30 minutes; scroll-back is bounded by the
    // 35-day 1s retention floor. Intraday timeframes look back at least 7
    // calendar days (30 days for 1h/3h) so weekends and holidays still show
    // recent sessions.
    let lookbackSec = stepSec * 500;
    if (tf === '1s') {
      lookbackSec = 1800;
    } else if (tf === '1m' || tf === '3m' || tf === '5m' || tf === '10m' || tf === '15m' || tf === '30m') {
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
