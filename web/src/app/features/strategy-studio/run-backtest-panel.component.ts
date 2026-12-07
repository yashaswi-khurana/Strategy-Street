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
import { StockStore } from '../../core/state/stock.store';
import { AVAILABLE_TIMEFRAMES, Timeframe } from '../../core/state/timeframe.store';
import { StrategyParams } from './params-editor.component';

type UniverseMode = 'selected' | 'all' | 'sectors' | 'symbols';
type BacktestEngine = 'default' | 'bar-by-bar' | 'backtrader' | 'zipline';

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
          <span class="field-label">Initial capital (INR)</span>
          <input
            type="number"
            min="1"
            class="text-input"
            name="initialCapital"
            [ngModel]="initialCapital()"
            (ngModelChange)="initialCapital.set(+$event)"
            data-testid="backtest-capital"
          />
        </label>

        <label class="field">
          <span class="field-label">RL weight (0–1)</span>
          <input
            type="number"
            min="0"
            max="1"
            step="0.05"
            class="text-input"
            name="rlWeight"
            [ngModel]="rlWeight()"
            (ngModelChange)="rlWeight.set(+$event)"
            data-testid="backtest-rl-weight"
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
            <option value="symbols">Specific Symbols</option>
            <option value="sectors">By Sector IDs</option>
            <option value="all">All Active Stocks</option>
          </select>
        </label>
      </div>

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
  protected readonly fromDate = signal<string>('2026-01-01');
  protected readonly toDate = signal<string>('2026-11-29');
  protected readonly universeMode = signal<UniverseMode>('selected');
  protected readonly symbolsCsv = signal<string>('TCS, INFY');
  protected readonly sectorsCsv = signal<string>('1');
  protected readonly allowPartial = signal<boolean>(true);
  protected readonly initialCapital = signal<number>(100000);
  protected readonly rlWeight = signal<number>(0.5);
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
  }

  private loadStrategies(): void {
    this.http
      .get<{ strategies?: SavedStrategyOption[] }>('/api/v1/strategies', {
        context: new HttpContext().set(SKIP_ERROR_TOAST, true),
      })
      .pipe(catchError(() => of({ strategies: [] })))
      .subscribe((res) => this.strategies.set(res.strategies ?? []));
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
    } else if (mode === 'symbols') {
      symbols = this.symbolsCsv()
        .split(',')
        .map((s) => s.trim().toUpperCase())
        .filter(Boolean);
    }
    const sectorIds =
      mode === 'sectors'
        ? this.sectorsCsv()
            .split(',')
            .map((s) => Number(s.trim()))
            .filter((n) => Number.isInteger(n) && n > 0)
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
        capital: this.initialCapital(),
        rl_weight: this.rlWeight(),
        rl_learning: true,
        params: this.params(),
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
