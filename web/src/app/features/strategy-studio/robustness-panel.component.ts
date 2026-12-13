import { HttpClient, HttpContext, HttpParams } from '@angular/common/http';
import {
  ChangeDetectionStrategy,
  Component,
  computed,
  inject,
  input,
  signal,
} from '@angular/core';
import { FormsModule } from '@angular/forms';
import { catchError, of } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { AVAILABLE_TIMEFRAMES, Timeframe } from '../../core/state/timeframe.store';
import { StrategyParams } from './params-editor.component';
import {
  EquityBandPoint,
  MetricMap,
  ParamValue,
  RobustnessReport,
  SensitivityCell,
  SensitivityMarginal,
} from './robustness.models';

type SplitMode = 'chronological' | 'rolling';

interface HeatRow {
  y: ParamValue;
  cells: { x: ParamValue; cell: SensitivityCell | null }[];
}

interface FanPaths {
  outer: string;
  inner: string;
  median: string;
  zeroY: number;
}

function round4(value: number): number {
  return Math.round(value * 10000) / 10000;
}

/** Three-point sweep around a numeric parameter (v-30%, v, v+30%). */
function sweepValues(value: number): number[] {
  if (Number.isInteger(value)) {
    const low = Math.max(1, Math.round(value * 0.7));
    const high = Math.max(low + 1, Math.round(value * 1.3));
    return Array.from(new Set([low, value, high]));
  }
  return Array.from(new Set([round4(value * 0.8), value, round4(value * 1.2)]));
}

/** True when the parameter is read by the strategy code (`params["x"]` / params.x). */
function paramReferenced(key: string, code: string): boolean {
  const escaped = key.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  return new RegExp(`["']${escaped}["']|\\.${escaped}\\b`).test(code);
}

function suggestGridText(params: StrategyParams, code: string): string {
  const numeric = Object.entries(params)
    .filter(([, value]) => typeof value === 'number' && Number.isFinite(value))
    .sort(([a], [b]) => a.localeCompare(b));
  // Saved versions can carry params the code no longer reads (for example
  // stale ema_fast/ema_slow keys). Sweep only referenced ones when we can tell.
  const referenced = code.trim()
    ? numeric.filter(([key]) => paramReferenced(key, code))
    : [];
  const chosen = (referenced.length > 0 ? referenced : numeric).slice(0, 2);
  if (chosen.length === 0) {
    const fallback = Object.entries(params)
      .sort(([a], [b]) => a.localeCompare(b))
      .filter(([key]) => !code.trim() || paramReferenced(key, code))
      .slice(0, 1);
    return fallback
      .map(([key, value]) => `${key}=${String(value)}`)
      .join('\n');
  }
  return chosen
    .map(([key, value]) => `${key}=${sweepValues(value as number).join(',')}`)
    .join('\n');
}

function coerceScalar(raw: string): ParamValue {
  const value = raw.trim();
  if (value.toLowerCase() === 'true') {
    return true;
  }
  if (value.toLowerCase() === 'false') {
    return false;
  }
  const asNumber = Number(value);
  return value !== '' && Number.isFinite(asNumber) ? asNumber : value;
}

function parseGrid(text: string): Record<string, ParamValue[]> {
  const grid: Record<string, ParamValue[]> = {};
  for (const rawLine of text.split('\n')) {
    const line = rawLine.trim();
    if (!line || line.startsWith('#')) {
      continue;
    }
    const eq = line.indexOf('=');
    if (eq <= 0) {
      throw new Error(`Bad grid line "${line}"; expected key=v1,v2`);
    }
    const key = line.slice(0, eq).trim();
    const values = line
      .slice(eq + 1)
      .split(',')
      .map(coerceScalar)
      .filter((v) => v !== '');
    if (!values.length) {
      throw new Error(`Grid parameter "${key}" has no values`);
    }
    grid[key] = values;
  }
  if (Object.keys(grid).length === 0) {
    throw new Error('Enter at least one parameter line, e.g. ema_fast=7,9,11');
  }
  return grid;
}

