import {
  AfterViewInit,
  ChangeDetectionStrategy,
  Component,
  DestroyRef,
  ElementRef,
  OnDestroy,
  ViewChild,
  effect,
  inject,
  signal,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { ActivatedRoute, RouterLink } from '@angular/router';
import { map } from 'rxjs';

import { MetricValueComponent } from '../../shared/metric-value/metric-value.component';
import { CHART_ADAPTER_FACTORY } from '../chart/chart.component';
import { ChartAdapter } from '../chart/lightweight-charts.adapter';
import { PaperStore } from './paper.store';

@Component({
  selector: 'app-paper-detail-page',
  standalone: true,
  imports: [RouterLink, MetricValueComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="paper-detail-layout">
      <header class="page-card detail-header">
        <div>
          <div class="title-row">
            <h1>Deployment <code>{{ deploymentId() }}</code></h1>
            <span class="sim-badge" data-testid="simulated-badge">SIMULATED &mdash; PAPER TRADING</span>
            @if (store.detail(); as dep) {
              <span
                class="status-chip"
                [attr.data-status]="dep.status"
                data-testid="paper-status-chip"
              >
                {{ dep.status }}
              </span>
            }
          </div>
          @if (store.detail(); as dep) {
            <p class="muted">
              {{ dep.symbol ?? 'STOCK #' + dep.stock_id }} &middot; {{ dep.timeframe }} &middot;
              <a
                class="chart-link"
                [routerLink]="['/chart']"
                [queryParams]="{ symbol: dep.symbol ?? 'TCS', tf: dep.timeframe, mode: 'paper' }"
              >
                Open Live Chart &rarr;
              </a>
            </p>
          }
        </div>

        <div class="action-bar">
          @if (store.detail(); as dep) {
            @if (dep.status === 'DRAFT') {
              <button
                type="button"
                class="btn-primary"
                [disabled]="store.isKilled() || store.actionPending()"
                (click)="store.activate(dep.id).subscribe()"
                data-testid="activate-btn"
              >
                Activate
              </button>
            }
            @if (dep.status === 'ACTIVE') {
              <button
                type="button"
                class="btn-secondary"
                [disabled]="store.isKilled() || store.actionPending()"
                (click)="store.pause(dep.id).subscribe()"
                data-testid="pause-btn"
              >
                Pause
              </button>
            }
            @if (dep.status === 'PAUSED') {
              <button
                type="button"
                class="btn-primary"
                [disabled]="store.isKilled() || store.actionPending()"
                (click)="store.resume(dep.id).subscribe()"
                data-testid="resume-btn"
              >
                Resume
              </button>
            }
            <button
              type="button"
              class="btn-danger"
              [disabled]="store.isKilled() || store.actionPending()"
              (click)="confirmKillOpen.set(true)"
              data-testid="kill-btn"
            >
              Kill Switch
            </button>
          }
          <a class="btn-secondary" routerLink="/paper">All Deployments</a>
        </div>
      </header>

      @if (confirmKillOpen()) {
        <div class="kill-confirm-banner" role="alertdialog" aria-label="Confirm Kill Switch" data-testid="kill-confirm-dialog">
          <div>
            <strong>Confirm Kill Switch:</strong>
            This will immediately flatten all open positions and permanently stop this deployment (cannot resume).
          </div>
          <div class="confirm-actions">
            <button type="button" class="btn-secondary" (click)="confirmKillOpen.set(false)">
              Cancel
            </button>
            <button
              type="button"
              class="btn-danger"
              (click)="confirmKill()"
              data-testid="confirm-kill-btn"
            >
              Confirm Kill
            </button>
          </div>
        </div>
      }

      @if (store.detail(); as dep) {
        @if (dep.status === 'PAUSED') {
          <div class="edge-banner" data-testid="paused-banner">
            Deployment is PAUSED — new signals are halted while open positions remain monitored.
          </div>
        } @else if (dep.status === 'KILLED') {
          <div class="edge-banner killed" data-testid="killed-banner">
            Deployment is KILLED — all positions flattened and actions disabled.
          </div>
        } @else if ((store.stats()?.trades ?? 0) === 0 && dep.positions.length === 0) {
          <div class="edge-banner" data-testid="warmup-banner">
            Warmup pending — waiting for closed bars and first simulated fill.
          </div>
        }

        <div class="kpi-grid">
          <div class="page-card kpi-card">
            <span class="muted">Equity</span>
            <strong class="kpi-val" data-testid="wallet-equity">
              <app-metric-value [value]="store.stats()?.equity ?? dep.wallet.equity" kind="money" [colorize]="false" />
            </strong>
            <span class="muted">Cash: <app-metric-value [value]="dep.wallet.cash" kind="money" [colorize]="false" /></span>
          </div>

          <div class="page-card kpi-card">
            <span class="muted">Realized / Unrealized</span>
            <strong class="kpi-val">
              <app-metric-value [value]="dep.wallet.realized_pnl" kind="money" />
            </strong>
            <span class="muted">Unrealized: <app-metric-value [value]="dep.wallet.unrealized_pnl" kind="money" /></span>
          </div>

          <div class="page-card kpi-card">
            <span class="muted">Day PnL (IST Session)</span>
            <strong class="kpi-val">
              <app-metric-value [value]="store.stats()?.dayPnl" kind="money" />
            </strong>
            <span class="muted">Resets at IST 09:15 boundary</span>
          </div>

          <div class="page-card kpi-card">
            <span class="muted">Live Win Rate</span>
            <strong class="kpi-val" data-testid="live-win-rate">
              <app-metric-value [value]="store.stats()?.winRatePct" kind="pct" [colorize]="false" />
            </strong>
            <span class="muted">
              Sample: {{ store.stats()?.trades ?? 0 }} trades
              @if ((store.stats()?.trades ?? 0) > 0 && (store.stats()?.trades ?? 0) < 20) {
                (low sample &lt; 20)
              }
            </span>
          </div>
        </div>

        <div class="mid-grid">
          <section class="page-card">
            <h3>Open Positions ({{ dep.positions.length }})</h3>
            @if (dep.positions.length === 0) {
              <p class="muted">No open positions.</p>
            } @else {
              <table class="data-table">
                <thead>
                  <tr>
                    <th>Side</th>
                    <th>Qty</th>
                    <th>Avg Entry</th>
                    <th>Unrealized PnL</th>
                  </tr>
                </thead>
                <tbody>
                  @for (pos of dep.positions; track pos.id) {
                    <tr>
                      <td>{{ pos.side }}</td>
                      <td>{{ pos.qty }}</td>
                      <td><app-metric-value [value]="pos.avg_entry_price" kind="money" [colorize]="false" /></td>
                      <td><app-metric-value [value]="pos.unrealized_pnl" kind="money" /></td>
                    </tr>
                  }
                </tbody>
              </table>
            }
          </section>

          <section class="page-card">
            <h3>Risk Limits &amp; Breaches</h3>
            @if (store.risk(); as risk) {
              <div class="risk-summary">
                <div>Max Daily Loss: <strong>{{ risk.limits.max_daily_loss_pct ?? 'n/a' }}%</strong></div>
                <div>Max Positions: <strong>{{ risk.limits.max_positions ?? 'n/a' }}</strong></div>
                <div>Cooldown: <strong>{{ risk.in_cooldown ? 'ACTIVE' : 'Normal' }}</strong></div>
                <div>Breaches Today: <strong>{{ risk.breaches_today.length }}</strong></div>
              </div>
            } @else {
              <p class="muted">Risk limits unavailable.</p>
            }
          </section>
        </div>

        <section class="page-card">
          <div class="equity-header-row">
            <h3>Equity &amp; Drawdown Curve</h3>
            <span class="muted">Timeframe: {{ dep.timeframe }}</span>
          </div>
          <div #equityContainer class="equity-canvas" data-testid="paper-equity-chart"></div>
        </section>

        <section class="page-card">
          <h3>Trade Blotter ({{ store.trades().length }})</h3>
          @if (store.trades().length === 0) {
            <p class="muted">No trades executed yet.</p>
          } @else {
            <table class="data-table" data-testid="paper-blotter-table">
              <thead>
                <tr>
                  <th>Time</th>
                  <th>Side</th>
                  <th>Qty</th>
                  <th>Price</th>
                  <th>Net PnL</th>
                </tr>
              </thead>
              <tbody>
                @for (t of store.trades(); track t.id) {
                  <tr [class.highlight-row]="t.isNew">
                    <td>{{ t.executed_at }}</td>
                    <td>{{ t.side }}</td>
                    <td>{{ t.qty }}</td>
                    <td><app-metric-value [value]="t.price" kind="money" [colorize]="false" /></td>
                    <td><app-metric-value [value]="t.net_pnl" kind="money" /></td>
                  </tr>
                }
              </tbody>
            </table>

            @if (store.hasMoreTrades()) {
              <button
                type="button"
                class="btn-secondary"
                (click)="store.loadTrades(dep.id, false)"
              >
                Load More Trades
              </button>
            }
          }
        </section>
      }
    </section>
  `,
  styles: [`
    .paper-detail-layout {
      display: flex;
      flex-direction: column;
      gap: 0.9rem;
    }
    .detail-header {
      display: flex;
      justify-content: space-between;
      align-items: center;
      flex-wrap: wrap;
      gap: 0.75rem;
    }
    .title-row {
      display: flex;
      align-items: center;
      gap: 0.65rem;
      flex-wrap: wrap;
    }
    .title-row h1 {
      margin: 0;
      font-size: 1.15rem;
    }
    .sim-badge {
      padding: 0.2rem 0.55rem;
      border-radius: 999px;
      font-size: 0.7rem;
      font-weight: 700;
      background: rgba(245, 158, 11, 0.18);
      border: 1px solid var(--status-degraded);
      color: #fde68a;
    }
    .status-chip {
      padding: 0.2rem 0.55rem;
      border-radius: 999px;
      font-size: 0.72rem;
      font-weight: 700;
      background: var(--bg-elevated);
      border: 1px solid var(--border-subtle);
    }
    .status-chip[data-status='ACTIVE'] {
      color: var(--status-live);
    }
    .status-chip[data-status='PAUSED'] {
      color: var(--status-degraded);
    }
    .status-chip[data-status='KILLED'] {
      color: var(--status-offline);
    }
    .action-bar {
      display: flex;
      gap: 0.5rem;
      flex-wrap: wrap;
    }
    .btn-danger {
      background: var(--status-offline);
      color: #fff;
      border: none;
      border-radius: 6px;
      padding: 0.45rem 0.85rem;
      font-size: 0.85rem;
      font-weight: 600;
      cursor: pointer;
    }
    .btn-danger:disabled {
      opacity: 0.45;
      cursor: not-allowed;
    }
    .kill-confirm-banner {
      display: flex;
      justify-content: space-between;
      align-items: center;
      gap: 1rem;
      padding: 0.85rem 1rem;
      border-radius: 8px;
      background: rgba(239, 68, 68, 0.16);
      border: 1px solid var(--status-offline);
    }
    .confirm-actions {
      display: flex;
      gap: 0.5rem;
    }
    .edge-banner {
      padding: 0.65rem 0.9rem;
      border-radius: 8px;
      background: rgba(245, 158, 11, 0.14);
      border: 1px solid var(--status-degraded);
      font-size: 0.85rem;
    }
    .edge-banner.killed {
      background: rgba(239, 68, 68, 0.14);
      border-color: var(--status-offline);
    }
    .kpi-grid {
      display: grid;
      grid-template-columns: repeat(4, minmax(0, 1fr));
      gap: 0.75rem;
    }
    .kpi-card {
      display: flex;
      flex-direction: column;
      gap: 0.3rem;
    }
    .kpi-val {
      font-size: 1.15rem;
    }
    .mid-grid {
      display: grid;
      grid-template-columns: repeat(2, minmax(0, 1fr));
      gap: 0.75rem;
    }
    .risk-summary {
      display: grid;
      grid-template-columns: repeat(2, minmax(0, 1fr));
      gap: 0.5rem;
      font-size: 0.85rem;
    }
    .equity-header-row {
      display: flex;
      justify-content: space-between;
      align-items: center;
      margin-bottom: 0.5rem;
    }
    .equity-canvas {
      width: 100%;
      height: 160px;
    }
    .data-table {
      width: 100%;
      border-collapse: collapse;
      font-size: 0.84rem;
    }
    .data-table th,
    .data-table td {
      padding: 0.45rem 0.6rem;
      border-bottom: 1px solid var(--border-subtle);
      text-align: left;
    }
    .highlight-row {
      background: rgba(56, 189, 248, 0.18);
      transition: background 1s ease;
    }
    .chart-link {
      color: var(--accent-primary);
    }
  `],
})
export class PaperDetailPageComponent implements AfterViewInit, OnDestroy {
  private readonly route = inject(ActivatedRoute);
  private readonly destroyRef = inject(DestroyRef);
  private readonly adapterFactory = inject(CHART_ADAPTER_FACTORY);
  protected readonly store = inject(PaperStore);

  protected readonly deploymentId = signal<string>('');
  protected readonly confirmKillOpen = signal<boolean>(false);

  @ViewChild('equityContainer')
  private equityContainer?: ElementRef<HTMLElement>;

  private adapter: ChartAdapter | null = null;
  private mounted = signal<boolean>(false);

  constructor() {
    this.route.paramMap
      .pipe(
        map((p) => p.get('id') ?? ''),
        takeUntilDestroyed(this.destroyRef),
      )
      .subscribe((id) => {
        this.deploymentId.set(id);
        if (id) {
          this.store.loadDetail(id);
        }
      });

    effect(() => {
      const points = this.store.equityCurve();
      if (this.mounted() && this.adapter) {
        this.adapter.setEquityCurve(points);
      }
    });
  }

  ngAfterViewInit(): void {
    const el = this.equityContainer?.nativeElement;
    if (el) {
      this.adapter = this.adapterFactory();
      this.adapter.mount(el, el, {});
      this.mounted.set(true);
    }
  }

  ngOnDestroy(): void {
    this.mounted.set(false);
    this.adapter?.destroy();
    this.adapter = null;
  }

  protected confirmKill(): void {
    const id = this.deploymentId();
    if (!id) {
      return;
    }
    this.store.kill(id).subscribe({
      next: () => this.confirmKillOpen.set(false),
      error: () => this.confirmKillOpen.set(false),
    });
  }
}
