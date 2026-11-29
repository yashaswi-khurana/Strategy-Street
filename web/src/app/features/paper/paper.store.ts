import { HttpClient, HttpContext, HttpErrorResponse } from '@angular/common/http';
import {
  DestroyRef,
  Injectable,
  computed,
  inject,
  signal,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { Observable, catchError, map, of, tap, throwError } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { ListPaperDeploymentsResponse } from '../../core/api/generated/models/list-paper-deployments-response';
import { UiStore } from '../../core/state/ui.store';
import { Frame } from '../../core/ws/frames';
import { MarketStreamService } from '../../core/ws/market-stream.service';
import { EquityPoint } from '../chart/chart.models';
import {
  DeployPaperRequest,
  PaperDeployment,
  PaperDeploymentDetail,
  PaperEquityCurveResponse,
  PaperRiskSummary,
  PaperStatsSnapshot,
  PaperStatus,
  PaperTrade,
  PaperTradesPage,
} from './paper.models';

const MAX_BLOTTER_ROWS = 200;

export interface DeployOutcome {
  ok: boolean;
  deployment?: PaperDeployment;
  duplicateDeploymentId?: string;
  errorMessage?: string;
}

@Injectable({ providedIn: 'root' })
export class PaperStore {
  private readonly http = inject(HttpClient);
  private readonly stream = inject(MarketStreamService);
  private readonly uiStore = inject(UiStore);
  private readonly destroyRef = inject(DestroyRef);

  private readonly _deployments = signal<readonly PaperDeployment[]>([]);
  private readonly _detail = signal<PaperDeploymentDetail | null>(null);
  private readonly _stats = signal<PaperStatsSnapshot | null>(null);
  private readonly _risk = signal<PaperRiskSummary | null>(null);
  private readonly _trades = signal<readonly PaperTrade[]>([]);
  private readonly _nextCursor = signal<string>('');
  private readonly _hasMoreTrades = signal<boolean>(false);
  private readonly _equityCurve = signal<readonly EquityPoint[]>([]);
  private readonly _actionPending = signal<boolean>(false);

  readonly deployments = this._deployments.asReadonly();
  readonly detail = this._detail.asReadonly();
  readonly stats = this._stats.asReadonly();
  readonly risk = this._risk.asReadonly();
  readonly trades = this._trades.asReadonly();
  readonly hasMoreTrades = this._hasMoreTrades.asReadonly();
  readonly equityCurve = this._equityCurve.asReadonly();
  readonly actionPending = this._actionPending.asReadonly();

  readonly isKilled = computed(() => this._detail()?.status === 'KILLED');

  private pendingStatsPatch: PaperStatsSnapshot | null = null;
  private statsRafId: number | null = null;

  constructor() {
    this.stream.frame$
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe((frame) => this.handleFrame(frame));

    this.destroyRef.onDestroy(() => {
      if (this.statsRafId !== null && typeof cancelAnimationFrame !== 'undefined') {
        cancelAnimationFrame(this.statsRafId);
      }
    });
  }

  loadDeployments(): void {
    this.http
      .get<ListPaperDeploymentsResponse>('/api/v1/paper-trading/deployments', {
        context: new HttpContext().set(SKIP_ERROR_TOAST, true),
      })
      .pipe(catchError(() => of<ListPaperDeploymentsResponse>({ deployments: [] })))
      .subscribe((res) => this._deployments.set(res.deployments ?? []));
  }

  loadDetail(id: string, tf = '5m'): void {
    this.http
      .get<PaperDeploymentDetail>(
        `/api/v1/paper-trading/deployments/${encodeURIComponent(id)}`,
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .pipe(catchError(() => of(null)))
      .subscribe((detail) => {
        this._detail.set(detail);
        if (detail) {
          const totalTrades = detail.total_trades ?? 0;
          this._stats.set({
            deploymentId: detail.id,
            equity: detail.wallet?.equity ?? detail.current_equity,
            winRatePct: totalTrades > 0 ? (detail.win_rate_pct ?? 0) : null,
            trades: totalTrades,
            dayPnl:
              (detail.wallet?.realized_pnl ?? 0) +
              (detail.wallet?.unrealized_pnl ?? 0),
          });
          if (detail.symbol) {
            this.stream.watch(detail.symbol, detail.timeframe || tf);
          }
        }
      });

    this.loadRisk(id);
    this.loadTrades(id, true);
    this.loadEquityCurve(id, tf);
  }

  loadRisk(id: string): void {
    this.http
      .get<PaperRiskSummary>(
        `/api/v1/paper-trading/deployments/${encodeURIComponent(id)}/risk`,
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .pipe(catchError(() => of(null)))
      .subscribe((risk) => this._risk.set(risk));
  }

  loadTrades(id: string, reset = false): void {
    const cursor = reset ? '' : this._nextCursor();
    const qs = cursor ? `?cursor=${encodeURIComponent(cursor)}&limit=50` : '?limit=50';
    this.http
      .get<PaperTradesPage>(
        `/api/v1/paper-trading/deployments/${encodeURIComponent(id)}/trades${qs}`,
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .pipe(
        catchError(() =>
          of<PaperTradesPage>({ trades: [], has_more: false }),
        ),
      )
      .subscribe((page) => {
        const incoming = page.trades ?? [];
        if (reset) {
          this._trades.set(incoming.slice(0, MAX_BLOTTER_ROWS));
        } else {
          const existingIds = new Set(this._trades().map((t) => t.id));
          const merged = [
            ...this._trades(),
            ...incoming.filter((t) => !existingIds.has(t.id)),
          ];
          this._trades.set(merged.slice(0, MAX_BLOTTER_ROWS));
        }
        this._nextCursor.set(page.next_cursor ?? '');
        this._hasMoreTrades.set(Boolean(page.has_more));
      });
  }

  loadEquityCurve(id: string, tf = '5m'): void {
    this.http
      .get<PaperEquityCurveResponse>(
        `/api/v1/paper-trading/deployments/${encodeURIComponent(id)}/equity-curve?tf=${encodeURIComponent(tf)}`,
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .pipe(catchError(() => of<PaperEquityCurveResponse>({ points: [] })))
      .subscribe((res) => {
        const mapped: EquityPoint[] = (res.points ?? [])
          .map((p) => {
            const time =
              typeof p.time === 'number'
                ? p.time
                : Math.floor(Date.parse(p.time) / 1000);
            if (!Number.isFinite(time) || time <= 0) {
              return null;
            }
            return {
              time,
              equity: p.equity,
              drawdownPct: p.drawdown_pct ?? 0,
            };
          })
          .filter((p): p is EquityPoint => p !== null);
        this._equityCurve.set(mapped);
      });
  }

  deploy(req: DeployPaperRequest): Observable<DeployOutcome> {
    return this.http
      .post<PaperDeployment>('/api/v1/paper-trading/deploy', req, {
        context: new HttpContext().set(SKIP_ERROR_TOAST, true),
      })
      .pipe(
        tap((dep) => {
          this._deployments.update((list) => [dep, ...list]);
        }),
        map((dep) => ({ ok: true, deployment: dep })),
        catchError((err: unknown) => {
          if (err instanceof HttpErrorResponse && err.status === 409) {
            const body = err.error as Record<string, unknown> | null;
            const errObj = body?.['error'] as Record<string, unknown> | undefined;
            const details = errObj?.['details'] as Record<string, unknown> | undefined;
            const existingId =
              typeof details?.['existing_deployment_id'] === 'string'
                ? details['existing_deployment_id']
                : '';
            return of<DeployOutcome>({
              ok: false,
              duplicateDeploymentId: existingId,
              errorMessage:
                typeof errObj?.['message'] === 'string'
                  ? errObj['message']
                  : 'An active paper deployment already exists for this strategy and symbol.',
            });
          }
          return of<DeployOutcome>({
            ok: false,
            errorMessage: 'Failed to create paper deployment.',
          });
        }),
      );
  }

  activate(id: string): Observable<boolean> {
    return this.optimisticTransition(id, 'activate', 'ACTIVE');
  }

  pause(id: string): Observable<boolean> {
    return this.optimisticTransition(id, 'pause', 'PAUSED');
  }

  resume(id: string): Observable<boolean> {
    return this.optimisticTransition(id, 'resume', 'ACTIVE');
  }

  /**
   * Kill is never optimistic — waits for server confirmation before disabling actions.
   */
  kill(id: string): Observable<boolean> {
    this._actionPending.set(true);
    return this.http
      .post<PaperDeployment>(
        `/api/v1/paper-trading/deployments/${encodeURIComponent(id)}/kill`,
        {},
      )
      .pipe(
        tap(() => {
          this._actionPending.set(false);
          this.patchStatus(id, 'KILLED');
          this.uiStore.showToast({
            severity: 'info',
            message: 'Paper deployment killed and open positions flattened.',
          });
        }),
        map(() => true),
        catchError((err: unknown) => {
          this._actionPending.set(false);
          return throwError(() => err);
        }),
      );
  }

  private optimisticTransition(
    id: string,
    action: 'activate' | 'pause' | 'resume',
    targetStatus: PaperStatus,
  ): Observable<boolean> {
    const prevDetail = this._detail();
    const prevList = this._deployments();
    this.patchStatus(id, targetStatus);
    this._actionPending.set(true);

    return this.http
      .post<PaperDeployment>(
        `/api/v1/paper-trading/deployments/${encodeURIComponent(id)}/${action}`,
        {},
      )
      .pipe(
        tap(() => this._actionPending.set(false)),
        map(() => true),
        catchError(() => {
          // Rollback on server error
          this._actionPending.set(false);
          this._detail.set(prevDetail);
          this._deployments.set(prevList);
          return of(false);
        }),
      );
  }

  private patchStatus(id: string, status: PaperStatus): void {
    this._detail.update((d) => (d && d.id === id ? { ...d, status } : d));
    this._deployments.update((list) =>
      list.map((d) => (d.id === id ? { ...d, status } : d)),
    );
  }

  private handleFrame(frame: Frame): void {
    if (frame.type === 'PAPER_STATS') {
      const p = frame.paper_stats;
      const snapshot: PaperStatsSnapshot = {
        deploymentId: p.deployment_id,
        equity: p.equity,
        winRatePct: p.trades > 0 ? p.win_rate_pct : null,
        trades: p.trades,
        dayPnl: p.day_pnl,
      };
      this.scheduleStatsPatch(snapshot);
      return;
    }

    if (frame.type === 'TRADE') {
      const detail = this._detail();
      if (!detail || detail.status === 'PAUSED' || detail.status === 'KILLED') {
        return;
      }
      if (detail.symbol && frame.stock.toUpperCase() !== detail.symbol.toUpperCase()) {
        return;
      }
      const tradeId = frame.trade.order_id;
      const existing = this._trades();
      if (existing.some((t) => t.id === tradeId || t.order_id === tradeId)) {
        return;
      }
      const newTrade: PaperTrade = {
        id: tradeId,
        deployment_id: detail.id,
        order_id: frame.trade.order_id,
        symbol: frame.stock,
        side: frame.trade.side.toUpperCase() === 'SELL' ? 'SELL' : 'BUY',
        qty: frame.trade.qty,
        price: frame.trade.price,
        executed_at: frame.ts,
        isNew: true,
      };
      this._trades.set([newTrade, ...existing].slice(0, MAX_BLOTTER_ROWS));
      setTimeout(() => {
        this._trades.update((rows) =>
          rows.map((r) => (r.id === tradeId ? { ...r, isNew: false } : r)),
        );
      }, 1500);
      return;
    }

    if (frame.type === 'ERROR' && frame.error.code.toLowerCase().includes('risk')) {
      this.uiStore.showToast({
        severity: 'error',
        code: frame.error.code,
        message: frame.error.message,
      });
    }
  }

  private scheduleStatsPatch(snapshot: PaperStatsSnapshot): void {
    this.pendingStatsPatch = snapshot;
    if (this.statsRafId !== null) {
      return;
    }
    const apply = () => {
      this.statsRafId = null;
      const next = this.pendingStatsPatch;
      this.pendingStatsPatch = null;
      if (!next) {
        return;
      }
      if (this._detail()?.id === next.deploymentId) {
        this._stats.set(next);
      }
      this._deployments.update((list) =>
        list.map((d) =>
          d.id === next.deploymentId
            ? {
                ...d,
                current_equity: next.equity,
                win_rate_pct: next.winRatePct ?? undefined,
                total_trades: next.trades,
              }
            : d,
        ),
      );
    };

    if (typeof requestAnimationFrame === 'undefined') {
      apply();
    } else {
      this.statsRafId = requestAnimationFrame(apply);
    }
  }
}
