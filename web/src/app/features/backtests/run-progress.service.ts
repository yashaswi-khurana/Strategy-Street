import { HttpClient, HttpContext } from '@angular/common/http';
import {
  DestroyRef,
  Injectable,
  computed,
  inject,
  signal,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { Subscription, catchError, of, timer } from 'rxjs';
import { switchMap } from 'rxjs/operators';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { BacktestRunStatus } from '../../core/api/generated/models/backtest-run-status';
import { BacktestRunStatusResponse } from '../../core/api/generated/models/backtest-run-status-response';
import { MarketStreamService } from '../../core/ws/market-stream.service';

const TERMINAL_STATUSES: ReadonlySet<BacktestRunStatus> = new Set([
  'COMPLETED',
  'COMPLETED_WITH_ERRORS',
  'FAILED',
  'CANCELLED',
]);

@Injectable()
export class RunProgressService {
  private readonly http = inject(HttpClient);
  private readonly stream = inject(MarketStreamService);
  private readonly destroyRef = inject(DestroyRef);

  private readonly _run = signal<BacktestRunStatusResponse | null>(null);
  private readonly _percent = signal<number>(0);
  private readonly _done = signal<number>(0);
  private readonly _total = signal<number>(0);
  private readonly _etaSeconds = signal<number>(0);
  private readonly _status = signal<BacktestRunStatus>('QUEUED');
  private readonly _currentSymbol = signal<string>('');
  private readonly _coverageWarnings = signal<readonly string[]>([]);

  readonly run = this._run.asReadonly();
  readonly percent = this._percent.asReadonly();
  readonly done = this._done.asReadonly();
  readonly total = this._total.asReadonly();
  readonly etaSeconds = this._etaSeconds.asReadonly();
  readonly status = this._status.asReadonly();
  readonly currentSymbol = this._currentSymbol.asReadonly();
  readonly coverageWarnings = this._coverageWarnings.asReadonly();

  readonly isTerminal = computed(() => TERMINAL_STATUSES.has(this._status()));
  readonly isDegraded = computed(
    () => !this.isTerminal() && this.stream.connectionState() !== 'live',
  );

  private activeRunId = '';
  private wsSub: Subscription | null = null;
  private pollSub: Subscription | null = null;

  constructor() {
    this.destroyRef.onDestroy(() => this.stop());
  }

  track(runId: string): void {
    this.stop();
    this.activeRunId = runId;
    this._percent.set(0);
    this._done.set(0);
    this._total.set(0);
    this._etaSeconds.set(0);
    this._status.set('QUEUED');
    this._currentSymbol.set('');
    this._coverageWarnings.set([]);

    // Fetch initial status immediately.
    this.fetchStatusOnce(runId);

    // Subscribe to WS BACKTEST_PROGRESS frames.
    this.wsSub = this.stream.frame$
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe((frame) => {
        if (frame.type !== 'BACKTEST_PROGRESS') {
          return;
        }
        const p = frame.backtest_progress;
        if (p.run_id !== this.activeRunId) {
          return;
        }
        this.applyMonotonicProgress(
          p.done,
          p.total,
          p.percent,
          p.eta_seconds,
          p.status as BacktestRunStatus,
          p.current_symbol ?? '',
        );
      });

    // Fallback REST polling every 5s whenever WS is not live.
    this.pollSub = timer(5000, 5000)
      .pipe(
        switchMap(() => {
          if (this.isTerminal() || this.stream.connectionState() === 'live') {
            return of(null);
          }
          return this.http
            .get<BacktestRunStatusResponse>(
              `/api/v1/backtests/${encodeURIComponent(this.activeRunId)}`,
              { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
            )
            .pipe(catchError(() => of(null)));
        }),
        takeUntilDestroyed(this.destroyRef),
      )
      .subscribe((res) => {
        if (res) {
          this.applyRunResponse(res);
        }
      });
  }

  cancel(): void {
    if (!this.activeRunId || this.isTerminal()) {
      return;
    }
    this.http
      .post<{ status?: BacktestRunStatus }>(
        `/api/v1/backtests/${encodeURIComponent(this.activeRunId)}/cancel`,
        {},
      )
      .subscribe({
        next: () => {
          this._status.set('CANCELLED');
          this.stopTimers();
        },
      });
  }

  setCoverageWarnings(warnings: readonly string[]): void {
    this._coverageWarnings.set(warnings);
  }

  stop(): void {
    this.activeRunId = '';
    this.stopTimers();
  }

  private stopTimers(): void {
    this.wsSub?.unsubscribe();
    this.wsSub = null;
    this.pollSub?.unsubscribe();
    this.pollSub = null;
  }

  private fetchStatusOnce(runId: string): void {
    this.http
      .get<BacktestRunStatusResponse>(
        `/api/v1/backtests/${encodeURIComponent(runId)}`,
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .pipe(catchError(() => of(null)))
      .subscribe((res) => {
        if (res && this.activeRunId === runId) {
          this.applyRunResponse(res);
        }
      });
  }

  private applyRunResponse(res: BacktestRunStatusResponse): void {
    this._run.set(res);
    this.applyMonotonicProgress(
      res.done ?? res.completed_stocks,
      res.total_stocks,
      res.percent ?? 0,
      res.eta_seconds ?? 0,
      res.status,
      '',
    );
  }

  private applyMonotonicProgress(
    done: number,
    total: number,
    percent: number,
    etaSeconds: number,
    status: BacktestRunStatus,
    currentSymbol: string,
  ): void {
    // Monotonic guard: never move progress backwards on late/duplicate frames.
    if (percent >= this._percent()) {
      this._percent.set(Math.min(100, Math.max(0, percent)));
    }
    if (done >= this._done()) {
      this._done.set(done);
    }
    if (total > 0) {
      this._total.set(total);
    }
    this._etaSeconds.set(Math.max(0, etaSeconds));
    if (currentSymbol) {
      this._currentSymbol.set(currentSymbol);
    }
    if (!this.isTerminal()) {
      this._status.set(status);
    }
    if (TERMINAL_STATUSES.has(status)) {
      this._status.set(status);
      if (status === 'COMPLETED' || status === 'COMPLETED_WITH_ERRORS') {
        this._percent.set(100);
      }
      this.stopTimers();
    }
  }
}
