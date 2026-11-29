import { HttpClient } from '@angular/common/http';
import {
  ChangeDetectionStrategy,
  Component,
  inject,
  input,
  signal,
} from '@angular/core';
import { FormsModule } from '@angular/forms';
import { Router } from '@angular/router';

import { StartBacktestResponse } from '../../core/api/generated/models/start-backtest-response';
import { AVAILABLE_TIMEFRAMES, Timeframe } from '../../core/state/timeframe.store';
import { StrategyParams } from './params-editor.component';

type UniverseMode = 'all' | 'sectors' | 'symbols';

@Component({
  selector: 'app-run-backtest-panel',
  standalone: true,
  imports: [FormsModule],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <form class="backtest-panel" (ngSubmit)="submit()">
      <h3>Run Backtest</h3>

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
            <option value="all">All NIFTY 500</option>
            <option value="sectors">By Sector IDs</option>
            <option value="symbols">Specific Symbols</option>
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
        [disabled]="!strategyVersionId() || submitting()"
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
    .checkbox-row {
      display: inline-flex;
      align-items: center;
      gap: 0.5rem;
      font-size: 0.85rem;
    }
  `],
})
export class RunBacktestPanelComponent {
  private readonly http = inject(HttpClient);
  private readonly router = inject(Router);

  readonly strategyVersionId = input<string | null>(null);
  readonly params = input<StrategyParams>({});

  protected readonly timeframes = AVAILABLE_TIMEFRAMES;
  protected readonly timeframe = signal<Timeframe>('5m');
  protected readonly fromDate = signal<string>('2026-01-01');
  protected readonly toDate = signal<string>('2026-11-29');
  protected readonly universeMode = signal<UniverseMode>('all');
  protected readonly symbolsCsv = signal<string>('TCS, INFY');
  protected readonly sectorsCsv = signal<string>('1');
  protected readonly allowPartial = signal<boolean>(true);
  protected readonly submitting = signal<boolean>(false);

  protected submit(): void {
    const versionId = this.strategyVersionId();
    if (!versionId || this.submitting()) {
      return;
    }

    const mode = this.universeMode();
    const symbols =
      mode === 'symbols'
        ? this.symbolsCsv()
            .split(',')
            .map((s) => s.trim().toUpperCase())
            .filter(Boolean)
        : undefined;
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
        from: `${this.fromDate()}T00:00:00Z`,
        to: `${this.toDate()}T23:59:59Z`,
        allow_partial: this.allowPartial(),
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