@Component({
  selector: 'app-robustness-panel',
  standalone: true,
  imports: [FormsModule],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="page-card robustness-panel" aria-label="Walk-forward robustness">
      <h3>Walk-forward &amp; Robustness</h3>

      @if (!versionId()) {
        <p class="hint-text" data-testid="robustness-save-hint">
          Save the strategy first to run walk-forward validation.
        </p>
      }

      <div class="r-grid">
        <label class="field">
          <span class="field-label">Symbol</span>
          <input
            class="text-input"
            name="symbol"
            [ngModel]="symbol()"
            (ngModelChange)="symbol.set($event.toUpperCase())"
            data-testid="robustness-symbol"
          />
        </label>

        <label class="field">
          <span class="field-label">Timeframe</span>
          <select
            class="select-input"
            name="tf"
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
          <input type="date" class="text-input" name="from" [ngModel]="fromDate()" (ngModelChange)="fromDate.set($event)" />
        </label>

        <label class="field">
          <span class="field-label">To</span>
          <input type="date" class="text-input" name="to" [ngModel]="toDate()" (ngModelChange)="toDate.set($event)" />
        </label>

        <label class="field">
          <span class="field-label">Folds</span>
          <input type="number" min="1" max="10" class="text-input" name="folds" [ngModel]="folds()" (ngModelChange)="folds.set(+$event)" />
        </label>

        <label class="field">
          <span class="field-label">In-sample %</span>
          <input type="number" min="10" max="95" class="text-input" name="isPct" [ngModel]="isPct()" (ngModelChange)="isPct.set(+$event)" />
        </label>

        <label class="field">
          <span class="field-label">IS window</span>
          <select class="select-input" name="mode" [ngModel]="mode()" (ngModelChange)="mode.set($event)">
            <option value="chronological">Anchored (expanding)</option>
            <option value="rolling">Rolling (fixed)</option>
          </select>
        </label>

        <label class="field">
          <span class="field-label">Capital (INR)</span>
          <input type="number" min="1" class="text-input" name="capital" [ngModel]="capital()" (ngModelChange)="capital.set(+$event)" />
        </label>

        <label class="field">
          <span class="field-label">Monte Carlo iterations</span>
          <input type="number" min="100" max="5000" step="100" class="text-input" name="iterations" [ngModel]="iterations()" (ngModelChange)="iterations.set(+$event)" />
        </label>
      </div>

      <label class="field">
        <span class="field-label">Parameter grid (one line per parameter: key=v1,v2)</span>
        <textarea
          class="text-input grid-input"
          rows="4"
          name="grid"
          [ngModel]="effectiveGridText()"
          (ngModelChange)="onGridChange($event)"
          data-testid="robustness-grid"
        ></textarea>
      </label>

      @if (error()) {
        <p class="error-text" role="alert" data-testid="robustness-error">{{ error() }}</p>
      }

      <p class="hint-text">
        First run over a cold date range may ask you to retry while market data
        is prepared. Warm sweeps finish in a few seconds.
      </p>

      <button
        type="button"
        class="btn-primary"
        [disabled]="!versionId() || running()"
        (click)="run()"
        data-testid="run-robustness-btn"
      >
        {{ running() ? 'Running sweep… (may take a minute)' : 'Run Robustness' }}
      </button>

      @if (report()) {
        <button type="button" class="btn-secondary" (click)="open.set(true)" data-testid="view-robustness-btn">
          View last report
        </button>
      }
    </section>

    @if (open()) {
      <div class="modal-backdrop" (click)="open.set(false)" data-testid="robustness-backdrop">
        <section
          class="modal-panel"
          role="dialog"
          aria-modal="true"
          aria-label="Robustness report"
          data-testid="robustness-modal"
          (click)="$event.stopPropagation()"
        >
          @if (report(); as r) {
            <header class="modal-header">
              <div>
                <h2>Walk-forward &amp; Robustness</h2>
                <p class="muted">
                  {{ r.symbol }} · {{ r.timeframe }} · {{ r.walkforward.num_folds }} folds ·
                  IS {{ (r.walkforward.is_pct * 100).toFixed(0) }}% ·
                  {{ r.elapsed_ms }} ms
                </p>
              </div>
              <button type="button" class="close-btn" aria-label="Close robustness report" (click)="open.set(false)">
                &times;
              </button>
            </header>

            <div class="summary-row">
              <span class="badge" [class.bad]="r.walkforward.overfit_flag" [class.good]="!r.walkforward.overfit_flag" data-testid="overfit-badge">
                {{ r.walkforward.overfit_flag ? 'Overfit warning' : 'No degradation flag' }}
              </span>
              <span class="chip">Median IS Sharpe {{ fmt(r.walkforward.summary.median_is_sharpe) }}</span>
              <span class="chip">Median OOS Sharpe {{ fmt(r.walkforward.summary.median_oos_sharpe) }}</span>
              <span class="chip">OOS trades {{ r.walkforward.summary.total_oos_trades ?? '—' }}</span>
              <span class="chip">Best: {{ paramLabel(r.best_params) }}</span>
            </div>

            <section class="block">
              <h3>Walk-forward selection (best on IS, judged on OOS)</h3>
              <div class="summary-row">
                <span class="chip">Stability {{ pct(r.selection_summary.stability) }}</span>
                <span class="chip">
                  Median selected OOS {{ r.selection_summary.metric }}
                  {{ fmt(r.selection_summary.median_oos_metric) }}
                </span>
                <span class="chip">Selected OOS PnL ₹{{ fmt(r.selection_summary.total_oos_net_pnl) }}</span>
                <span class="chip">Most common: {{ paramLabel(r.selection_summary.most_common_params) }}</span>
              </div>
              <div class="table-wrap">
                <table class="fold-table">
                  <thead>
                    <tr>
                      <th>Fold</th>
                      <th class="params">Chosen on IS</th>
                      <th>IS {{ r.selection_summary.metric }}</th>
                      <th class="oos">OOS {{ r.selection_summary.metric }}</th>
                      <th class="oos">OOS PnL</th>
                      <th class="oos">OOS window</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (row of r.selection; track $index) {
                      <tr>
                        <td>{{ row.fold + 1 }}</td>
                        <td class="params">{{ paramLabel(row.params) }}</td>
                        <td>{{ fmt(metricValue(row.is_metrics, r.selection_summary.metric)) }}</td>
                        <td class="oos">{{ fmt(metricValue(row.oos_metrics, r.selection_summary.metric)) }}</td>
                        <td class="oos" [class.pos]="(row.oos_metrics?.net_pnl ?? 0) > 0" [class.neg]="(row.oos_metrics?.net_pnl ?? 0) < 0">
                          ₹{{ fmt(row.oos_metrics?.net_pnl) }}
                        </td>
                        <td class="oos">{{ dateLabel(row.oos_from) }} → {{ dateLabel(row.oos_to) }}</td>
                      </tr>
                    }
                  </tbody>
                </table>
              </div>
            </section>

            <section class="block">
              <h3>Out-of-sample folds</h3>
              <div class="table-wrap">
                <table class="fold-table">
                  <thead>
                    <tr>
                      <th>Fold</th>
                      <th class="params">Params</th>
                      <th>In-sample</th>
                      <th class="oos">Out-of-sample</th>
                      <th>IS Sharpe</th>
                      <th class="oos">OOS Sharpe</th>
                      <th>Degradation</th>
                      <th class="oos">OOS PnL</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (fold of r.walkforward.folds; track $index) {
                      <tr>
                        <td>{{ fold.fold + 1 }}</td>
                        <td class="params">{{ paramLabel(fold.params) }}</td>
                        <td>{{ dateLabel(fold.is_from) }} → {{ dateLabel(fold.is_to) }}</td>
                        <td class="oos">{{ dateLabel(fold.oos_from) }} → {{ dateLabel(fold.oos_to) }}</td>
                        <td>{{ fmt(fold.is_metrics?.sharpe) }}</td>
                        <td class="oos">{{ fmt(fold.oos_metrics?.sharpe) }}</td>
                        <td [class.warn]="(fold.degradation ?? 1) < 0.5">{{ fmt(fold.degradation) }}</td>
                        <td class="oos" [class.pos]="(fold.oos_metrics?.net_pnl ?? 0) > 0" [class.neg]="(fold.oos_metrics?.net_pnl ?? 0) < 0">
                          ₹{{ fmt(fold.oos_metrics?.net_pnl) }}
                        </td>
                      </tr>
                    }
                  </tbody>
                </table>
              </div>
              <p class="muted small">
                One row per grid combination per fold. Identical metrics across
                rows mean the varied parameters do not affect this strategy.
              </p>
            </section>

            <section class="block">
              <h3>Parameter sensitivity (OOS {{ r.sensitivity.metric }})</h3>
              @if (heatmap(); as heat) {
                <div class="heatmap" [style.grid-template-columns]="'4.5rem repeat(' + heat.xValues.length + ', minmax(3.5rem, 1fr))'">
                  <span class="heat-corner">{{ r.sensitivity.y_param }} \\ {{ r.sensitivity.x_param }}</span>
                  @for (x of heat.xValues; track x) {
                    <span class="heat-axis">{{ x }}</span>
                  }
                  @for (row of heat.rows; track row.y) {
                    <span class="heat-axis row-label">{{ row.y }}</span>
                    @for (cell of row.cells; track cell.x) {
                      <span
                        class="heat-cell"
                        [style.background]="heatStyle(cell.cell, heat.scale).background"
                        [title]="cellTitle(cell.cell)"
                      >{{ fmt(cell.cell?.oos) }}</span>
                    }
                  }
                </div>
                <p class="muted small">Cell values are mean OOS {{ r.sensitivity.metric }} across folds. Green is better; grey means no finite value.</p>
              } @else if (r.sensitivity.kind === 'line') {
                <ul class="line-list">
                  @for (point of r.sensitivity.points ?? []; track point.value) {
                    <li>
                      <span class="line-label">{{ r.sensitivity.param }}={{ point.value }}</span>
                      <span class="line-bar"><i [style.width.%]="barWidth(point.oos)"></i></span>
                      <span class="line-value">{{ fmt(point.oos) }}</span>
                    </li>
                  }
                </ul>
              } @else if (r.sensitivity.kind === 'marginal') {
                @for (entry of marginalEntries(); track entry[0]) {
                  <h4 class="marginal-title">{{ entry[0] }}</h4>
                  <ul class="line-list">
                    @for (point of entry[1]; track point.value) {
                      <li>
                        <span class="line-label">{{ point.value }}</span>
                        <span class="line-bar"><i [style.width.%]="barWidth(point.oos)"></i></span>
                        <span class="line-value">{{ fmt(point.oos) }}</span>
                      </li>
                    }
                  </ul>
                }
              } @else {
                <p class="muted">No varying numeric parameters in the grid.</p>
              }
            </section>

            <section class="block">
              <h3>Trade-sequence bootstrap</h3>
              @if (r.bootstrap.trades > 0 && r.bootstrap.net_pnl) {
                <div class="summary-row">
                  <span class="chip" data-testid="bootstrap-pop">P(profit) {{ pct(r.bootstrap.probability_of_profit) }}</span>
                  <span class="chip">Net PnL p5 ₹{{ fmt(r.bootstrap.net_pnl?.p5) }} → p95 ₹{{ fmt(r.bootstrap.net_pnl?.p95) }}</span>
                  <span class="chip">Median ₹{{ fmt(r.bootstrap.net_pnl?.p50) }}</span>
                  <span class="chip">Worst drawdown {{ fmt(r.bootstrap.max_drawdown_pct?.worst) }}%</span>
                  <span class="chip">{{ r.bootstrap.trades }} OOS trades × {{ r.bootstrap.iterations }} resamples</span>
                </div>
                @if (fan(); as f) {
                  <svg class="fan-chart" viewBox="0 0 640 180" role="img" aria-label="Bootstrapped equity percentile band">
                    <line x1="10" [attr.y1]="f.zeroY" x2="630" [attr.y2]="f.zeroY" class="zero-line" />
                    <path [attr.d]="f.outer" class="band outer" />
                    <path [attr.d]="f.inner" class="band inner" />
                    <path [attr.d]="f.median" class="median-line" />
                  </svg>
                  <p class="muted small">Fan shows p5–p95 (outer) and p25–p75 (inner) cumulative net PnL across resampled OOS trade orders.</p>
                }
              } @else {
                <p class="muted">The best configuration produced no out-of-sample trades, so there is nothing to resample.</p>
              }
            </section>
          }
        </section>
      </div>
    }
  `,
  styles: [`
    .robustness-panel {
      display: flex;
      flex-direction: column;
      gap: 0.6rem;
      padding: 0.9rem;
      background: var(--bg-elevated);
      border: 1px solid var(--border-subtle);
      border-radius: 8px;
    }
    .robustness-panel h3 {
      margin: 0;
      font-size: 0.95rem;
    }
    .r-grid {
      display: grid;
      grid-template-columns: repeat(2, minmax(0, 1fr));
      gap: 0.45rem;
    }
    .field {
      display: flex;
      flex-direction: column;
      gap: 0.25rem;
    }
    .hint-text,
    .muted {
      margin: 0;
      font-size: 0.78rem;
      color: var(--text-muted, #94a3b8);
    }
    .error-text {
      margin: 0;
      font-size: 0.78rem;
      color: #f87171;
    }
    .grid-input {
      font-family: monospace;
      font-size: 0.78rem;
      resize: vertical;
    }
    .modal-backdrop {
      position: fixed;
      inset: 0;
      z-index: 200;
      display: flex;
      align-items: center;
      justify-content: center;
      padding: 1rem;
      background: rgba(5, 8, 15, 0.78);
      backdrop-filter: blur(8px);
    }
    .modal-panel {
      width: min(1080px, 96vw);
      max-height: 90vh;
      overflow: auto;
      padding: 1rem 1.15rem 1.5rem;
      border-radius: 12px;
      border: 1px solid var(--border-subtle);
      background: var(--bg-canvas);
      box-shadow: 0 28px 70px rgba(0, 0, 0, 0.65);
    }
    .modal-header {
      display: flex;
      justify-content: space-between;
      gap: 1rem;
      align-items: flex-start;
    }
    .modal-header h2 {
      margin: 0 0 0.2rem;
      font-size: 1.1rem;
    }
    .close-btn {
      background: transparent;
      border: 1px solid var(--border-subtle);
      color: var(--text-primary);
      border-radius: 8px;
      width: 30px;
      height: 30px;
      cursor: pointer;
      font-size: 1rem;
    }
    .summary-row {
      display: flex;
      flex-wrap: wrap;
      gap: 0.4rem;
      margin: 0.8rem 0;
    }
    .badge,
    .chip {
      font-size: 0.74rem;
      padding: 0.2rem 0.55rem;
      border-radius: 999px;
      border: 1px solid var(--border-subtle);
      background: var(--bg-elevated);
    }
    .badge.good {
      color: #4ade80;
      border-color: rgba(74, 222, 128, 0.4);
    }
    .badge.bad {
      color: #f87171;
      border-color: rgba(248, 113, 113, 0.5);
    }
    .block {
      margin-top: 1rem;
    }
    .block h3 {
      margin: 0 0 0.5rem;
      font-size: 0.9rem;
    }
    .table-wrap {
      overflow-x: auto;
    }
    .fold-table {
      width: 100%;
      border-collapse: collapse;
      font-size: 0.76rem;
      font-variant-numeric: tabular-nums;
    }
    .fold-table th,
    .fold-table td {
      padding: 0.35rem 0.5rem;
      text-align: right;
      border-bottom: 1px solid var(--border-subtle);
      white-space: nowrap;
    }
    .fold-table th:first-child,
    .fold-table td:first-child {
      text-align: left;
    }
    .fold-table th.oos,
    .fold-table td.oos {
      background: rgba(56, 189, 248, 0.06);
      color: #7dd3fc;
    }
    .fold-table th.params,
    .fold-table td.params {
      text-align: left;
      font-family: monospace;
      color: var(--text-secondary);
    }
    .pos {
      color: #4ade80;
    }
    .neg {
      color: #f87171;
    }
    .warn {
      color: #fbbf24;
    }
    .heatmap {
      display: grid;
      gap: 3px;
      align-items: stretch;
      max-width: 100%;
      overflow-x: auto;
    }
    .heat-axis {
      font-size: 0.72rem;
      color: var(--text-secondary);
      text-align: center;
      align-self: center;
    }
    .heat-axis.row-label {
      text-align: right;
      padding-right: 0.3rem;
    }
    .heat-corner {
      font-size: 0.68rem;
      color: var(--text-secondary);
      align-self: end;
      padding-right: 0.3rem;
    }
    .heat-cell {
      min-height: 1.9rem;
      display: flex;
      align-items: center;
      justify-content: center;
      border-radius: 5px;
      font-size: 0.74rem;
      font-variant-numeric: tabular-nums;
      color: var(--text-primary);
    }
    .line-list {
      list-style: none;
      margin: 0;
      padding: 0;
      display: flex;
      flex-direction: column;
      gap: 0.3rem;
    }
    .line-list li {
      display: grid;
      grid-template-columns: 8rem minmax(0, 1fr) 4rem;
      gap: 0.5rem;
      align-items: center;
      font-size: 0.76rem;
    }
    .line-label {
      color: var(--text-secondary);
      white-space: nowrap;
    }
    .line-bar {
      display: block;
      height: 10px;
      border-radius: 5px;
      background: rgba(148, 163, 184, 0.16);
      overflow: hidden;
    }
    .line-bar i {
      display: block;
      height: 100%;
      background: var(--accent-primary);
    }
    .line-value {
      text-align: right;
      font-variant-numeric: tabular-nums;
    }
    .marginal-title {
      margin: 0.6rem 0 0.3rem;
      font-size: 0.78rem;
      color: var(--text-secondary);
    }
    .fan-chart {
      width: 100%;
      height: auto;
      margin-top: 0.5rem;
      border: 1px solid var(--border-subtle);
      border-radius: 8px;
      background: var(--bg-elevated);
    }
    .zero-line {
      stroke: rgba(148, 163, 184, 0.4);
      stroke-dasharray: 4 4;
      stroke-width: 1;
    }
    .band.outer {
      fill: rgba(56, 189, 248, 0.16);
    }
    .band.inner {
      fill: rgba(56, 189, 248, 0.28);
    }
    .median-line {
      fill: none;
      stroke: #38bdf8;
      stroke-width: 2;
    }
    .small {
      font-size: 0.72rem;
    }
  `],
})
export class RobustnessPanelComponent {
  private readonly http = inject(HttpClient);

  readonly versionId = input<string | null>(null);
  readonly params = input<StrategyParams>({});
  readonly code = input<string>('');

  protected readonly timeframes = AVAILABLE_TIMEFRAMES;
  protected readonly symbol = signal<string>('TCS');
  protected readonly timeframe = signal<Timeframe>('5m');
  private readonly now = new Date();
  protected readonly toDate = signal<string>(this.now.toISOString().slice(0, 10));
  protected readonly fromDate = signal<string>(
    new Date(this.now.getFullYear(), this.now.getMonth(), this.now.getDate() - 90)
      .toISOString()
      .slice(0, 10),
  );
  protected readonly folds = signal<number>(4);
  protected readonly isPct = signal<number>(70);
  protected readonly mode = signal<SplitMode>('chronological');
  protected readonly capital = signal<number>(100000);
  protected readonly iterations = signal<number>(500);
  protected readonly gridText = signal<string>('');
  protected readonly gridTouched = signal<boolean>(false);
  protected readonly effectiveGridText = computed<string>(() =>
    this.gridTouched() ? this.gridText() : suggestGridText(this.params(), this.code()),
  );
  protected readonly running = signal<boolean>(false);
  protected readonly error = signal<string>('');
  protected readonly report = signal<RobustnessReport | null>(null);
  protected readonly open = signal<boolean>(false);

  protected readonly heatmap = computed<{
    xValues: ParamValue[];
    rows: HeatRow[];
    scale: number;
  } | null>(() => {
    const sensitivity = this.report()?.sensitivity;
    const xValues = sensitivity?.x_values;
    const yValues = sensitivity?.y_values;
    if (!sensitivity || sensitivity.kind !== 'heatmap' || !xValues || !yValues) {
      return null;
    }
    const key = (value: ParamValue | undefined): string => JSON.stringify(value);
    const lookup = new Map<string, SensitivityCell>();
    let scale = 0;
    for (const cell of sensitivity.cells) {
      lookup.set(`${key(cell.x)}|${key(cell.y)}`, cell);
      if (cell.oos !== null && Number.isFinite(cell.oos)) {
        scale = Math.max(scale, Math.abs(cell.oos));
      }
    }
    return {
      xValues,
      scale: Math.max(scale, 0.1),
      rows: yValues.map((y) => ({
        y,
        cells: xValues.map((x) => ({
          x,
          cell: lookup.get(`${key(x)}|${key(y)}`) ?? null,
        })),
      })),
    };
  });

  protected readonly fan = computed<FanPaths | null>(() => {
    const points = this.report()?.bootstrap.equity_band ?? [];
    if (points.length < 2) {
      return null;
    }
    const width = 640;
    const height = 180;
    const pad = 10;
    const last = points[points.length - 1];
    const maxStep = last ? last.step : 1;
    const values = points.flatMap((p) => [p.p5, p.p95, 0]);
    let min = Math.min(...values);
    let max = Math.max(...values);
    if (min === max) {
      min -= 1;
      max += 1;
    }
    const x = (step: number): number => pad + (step / Math.max(maxStep, 1)) * (width - 2 * pad);
    const y = (value: number): number => height - pad - ((value - min) / (max - min)) * (height - 2 * pad);
    const forward = (get: (p: EquityBandPoint) => number): string[] =>
      points.map((p) => `${x(p.step).toFixed(1)},${y(get(p)).toFixed(1)}`);
    const closed = (upper: (p: EquityBandPoint) => number, lower: (p: EquityBandPoint) => number): string =>
      `M${forward(upper).join(' L')} L${forward(lower).reverse().join(' L')} Z`;
    return {
      outer: closed((p) => p.p95, (p) => p.p5),
      inner: closed((p) => p.p75, (p) => p.p25),
      median: `M${forward((p) => p.p50).join(' L')}`,
      zeroY: y(0),
    };
  });

  protected readonly marginalEntries = computed<readonly [string, SensitivityMarginal[]][]>(
    () => Object.entries(this.report()?.sensitivity.marginals ?? {}),
  );

  protected onGridChange(value: string): void {
    this.gridTouched.set(true);
    this.gridText.set(value);
  }

  protected run(): void {
    const versionId = (this.versionId() ?? '').trim();
    if (!versionId || this.running()) {
      return;
    }
    let grid: Record<string, ParamValue[]>;
    try {
      grid = parseGrid(this.effectiveGridText());
    } catch (err) {
      this.error.set(err instanceof Error ? err.message : 'Invalid parameter grid');
      return;
    }
    const params = new HttpParams()
      .set('symbol', this.symbol().trim().toUpperCase())
      .set('tf', this.timeframe())
      .set('from', `${this.fromDate()}T00:00:00Z`)
      .set('to', `${this.toDate()}T23:59:59Z`)
      .set('grid', JSON.stringify(grid))
      .set('folds', String(this.folds()))
      .set('is_pct', String(this.isPct() / 100))
      .set('mode', this.mode())
      .set('capital', String(this.capital()))
      .set('iterations', String(this.iterations()))
      .set('seed', '7');

    this.running.set(true);
    this.error.set('');
    this.http
      .get<RobustnessReport>(
        `/api/v1/strategy-versions/${encodeURIComponent(versionId)}/robustness`,
        { params, context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .pipe(catchError((err: unknown) => {
        this.error.set(this.describeError(err));
        return of(null);
      }))
      .subscribe((report) => {
        this.running.set(false);
        if (report) {
          this.report.set(report);
          this.open.set(true);
        }
      });
  }

  protected heatStyle(
    cell: SensitivityCell | null,
    scale: number,
  ): { background: string } {
    const value = cell?.oos;
    if (value === null || value === undefined || !Number.isFinite(value)) {
      return { background: 'rgba(148, 163, 184, 0.12)' };
    }
    const alpha = 0.15 + 0.55 * Math.min(1, Math.abs(value) / scale);
    return {
      background:
        value >= 0
          ? `rgba(34, 197, 94, ${alpha.toFixed(3)})`
          : `rgba(239, 68, 68, ${alpha.toFixed(3)})`,
    };
  }

  protected cellTitle(cell: SensitivityCell | null): string {
    if (!cell) {
      return 'No run';
    }
    return `${this.paramLabel(cell.params)} · IS ${this.fmt(cell.is)} · OOS ${this.fmt(cell.oos)} · PnL ₹${this.fmt(cell.oos_net_pnl)}`;
  }

  protected barWidth(value: number | null): number {
    const values = (this.report()?.sensitivity.cells ?? [])
      .map((cell) => Math.abs(cell.oos ?? 0))
      .concat(0.001);
    const max = Math.max(...values);
    return value === null || !Number.isFinite(value)
      ? 0
      : Math.min(100, (Math.abs(value) / max) * 100);
  }

  protected paramLabel(params: Record<string, ParamValue>): string {
    return Object.entries(params)
      .map(([key, value]) => `${key}=${value}`)
      .join(', ');
  }

  protected metricValue(metrics: MetricMap | null, metric: string): number | null {
    const value = metrics?.[metric];
    return typeof value === 'number' && Number.isFinite(value) ? value : null;
  }

  protected dateLabel(iso: string | undefined): string {
    return iso ? iso.slice(0, 10) : '—';
  }

  protected fmt(value: number | null | undefined, digits = 2): string {
    return value === null || value === undefined || !Number.isFinite(value)
      ? '—'
      : value.toFixed(digits);
  }

  protected pct(value: number | null | undefined): string {
    return value === null || value === undefined || !Number.isFinite(value)
      ? '—'
      : `${(value * 100).toFixed(0)}%`;
  }

  private describeError(err: unknown): string {
    if (typeof err === 'object' && err !== null) {
      const body = (err as {
        error?: { error?: unknown; message?: string; details?: { detail?: string } };
      }).error;
      const inner = body?.error;
      const detail =
        (typeof inner === 'object' && inner !== null
          ? (inner as { message?: string }).message
          : undefined) ||
        body?.details?.detail ||
        (typeof inner === 'string' ? inner : undefined) ||
        body?.message;
      if (typeof detail === 'string' && detail.trim()) {
        return detail;
      }
    }
    return 'Could not run robustness. Is the engine running?';
  }
}
