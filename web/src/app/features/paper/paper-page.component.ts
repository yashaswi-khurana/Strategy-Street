import { HttpClient, HttpContext } from '@angular/common/http';
import {
  ChangeDetectionStrategy,
  Component,
  OnInit,
  computed,
  inject,
  signal,
} from '@angular/core';
import { FormsModule } from '@angular/forms';
import { RouterLink } from '@angular/router';
import { catchError, of } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { AVAILABLE_TIMEFRAMES, Timeframe } from '../../core/state/timeframe.store';
import { MetricValueComponent } from '../../shared/metric-value/metric-value.component';
import { PaperDeployment } from './paper.models';
import { PaperStore } from './paper.store';

const MIN_CAPITAL_INR = 10_000;

interface StrategyOption {
  id: string;
  label: string;
}

interface StockOption {
  id: number;
  label: string;
}

@Component({
  selector: 'app-paper-page',
  standalone: true,
  imports: [FormsModule, RouterLink, MetricValueComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="paper-layout">
      <header class="page-card paper-header">
        <div>
          <div class="title-row">
            <h1>Paper Trading Cockpit</h1>
            <span class="sim-badge" data-testid="simulated-badge">SIMULATED &mdash; PAPER TRADING</span>
          </div>
          <p class="muted">Deploy strategy versions into simulated live trading with real-time blotter &amp; risk controls.</p>
        </div>
      </header>

      <div class="paper-grid">
        <section class="page-card deployments-card">
          <h2>Deployments ({{ store.deployments().length }})</h2>

          @if (store.deployments().length === 0) {
            <div class="skeleton-panel">
              <p>No paper deployments yet. Create one using the deploy form.</p>
            </div>
          } @else {
            <div class="deployment-list" data-testid="deployments-list">
              @for (dep of store.deployments(); track dep.id) {
                <article class="dep-card">
                  <div class="dep-top">
                    <div>
                      <a class="dep-link" [routerLink]="['/paper', dep.id]">
                        <strong>{{ dep.symbol ?? 'STOCK #' + dep.stock_id }}</strong>
                      </a>
                      <span class="muted"> &middot; {{ dep.timeframe }} &middot; {{ dep.strategy_version_id }}</span>
                    </div>
                    <span class="status-chip" [attr.data-status]="dep.status">{{ dep.status }}</span>
                  </div>

                  <div class="dep-metrics">
                    <div>
                      <span class="muted">Capital</span>
                      <div><app-metric-value [value]="dep.initial_capital" kind="money" [colorize]="false" /></div>
                    </div>
                    <div>
                      <span class="muted">Equity</span>
                      <div><app-metric-value [value]="dep.current_equity" kind="money" [colorize]="false" /></div>
                    </div>
                    <div>
                      <span class="muted">Return</span>
                      <div><app-metric-value [value]="returnPct(dep)" kind="pct" /></div>
                    </div>
                    <div>
                      <span class="muted">Win Rate ({{ dep.total_trades ?? 0 }})</span>
                      <div>
                        <app-metric-value
                          [value]="(dep.total_trades ?? 0) > 0 ? (dep.win_rate_pct ?? 0) : null"
                          kind="pct"
                          [colorize]="false"
                        />
                      </div>
                    </div>
                    <svg class="sparkline" viewBox="0 0 80 24" aria-hidden="true">
                      <polyline
                        fill="none"
                        stroke="#38bdf8"
                        stroke-width="2"
                        [attr.points]="sparklinePoints(dep)"
                      />
                    </svg>
                  </div>

                  <div class="dep-actions">
                    @if (dep.status === 'DRAFT') {
                      <button
                        type="button"
                        class="btn-primary"
                        (click)="store.activate(dep.id).subscribe()"
                        data-testid="quick-activate-btn"
                      >
                        Activate
                      </button>
                    }
                    <a class="btn-secondary" [routerLink]="['/paper', dep.id]">Open Cockpit &rarr;</a>
                  </div>
                </article>
              }
            </div>
          }
        </section>

        <aside class="page-card deploy-form-card">
          <h2>Deploy Strategy</h2>
          <form class="deploy-form" (ngSubmit)="submitDeploy()">
            <label class="field">
              <span class="field-label">Strategy</span>
              <select
                name="strategyVersionId"
                class="select-input"
                [ngModel]="strategyVersionId()"
                (ngModelChange)="strategyVersionId.set($event)"
                required
              >
                @if (strategies().length === 0) {
                  <option value="">No strategies available</option>
                }
                @for (opt of strategies(); track opt.id) {
                  <option [ngValue]="opt.id">{{ opt.label }}</option>
                }
              </select>
            </label>

            <div class="two-col">
              <label class="field">
                <span class="field-label">Stock</span>
                <select
                  name="stockId"
                  class="select-input"
                  [ngModel]="stockId()"
                  (ngModelChange)="stockId.set($event)"
                  required
                >
                  @if (stocks().length === 0) {
                    <option [ngValue]="0">No stocks available</option>
                  }
                  @for (opt of stocks(); track opt.id) {
                    <option [ngValue]="opt.id">{{ opt.label }}</option>
                  }
                </select>
              </label>

              <label class="field">
                <span class="field-label">Timeframe</span>
                <select
                  name="timeframe"
                  class="select-input"
                  [ngModel]="timeframe()"
                  (ngModelChange)="timeframe.set($event)"
                >
                  @for (tf of timeframes; track tf) {
                    <option [value]="tf">{{ tf }}</option>
                  }
                </select>
              </label>
            </div>

            <label class="field">
              <span class="field-label">Initial Capital (INR, min ₹10,000)</span>
              <input
                type="number"
                name="initialCapital"
                class="text-input"
                [ngModel]="initialCapital()"
                (ngModelChange)="initialCapital.set(+$event)"
                data-testid="deploy-capital-input"
              />
              @if (capitalError()) {
                <span class="field-error" data-testid="capital-error">{{ capitalError() }}</span>
              }
            </label>

            <div class="two-col">
              <label class="field">
                <span class="field-label">Sizing Mode</span>
                <select
                  name="sizingMode"
                  class="select-input"
                  [ngModel]="sizingMode()"
                  (ngModelChange)="sizingMode.set($event)"
                >
                  <option value="fixed_capital">Fixed Capital</option>
                  <option value="pct_equity">% Equity</option>
                  <option value="fixed_qty">Fixed Qty</option>
                </select>
              </label>

              <label class="field">
                <span class="field-label">Sizing Value</span>
                <input
                  type="number"
                  name="sizingValue"
                  class="text-input"
                  [ngModel]="sizingValue()"
                  (ngModelChange)="sizingValue.set(+$event)"
                />
              </label>
            </div>

            <label class="field">
              <span class="field-label">Risk Profile</span>
              <select
                name="riskProfile"
                class="select-input"
                [ngModel]="riskProfile()"
                (ngModelChange)="riskProfile.set($event)"
              >
                <option value="conservative">Conservative (1% daily loss)</option>
                <option value="balanced">Balanced (2% daily loss)</option>
                <option value="aggressive">Aggressive (5% daily loss)</option>
              </select>
            </label>

            <label class="field">
              <span class="field-label">Stop / Target Mode</span>
              <select
                name="riskRewardMode"
                class="select-input"
                [ngModel]="riskRewardMode()"
                (ngModelChange)="setRiskRewardMode($event)"
                data-testid="deploy-rr-mode"
              >
                <option value="atr">ATR multiples (× ATR)</option>
                <option value="pct">Fixed percent (%)</option>
              </select>
            </label>

            <label class="field">
              <span class="field-label">
                {{ riskRewardMode() === 'pct' ? 'Stop Loss : Target (%)' : 'Stop Loss : Target (× ATR)' }}
              </span>
              <div class="two-col">
                <input
                  type="number"
                  name="riskAtr"
                  class="text-input"
                  min="0.1"
                  step="0.1"
                  [ngModel]="riskAtr()"
                  (ngModelChange)="riskAtr.set(+$event)"
                  [attr.aria-label]="riskRewardMode() === 'pct' ? 'Stop loss percent' : 'Stop loss multiple in ATR'"
                  data-testid="deploy-risk-atr"
                />
                <input
                  type="number"
                  name="rewardAtr"
                  class="text-input"
                  min="0.1"
                  step="0.1"
                  [ngModel]="rewardAtr()"
                  (ngModelChange)="rewardAtr.set(+$event)"
                  [attr.aria-label]="riskRewardMode() === 'pct' ? 'Target profit percent' : 'Target multiple in ATR'"
                  data-testid="deploy-reward-atr"
                />
              </div>
              @if (riskRewardMode() === 'pct') {
                <span class="field-label" data-testid="deploy-rr-pct-hint">
                  1 : 2 means 1% stop loss and 2% profit target from entry.
                </span>
              } @else {
                <span class="field-label" data-testid="deploy-rr-atr-hint">
                  0.5 : 3 means stop 0.5×ATR and target 3×ATR from entry.
                </span>
              }
            </label>

            <label class="checkbox-row">
              <input
                type="checkbox"
                name="allowShort"
                [ngModel]="allowShort()"
                (ngModelChange)="allowShort.set($event)"
                data-testid="deploy-allow-short"
              />
              <span>Allow short (SELL before BUY)</span>
            </label>

            @if (deployError()) {
              <div class="error-banner" role="alert" data-testid="deploy-error-banner">
                <span>{{ deployError() }}</span>
                @if (duplicateId()) {
                  <a class="dup-link" [routerLink]="['/paper', duplicateId()]">
                    View Existing Deployment &rarr;
                  </a>
                }
              </div>
            }

            <button
              type="submit"
              class="btn-primary"
              [disabled]="!!capitalError() || deploying()"
              data-testid="deploy-submit-btn"
            >
              {{ deploying() ? 'Deploying...' : 'Deploy (DRAFT)' }}
            </button>
          </form>
        </aside>
      </div>
    </section>
  `,
  styles: [`
    .paper-layout {
      display: flex;
      flex-direction: column;
      gap: 0.9rem;
    }
    .title-row {
      display: flex;
      align-items: center;
      gap: 0.75rem;
      flex-wrap: wrap;
    }
    .title-row h1 {
      margin: 0;
      font-size: 1.2rem;
    }
    .sim-badge {
      padding: 0.2rem 0.6rem;
      border-radius: 999px;
      font-size: 0.72rem;
      font-weight: 700;
      background: rgba(245, 158, 11, 0.18);
      border: 1px solid var(--status-degraded);
      color: #fde68a;
    }
    .paper-grid {
      display: grid;
      grid-template-columns: minmax(0, 1fr) 360px;
      gap: 0.9rem;
      align-items: start;
    }
    .deployments-card h2,
    .deploy-form-card h2 {
      margin: 0 0 0.75rem;
      font-size: 1rem;
    }
    .deployment-list {
      display: flex;
      flex-direction: column;
      gap: 0.75rem;
    }
    .dep-card {
      display: flex;
      flex-direction: column;
      gap: 0.6rem;
      padding: 0.85rem;
      border-radius: 8px;
      background: var(--bg-elevated);
      border: 1px solid var(--border-subtle);
    }
    .dep-top {
      display: flex;
      justify-content: space-between;
      align-items: center;
    }
    .dep-link {
      color: var(--text-primary);
      text-decoration: none;
    }
    .dep-metrics {
      display: grid;
      grid-template-columns: repeat(4, minmax(0, 1fr)) 84px;
      gap: 0.5rem;
      align-items: center;
      font-size: 0.82rem;
    }
    .sparkline {
      width: 80px;
      height: 24px;
    }
    .dep-actions {
      display: flex;
      gap: 0.5rem;
    }
    .status-chip {
      padding: 0.2rem 0.55rem;
      border-radius: 999px;
      font-size: 0.72rem;
      font-weight: 700;
      background: var(--bg-surface);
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
    .deploy-form {
      display: flex;
      flex-direction: column;
      gap: 0.7rem;
    }
    .two-col {
      display: grid;
      grid-template-columns: repeat(2, minmax(0, 1fr));
      gap: 0.5rem;
    }
    .two-col .text-input {
      width: 100%;
      min-width: 0;
      box-sizing: border-box;
    }
    .field {
      display: flex;
      flex-direction: column;
      gap: 0.25rem;
    }
    .field-error {
      color: var(--status-offline);
      font-size: 0.78rem;
    }
    .error-banner {
      display: flex;
      flex-direction: column;
      gap: 0.3rem;
      padding: 0.6rem;
      border-radius: 6px;
      background: rgba(239, 68, 68, 0.14);
      border: 1px solid var(--status-offline);
      font-size: 0.82rem;
    }
    .dup-link {
      color: var(--accent-primary);
      font-weight: 600;
    }
    .checkbox-row {
      display: inline-flex;
      align-items: center;
      gap: 0.5rem;
      font-size: 0.85rem;
    }
  `],
})
export class PaperPageComponent implements OnInit {
  private readonly http = inject(HttpClient);
  protected readonly store = inject(PaperStore);

  protected readonly timeframes = AVAILABLE_TIMEFRAMES;
  protected readonly strategies = signal<readonly StrategyOption[]>([]);
  protected readonly stocks = signal<readonly StockOption[]>([]);
  protected readonly strategyVersionId = signal<string>('');
  protected readonly stockId = signal<number>(0);
  protected readonly timeframe = signal<Timeframe>('5m');
  protected readonly initialCapital = signal<number>(100_000);
  protected readonly sizingMode = signal<'fixed_capital' | 'pct_equity' | 'fixed_qty'>('fixed_capital');
  protected readonly sizingValue = signal<number>(25_000);
  protected readonly riskProfile = signal<'conservative' | 'balanced' | 'aggressive'>('balanced');
  protected readonly riskRewardMode = signal<'atr' | 'pct'>('atr');
  protected readonly riskAtr = signal<number>(0.5);
  protected readonly rewardAtr = signal<number>(3);
  protected readonly allowShort = signal<boolean>(false);

  protected readonly deploying = signal<boolean>(false);
  protected readonly deployError = signal<string>('');
  protected readonly duplicateId = signal<string>('');

  protected readonly capitalError = computed(() =>
    this.initialCapital() < MIN_CAPITAL_INR
      ? `Initial capital must be at least ₹${MIN_CAPITAL_INR.toLocaleString('en-IN')}.`
      : '',
  );

  ngOnInit(): void {
    this.store.loadDeployments();
    this.loadDeployOptions();
  }

  private loadDeployOptions(): void {
    this.http
      .get<{
        strategies?: Array<{
          name: string;
          current_version: number;
          latest_version_id?: string;
        }>;
      }>('/api/v1/strategies', {
        context: new HttpContext().set(SKIP_ERROR_TOAST, true),
      })
      .pipe(catchError(() => of({ strategies: [] })))
      .subscribe((res) => {
        const options = (res.strategies ?? [])
          .filter((s) => !!s.latest_version_id)
          .map((s) => ({
            id: s.latest_version_id as string,
            label: `${s.name} (v${s.current_version})`,
          }));
        this.strategies.set(options);
        if (!options.some((o) => o.id === this.strategyVersionId())) {
          this.strategyVersionId.set(options[0]?.id ?? '');
        }
      });

    this.http
      .get<{ stocks?: Array<{ id: number; symbol: string; name?: string }> }>(
        '/api/v1/stocks',
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .pipe(catchError(() => of({ stocks: [] })))
      .subscribe((res) => {
        const options = (res.stocks ?? [])
          .filter((s) => s.id > 0)
          .map((s) => ({
            id: s.id,
            label: s.name ? `${s.symbol} — ${s.name}` : s.symbol,
          }));
        this.stocks.set(options);
        if (!options.some((o) => o.id === this.stockId())) {
          this.stockId.set(options[0]?.id ?? 0);
        }
      });
  }

  protected returnPct(dep: PaperDeployment): number | null {
    if (!dep.initial_capital) {
      return null;
    }
    return ((dep.current_equity - dep.initial_capital) / dep.initial_capital) * 100;
  }

  protected sparklinePoints(dep: PaperDeployment): string {
    const base = dep.initial_capital || 1;
    const end = dep.current_equity || base;
    const mid = (base + end) / 2;
    const vals = [base, base * 1.002, mid, end * 0.998, end];
    const min = Math.min(...vals);
    const max = Math.max(...vals);
    const span = max - min || 1;
    return vals
      .map((v, i) => {
        const x = i * 20;
        const y = 20 - ((v - min) / span) * 16;
        return `${x},${y.toFixed(1)}`;
      })
      .join(' ');
  }

  protected setRiskRewardMode(mode: 'atr' | 'pct'): void {
    this.riskRewardMode.set(mode);
    if (mode === 'pct') {
      this.riskAtr.set(1);
      this.rewardAtr.set(2);
    } else {
      this.riskAtr.set(0.5);
      this.rewardAtr.set(3);
    }
  }

  protected submitDeploy(): void {
    if (this.capitalError() || this.deploying()) {
      return;
    }
    if (!this.strategyVersionId() || !this.stockId()) {
      this.deployError.set('Select a strategy and a stock.');
      return;
    }
    this.deployError.set('');
    this.duplicateId.set('');
    this.deploying.set(true);

    const maxDailyLossPct =
      this.riskProfile() === 'conservative'
        ? 1
        : this.riskProfile() === 'aggressive'
          ? 5
          : 2;

    const risk = this.riskAtr();
    const reward = this.rewardAtr();
    const riskReward =
      Number.isFinite(risk) && risk > 0 && Number.isFinite(reward) && reward > 0
        ? `${risk}:${reward}`
        : undefined;

    this.store
      .deploy({
        strategy_version_id: this.strategyVersionId().trim(),
        stock_id: this.stockId(),
        timeframe: this.timeframe(),
        initial_capital: this.initialCapital(),
        sizing_mode: this.sizingMode(),
        sizing_value: this.sizingValue(),
        allow_short: this.allowShort(),
        risk_config: {
          max_daily_loss_pct: maxDailyLossPct,
          ...(riskReward && this.riskRewardMode() === 'pct'
            ? {
                stop_loss: { mode: 'pct', value: risk },
                take_profit: { mode: 'pct', value: reward },
              }
            : riskReward
              ? { risk_reward: riskReward }
              : {}),
        },
      })
      .subscribe((outcome) => {
        this.deploying.set(false);
        if (!outcome.ok) {
          this.deployError.set(outcome.errorMessage ?? 'Deploy failed.');
          this.duplicateId.set(outcome.duplicateDeploymentId ?? '');
        }
      });
  }
}
