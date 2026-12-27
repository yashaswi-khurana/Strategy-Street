import { HttpClient, HttpContext } from '@angular/common/http';
import {
  ChangeDetectionStrategy,
  Component,
  OnInit,
  computed,
  effect,
  inject,
  input,
  signal,
} from '@angular/core';
import { FormsModule } from '@angular/forms';
import { Router } from '@angular/router';
import { catchError, of } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { StartBacktestResponse } from '../../core/api/generated/models/start-backtest-response';
import { UNIVERSE_CLUB_GROUPS, UniverseClub } from '../../core/data/universes.generated';
import { StockStore } from '../../core/state/stock.store';
import { AVAILABLE_TIMEFRAMES, Timeframe } from '../../core/state/timeframe.store';
import { StrategyParams } from './params-editor.component';

type UniverseMode = 'selected' | 'all' | 'sectors' | 'symbols' | 'club' | 'holdings';
type BacktestEngine = 'default' | 'bar-by-bar' | 'backtrader' | 'zipline';
type BacktestProduct = 'investment' | 'intraday';

interface SavedStrategyOption {
  id: string;
  name: string;
  current_version: number;
  latest_version_id?: string;
}

@Component({
  selector: 'app-run-backtest-panel',
  standalone: true,
  imports: [FormsModule],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <form class="backtest-panel" (ngSubmit)="submit()">
      <h3>Run Backtest</h3>

      <label class="field">
        <span class="field-label">Strategy</span>
        <select
          class="select-input"
          name="selectedVersionId"
          [ngModel]="effectiveVersionId() ?? ''"
          (ngModelChange)="onStrategySelect($event)"
          data-testid="backtest-strategy-select"
        >
          <option value="">-- Select a saved strategy --</option>
          @for (s of strategies(); track s.id) {
            @if (s.latest_version_id) {
              <option [value]="s.latest_version_id">
                {{ s.name }} (v{{ s.current_version }})
              </option>
            }
          }
        </select>
      </label>

      @if (!effectiveVersionId()) {
        <p class="hint-text" data-testid="backtest-strategy-required-hint">
          Save this strategy or choose a saved strategy above to run a backtest.
        </p>
      }

      <div class="bt-grid">
        <label class="field">
          <span class="field-label">Timeframe</span>
          <select
            class="select-input"
            name="timeframe"
            [ngModel]="timeframe()"
            (ngModelChange)="timeframe.set($event)"
          >
            @for (tf of timeframes; track tf) {
              <option [value]="tf">{{ tf }}</option>
            }
          </select>
        </label>

        <label class="field">
          <span class="field-label">Engine</span>
          <select
            class="select-input"
            name="engine"
            [ngModel]="engine()"
            (ngModelChange)="engine.set($event)"
            data-testid="backtest-engine-select"
          >
            @for (e of engines; track e.value) {
              <option [value]="e.value">{{ e.label }}</option>
            }
          </select>
        </label>

        <label class="field">
          <span class="field-label">Mode</span>
          <select
            class="select-input"
            name="product"
            [ngModel]="product()"
            (ngModelChange)="product.set($event)"
            data-testid="backtest-product-select"
          >
            <option value="investment">Investment (delivery)</option>
            <option value="intraday">Intraday (MIS)</option>
          </select>
        </label>

        <label class="field">
          <span class="field-label">Stop / Target Mode</span>
          <select
            class="select-input"
            name="riskRewardMode"
            [ngModel]="riskRewardMode()"
            (ngModelChange)="setRiskRewardMode($event)"
            data-testid="backtest-rr-mode"
          >
            <option value="atr">ATR multiples (× ATR)</option>
            <option value="pct">Fixed percent (%)</option>
          </select>
        </label>

        <label class="field">
          <span class="field-label">
            {{ riskRewardMode() === 'pct' ? 'Stop Loss : Target (%)' : 'Stop Loss : Target (× ATR)' }}
          </span>
          <div class="rr-row">
            <input
              type="number"
              name="riskAtr"
              class="text-input"
              min="0.1"
              step="0.1"
              [ngModel]="riskAtr()"
              (ngModelChange)="riskAtr.set(+$event)"
              [attr.aria-label]="riskRewardMode() === 'pct' ? 'Stop loss percent' : 'Stop loss multiple in ATR'"
              data-testid="backtest-risk-atr"
            />
            <span>:</span>
            <input
              type="number"
              name="rewardAtr"
              class="text-input"
              min="0.1"
              step="0.1"
              [ngModel]="rewardAtr()"
              (ngModelChange)="rewardAtr.set(+$event)"
              [attr.aria-label]="riskRewardMode() === 'pct' ? 'Target profit percent' : 'Target multiple in ATR'"
              data-testid="backtest-reward-atr"
            />
          </div>
          @if (riskRewardMode() === 'pct') {
            <p class="hint-text" data-testid="backtest-rr-pct-hint">
              1 : 2 means 1% stop loss and 2% profit target from entry.
            </p>
          } @else {
            <p class="hint-text" data-testid="backtest-rr-atr-hint">
              0.5 : 3 means stop 0.5×ATR and target 3×ATR from entry.
            </p>
          }
        </label>

        <label class="field">
          <span class="field-label">From</span>
          <input
            type="date"
            name="from"
            class="text-input"
            [ngModel]="fromDate()"
            (ngModelChange)="fromDate.set($event)"
            required
          />
        </label>

        <label class="field">
          <span class="field-label">To</span>
          <input
            type="date"
            name="to"
            class="text-input"
            [ngModel]="toDate()"
            (ngModelChange)="toDate.set($event)"
            required
          />
        </label>

        <label class="field">
          <span class="field-label">Universe</span>
          <select
            class="select-input"
            name="universeMode"
            [ngModel]="universeMode()"
            (ngModelChange)="universeMode.set($event)"
          >
            <option value="selected">Selected Stock ({{ stockStore.symbol() }})</option>
            <option value="holdings">My Holdings ({{ holdingsSymbols().length }})</option>
            <option value="symbols">Specific Symbols</option>
            <option value="sectors">By Sector IDs</option>
            <option value="club">Index / Sector Club</option>
            <option value="all">All Active Stocks</option>
          </select>
        </label>
      </div>

      @if (universeMode() === 'club') {
        <label class="field">
          <span class="field-label">
            Club @if (selectedClub(); as club) { ({{ club.symbols.length }} stocks) }
          </span>
          <select
            class="select-input"
            name="clubId"
            data-testid="backtest-club-select"
            [ngModel]="selectedClubId()"
            (ngModelChange)="selectedClubId.set($event)"
          >
            @for (group of clubGroups; track group.category) {
              <optgroup [label]="group.category">
                @for (club of group.clubs; track club.id) {
                  <option [value]="club.id">{{ club.name }} ({{ club.symbols.length }})</option>
                }
              </optgroup>
            }
          </select>
        </label>
      }

      @if (universeMode() === 'symbols') {
        <label class="field">
          <span class="field-label">Symbols (comma-separated)</span>
          <input
            type="text"
            name="symbolsCsv"
            class="text-input"
            [ngModel]="symbolsCsv()"
            (ngModelChange)="symbolsCsv.set($event)"
            placeholder="TCS, INFY, RELIANCE"
          />
        </label>
      }

      @if (universeMode() === 'sectors') {
        <label class="field">
          <span class="field-label">Sector IDs (comma-separated)</span>
          <input
            type="text"
            name="sectorsCsv"
            class="text-input"
            [ngModel]="sectorsCsv()"
            (ngModelChange)="sectorsCsv.set($event)"
            placeholder="1, 2"
          />
        </label>
      }

      @if (product() === 'intraday') {
        <p class="hint-text" data-testid="intraday-hint">
          Intraday opens shorts on SELL signals and squares off every position on
          the day's last bar. Same-day settlement, no overnight holds.
        </p>
      }

      <label class="checkbox-row">
        <input
          type="checkbox"
          name="allowPartial"
          [ngModel]="allowPartial()"
          (ngModelChange)="allowPartial.set($event)"
        />
        <span>Allow partial universe results</span>
      </label>

      <button
        type="submit"
        class="btn-primary"
        [disabled]="!effectiveVersionId() || submitting()"
        data-testid="run-backtest-btn"
      >
        {{ submitting() ? 'Starting...' : 'Run Backtest' }}
      </button>
    </form>
  `,
  styles: [`
    .backtest-panel {
      display: flex;
      flex-direction: column;
      gap: 0.75rem;
      padding: 0.9rem;
      border-radius: 8px;
      background: var(--bg-elevated);
      border: 1px solid var(--border-subtle);
    }
    .backtest-panel h3 {
      margin: 0;
      font-size: 0.95rem;
    }
    .bt-grid {
      display: grid;
      grid-template-columns: repeat(2, minmax(0, 1fr));
      gap: 0.5rem;
    }
    .rr-row {
      display: grid;
      grid-template-columns: minmax(0, 1fr) auto minmax(0, 1fr);
      align-items: center;
      gap: 0.35rem;
    }
    .rr-row .text-input {
      width: 100%;
      min-width: 0;
      box-sizing: border-box;
      padding-left: 0.45rem;
      padding-right: 0.45rem;
    }
    .field {
      display: flex;
      flex-direction: column;
      gap: 0.25rem;
    }
    .hint-text {
      margin: 0;
      font-size: 0.78rem;
      color: var(--text-muted, #94a3b8);
    }
    .checkbox-row {
      display: inline-flex;
      align-items: center;
      gap: 0.5rem;
      font-size: 0.85rem;
    }
  `],
})
export class RunBacktestPanelComponent implements OnInit {
  private readonly http = inject(HttpClient);
  private readonly router = inject(Router);
  protected readonly stockStore = inject(StockStore);

  readonly strategyVersionId = input<string | null>(null);
  readonly params = input<StrategyParams>({});

  protected readonly strategies = signal<readonly SavedStrategyOption[]>([]);
  protected readonly selectedVersionId = signal<string | null>(null);
  protected readonly effectiveVersionId = computed(
    () => this.selectedVersionId() ?? this.strategyVersionId(),
  );

  protected readonly timeframes = AVAILABLE_TIMEFRAMES;
  protected readonly timeframe = signal<Timeframe>('5m');
  protected readonly engines: readonly { value: BacktestEngine; label: string }[] = [
    { value: 'default', label: 'Default (vectorized)' },
    { value: 'bar-by-bar', label: 'Bar-by-bar (event-driven)' },
    { value: 'backtrader', label: 'Backtrader' },
    { value: 'zipline', label: 'Zipline' },
  ];
  protected readonly engine = signal<BacktestEngine>('default');
  protected readonly product = signal<BacktestProduct>('investment');
  protected readonly riskRewardMode = signal<'atr' | 'pct'>('atr');
  protected readonly riskAtr = signal<number>(0.5);
  protected readonly rewardAtr = signal<number>(3);
  protected readonly fromDate = signal<string>('2026-01-01');
  protected readonly toDate = signal<string>('2026-11-29');
  protected readonly universeMode = signal<UniverseMode>('selected');
  protected readonly clubGroups = UNIVERSE_CLUB_GROUPS;
  protected readonly selectedClubId = signal<string>('nifty200');
  protected readonly selectedClub = computed<UniverseClub | null>(() => {
    for (const group of UNIVERSE_CLUB_GROUPS) {
      for (const club of group.clubs) {
        if (club.id === this.selectedClubId()) return club;
      }
    }
    return UNIVERSE_CLUB_GROUPS[0]?.clubs[0] ?? null;
  });
  protected readonly symbolsCsv = signal<string>('TCS, INFY');
  protected readonly holdingsSymbols = signal<readonly string[]>([]);
  protected readonly sectorsCsv = signal<string>('1');
  protected readonly allowPartial = signal<boolean>(true);
  protected readonly submitting = signal<boolean>(false);

  constructor() {
    effect(
      () => {
        const parentVer = this.strategyVersionId();
        if (parentVer) {
          this.selectedVersionId.set(parentVer);
          this.loadStrategies();
        }
      },
      { allowSignalWrites: true },
    );
  }

  ngOnInit(): void {
    this.loadStrategies();
    this.loadHoldingSymbols();
  }

  private loadStrategies(): void {
    this.http
      .get<{ strategies?: SavedStrategyOption[] }>('/api/v1/strategies', {
        context: new HttpContext().set(SKIP_ERROR_TOAST, true),
      })
      .pipe(catchError(() => of({ strategies: [] })))
      .subscribe((res) => this.strategies.set(res.strategies ?? []));
  }

  private loadHoldingSymbols(): void {
    this.http
      .get<{ holdings?: Array<{ symbol?: string }> }>(
        '/api/v1/portfolio/holdings',
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .pipe(catchError(() => of({ holdings: [] })))
      .subscribe((res) => {
        const seen = new Set<string>();
        const symbols: string[] = [];
        for (const holding of res.holdings ?? []) {
          const symbol = holding.symbol?.trim().toUpperCase();
          if (!symbol || seen.has(symbol)) continue;
          seen.add(symbol);
          symbols.push(symbol);
        }
        this.holdingsSymbols.set(symbols);
      });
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

  protected onStrategySelect(versionId: string): void {
    this.selectedVersionId.set(versionId || null);
  }

  protected submit(): void {
    const versionId = this.effectiveVersionId();
    if (!versionId || this.submitting()) {
      return;
    }

    const mode = this.universeMode();
    let symbols: string[] | undefined;
    if (mode === 'selected') {
      symbols = [this.stockStore.symbol()];
    } else if (mode === 'club') {
      symbols = [...(this.selectedClub()?.symbols ?? [])];
      if (symbols.length === 0) {
        return;
      }
    } else if (mode === 'symbols') {
      symbols = this.symbolsCsv()
        .split(',')
        .map((s) => s.trim().toUpperCase())
        .filter(Boolean);
    } else if (mode === 'holdings') {
      symbols = [...this.holdingsSymbols()];
      if (symbols.length === 0) {
        return;
      }
    }
    const sectorIds =
      mode === 'sectors'
        ? this.sectorsCsv()
            .split(',')
            .map((s) => Number(s.trim()))
            .filter((n) => Number.isInteger(n) && n > 0)
        : undefined;

    const risk = this.riskAtr();
    const reward = this.rewardAtr();
    const riskReward =
      Number.isFinite(risk) && risk > 0 && Number.isFinite(reward) && reward > 0
        ? `${risk}:${reward}`
        : undefined;

    this.submitting.set(true);
    this.http
      .post<StartBacktestResponse>('/api/v1/backtests/run', {
        strategy_version_id: versionId,
        timeframe: this.timeframe(),
        engine: this.engine(),
        from: `${this.fromDate()}T00:00:00Z`,
        to: `${this.toDate()}T23:59:59Z`,
        allow_partial: this.allowPartial(),
        params: {
          ...this.params(),
          product: this.product(),
          ...(riskReward
            ? { risk_reward: riskReward, risk_reward_mode: this.riskRewardMode() }
            : {}),
        },
        ...(symbols ? { symbols } : {}),
        ...(sectorIds ? { sector_ids: sectorIds } : {}),
      })
      .subscribe({
        next: (res) => {
          this.submitting.set(false);
          void this.router.navigate(['/backtests', res.run_id]);
        },
        error: () => {
          this.submitting.set(false);
        },
      });
  }
}
