import {
  ChangeDetectionStrategy,
  Component,
  computed,
  input,
  signal,
} from '@angular/core';
import { FormsModule } from '@angular/forms';

export type MlMode = 'intraday' | 'long_term';
export type SizingPolicy = 'fixed_capital' | 'pct_equity' | 'confidence_scaled';
export type StopPolicyName = 'fixed' | 'atr' | 'probabilistic';

export interface MlConfig {
  mode: MlMode;
  capital: number;
  maxPositions: number;
  confidenceThreshold: number;
  sizingPolicy: SizingPolicy;
  stopPolicy: StopPolicyName;
  addOnEnabled: boolean;
  addOnMaxSteps: number;
  addOnMaxExposurePct: number;
  modelVersion: string;
}

export interface MetricPair {
  netPnl: number;
  sharpe: number | null;
  maxDrawdownPct: number;
}

export interface CalibrationBucket {
  label: string;
  count: number;
  meanConfidence: number;
  winRate: number;
  expectancy: number;
}

export interface ReliabilityPoint {
  lower: number;
  upper: number;
  confidence: number;
  winRate: number;
  count: number;
}

export interface StopExplanation {
  price: number;
  distancePct: number;
  probabilityStopHit: number;
  maxLossAmount: number;
}

export interface MlResults {
  baseline: MetricPair;
  ml: MetricPair;
  buckets: readonly CalibrationBucket[];
  reliability: readonly ReliabilityPoint[];
  stopCalibration: { predicted: number; realized: number };
  riskOfRuin: Readonly<Record<string, number>>;
  worstCaseLossPct: number;
  stop: StopExplanation;
}

export const DEFAULT_ML_CONFIG: MlConfig = {
  mode: 'intraday',
  capital: 10000,
  maxPositions: 5,
  confidenceThreshold: 0.55,
  sizingPolicy: 'confidence_scaled',
  stopPolicy: 'probabilistic',
  addOnEnabled: false,
  addOnMaxSteps: 2,
  addOnMaxExposurePct: 0.25,
  modelVersion: '',
};

const STORAGE_KEY = 'ss_ml_configs_v1';

export function validateMlConfig(config: MlConfig): string[] {
  const errors: string[] = [];
  if (!Number.isFinite(config.capital) || config.capital <= 0) {
    errors.push('Capital must be greater than zero.');
  }
  if (
    !Number.isInteger(config.maxPositions) ||
    config.maxPositions < 1 ||
    config.maxPositions > 50
  ) {
    errors.push('Max positions must be an integer between 1 and 50.');
  }
  if (
    !Number.isFinite(config.confidenceThreshold) ||
    config.confidenceThreshold < 0 ||
    config.confidenceThreshold > 1
  ) {
    errors.push('Confidence threshold must be between 0 and 1.');
  }
  if (config.addOnEnabled) {
    if (
      !Number.isInteger(config.addOnMaxSteps) ||
      config.addOnMaxSteps < 1 ||
      config.addOnMaxSteps > 5
    ) {
      errors.push('Add-on max steps must be between 1 and 5.');
    }
    if (
      !Number.isFinite(config.addOnMaxExposurePct) ||
      config.addOnMaxExposurePct <= 0 ||
      config.addOnMaxExposurePct > 1
    ) {
      errors.push('Add-on max exposure must be between 0 and 1.');
    }
  }
  if (!config.modelVersion.trim()) {
    errors.push('Model version is required.');
  }
  return errors;
}

export function metricScore(metric: MetricPair): number {
  return metric.sharpe ?? metric.netPnl;
}

@Component({
  selector: 'app-ml-controls',
  standalone: true,
  imports: [FormsModule],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="ml-controls page-card" data-testid="ml-controls">
      <h3>ML Controls</h3>

      <div class="ml-grid">
        <label class="field">
          <span class="field-label">Mode</span>
          <select
            class="select-input"
            name="mlMode"
            [ngModel]="mode()"
            (ngModelChange)="mode.set($event)"
            data-testid="ml-mode"
          >
            <option value="intraday">Intraday</option>
            <option value="long_term">Long-term</option>
          </select>
        </label>

        <label class="field">
          <span class="field-label">Capital (INR)</span>
          <input
            type="number"
            class="text-input"
            name="mlCapital"
            [ngModel]="capital()"
            (ngModelChange)="capital.set(+$event)"
            data-testid="ml-capital"
          />
        </label>

        <label class="field">
          <span class="field-label">Max positions</span>
          <input
            type="number"
            class="text-input"
            name="mlMaxPositions"
            [ngModel]="maxPositions()"
            (ngModelChange)="maxPositions.set(+$event)"
            data-testid="ml-max-positions"
          />
        </label>

        <label class="field">
          <span class="field-label">Confidence threshold</span>
          <input
            type="number"
            step="0.01"
            min="0"
            max="1"
            class="text-input"
            name="mlConfidence"
            [ngModel]="confidenceThreshold()"
            (ngModelChange)="confidenceThreshold.set(+$event)"
            data-testid="ml-confidence"
          />
        </label>

        <label class="field">
          <span class="field-label">Sizing policy</span>
          <select
            class="select-input"
            name="mlSizing"
            [ngModel]="sizingPolicy()"
            (ngModelChange)="sizingPolicy.set($event)"
            data-testid="ml-sizing"
          >
            <option value="fixed_capital">Fixed capital</option>
            <option value="pct_equity">Percent equity</option>
            <option value="confidence_scaled">Confidence scaled</option>
          </select>
        </label>

        <label class="field">
          <span class="field-label">Stop policy</span>
          <select
            class="select-input"
            name="mlStop"
            [ngModel]="stopPolicy()"
            (ngModelChange)="stopPolicy.set($event)"
            data-testid="ml-stop"
          >
            <option value="fixed">Fixed %</option>
            <option value="atr">ATR</option>
            <option value="probabilistic">Probabilistic (SS-056)</option>
          </select>
        </label>

        <label class="field">
          <span class="field-label">Model version</span>
          <input
            type="text"
            class="text-input"
            name="mlModelVersion"
            [ngModel]="modelVersion()"
            (ngModelChange)="modelVersion.set($event)"
            placeholder="confidence@3"
            data-testid="ml-model-version"
          />
        </label>

        <label class="checkbox-row">
          <input
            type="checkbox"
            name="mlAddOn"
            [ngModel]="addOnEnabled()"
            (ngModelChange)="addOnEnabled.set($event)"
            data-testid="ml-addon-enabled"
          />
          <span>Enable guarded add-on ladder</span>
        </label>

        @if (addOnEnabled()) {
          <label class="field">
            <span class="field-label">Add-on max steps</span>
            <input
              type="number"
              class="text-input"
              name="mlAddOnSteps"
              [ngModel]="addOnMaxSteps()"
              (ngModelChange)="addOnMaxSteps.set(+$event)"
              data-testid="ml-addon-steps"
            />
          </label>

          <label class="field">
            <span class="field-label">Add-on max exposure</span>
            <input
              type="number"
              step="0.01"
              class="text-input"
              name="mlAddOnExposure"
              [ngModel]="addOnMaxExposurePct()"
              (ngModelChange)="addOnMaxExposurePct.set(+$event)"
              data-testid="ml-addon-exposure"
            />
          </label>
        }
      </div>

      @if (validationErrors().length > 0) {
        <ul class="validation-errors" data-testid="ml-validation-errors">
          @for (error of validationErrors(); track error) {
            <li>{{ error }}</li>
          }
        </ul>
      }

      <div class="ml-actions">
        <button
          type="button"
          class="btn-primary"
          [disabled]="validationErrors().length > 0"
          (click)="saveConfig()"
          data-testid="ml-save-config"
        >
          Save Config
        </button>
        <span class="hint-text" data-testid="ml-saved-count">
          {{ savedConfigs().length }} saved version(s)
        </span>
      </div>

      @if (results(); as data) {
        <div class="results" data-testid="ml-results">
          <h4>Baseline vs ML</h4>
          <table class="data-table">
            <thead>
              <tr><th>Run</th><th>Net PnL</th><th>Sharpe</th><th>Max DD %</th></tr>
            </thead>
            <tbody>
              <tr>
                <td>Baseline</td>
                <td>{{ data.baseline.netPnl.toFixed(2) }}</td>
                <td>{{ formatSharpe(data.baseline.sharpe) }}</td>
                <td>{{ data.baseline.maxDrawdownPct.toFixed(2) }}</td>
              </tr>
              <tr>
                <td>ML</td>
                <td>{{ data.ml.netPnl.toFixed(2) }}</td>
                <td>{{ formatSharpe(data.ml.sharpe) }}</td>
                <td>{{ data.ml.maxDrawdownPct.toFixed(2) }}</td>
              </tr>
            </tbody>
          </table>

          <h4>Confidence buckets</h4>
          <table class="data-table" data-testid="ml-buckets">
            <thead>
              <tr><th>Bucket</th><th>N</th><th>Confidence</th><th>Win rate</th><th>Expectancy</th></tr>
            </thead>
            <tbody>
              @for (bucket of data.buckets; track bucket.label) {
                <tr>
                  <td>{{ bucket.label }}</td>
                  <td>{{ bucket.count }}</td>
                  <td>{{ (bucket.meanConfidence * 100).toFixed(0) }}%</td>
                  <td>{{ (bucket.winRate * 100).toFixed(0) }}%</td>
                  <td>{{ bucket.expectancy.toFixed(2) }}</td>
                </tr>
              }
            </tbody>
          </table>

          <h4>Reliability (predicted vs realized)</h4>
          <div class="reliability" data-testid="ml-reliability">
            @for (point of data.reliability; track point.lower) {
              <div class="reliability-row">
                <span class="reliability-bin">
                  {{ (point.lower * 100).toFixed(0) }}–{{ (point.upper * 100).toFixed(0) }}%
                </span>
                <span
                  class="reliability-bar"
                  [style.width.%]="point.winRate * 100"
                  [title]="'predicted ' + (point.confidence * 100).toFixed(0) + '%'"
                ></span>
                <span class="reliability-value">
                  {{ (point.winRate * 100).toFixed(0) }}% (n={{ point.count }})
                </span>
              </div>
            }
          </div>

          <div class="ml-two-col">
            <div class="stop-card" data-testid="ml-stop-card">
              <h4>Probabilistic stop</h4>
              <p>Price: {{ data.stop.price.toFixed(2) }}</p>
              <p>Distance: {{ (data.stop.distancePct * 100).toFixed(2) }}%</p>
              <p>P(stop hit): {{ (data.stop.probabilityStopHit * 100).toFixed(0) }}%</p>
              <p>Max loss: ₹{{ data.stop.maxLossAmount.toFixed(2) }}</p>
              <p>
                Stop calibration: predicted
                {{ (data.stopCalibration.predicted * 100).toFixed(0) }}% vs realized
                {{ (data.stopCalibration.realized * 100).toFixed(0) }}%
              </p>
            </div>

            <div class="risk-card" data-testid="ml-risk-of-ruin">
              <h4>Risk of ruin</h4>
              @for (entry of riskEntries(); track entry.capital) {
                <p>{{ entry.capital }}: {{ (entry.probability * 100).toFixed(1) }}%</p>
              }
              <p class="worst-case">
                Worst-case loss: {{ (data.worstCaseLossPct * 100).toFixed(2) }}%
              </p>
            </div>
          </div>
        </div>
      } @else {
        <p class="empty-state" data-testid="ml-empty-state">
          Run a backtest to see calibration, baseline-vs-ML, stop and risk-of-ruin results.
        </p>
      }
    </section>
  `,
  styles: [`
    .ml-controls { display: flex; flex-direction: column; gap: 0.75rem; }
    .ml-grid {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
      gap: 0.6rem;
    }
    .validation-errors { color: var(--status-offline); margin: 0; padding-left: 1.1rem; }
    .ml-actions { display: flex; align-items: center; gap: 0.75rem; }
    .results { display: flex; flex-direction: column; gap: 0.6rem; }
    .data-table { width: 100%; border-collapse: collapse; font-size: 0.82rem; }
    .data-table th, .data-table td { text-align: left; padding: 0.25rem 0.4rem; border-bottom: 1px solid var(--border-subtle); }
    .reliability { display: flex; flex-direction: column; gap: 0.3rem; }
    .reliability-row { display: flex; align-items: center; gap: 0.5rem; font-size: 0.78rem; }
    .reliability-bin { width: 4.5rem; }
    .reliability-bar { height: 0.65rem; background: var(--accent, #22c55e); border-radius: 3px; }
    .reliability-value { margin-left: auto; }
    .ml-two-col { display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 0.75rem; }
    .stop-card, .risk-card { border: 1px solid var(--border-subtle); border-radius: 8px; padding: 0.5rem 0.75rem; }
    .worst-case { color: var(--status-degraded); font-weight: 600; }
    .empty-state { color: var(--text-secondary); }
  `],
})
export class MlControlsComponent {
  readonly results = input<MlResults | null>(null);

  readonly mode = signal<MlMode>(DEFAULT_ML_CONFIG.mode);
  readonly capital = signal<number>(DEFAULT_ML_CONFIG.capital);
  readonly maxPositions = signal<number>(DEFAULT_ML_CONFIG.maxPositions);
  readonly confidenceThreshold = signal<number>(DEFAULT_ML_CONFIG.confidenceThreshold);
  readonly sizingPolicy = signal<SizingPolicy>(DEFAULT_ML_CONFIG.sizingPolicy);
  readonly stopPolicy = signal<StopPolicyName>(DEFAULT_ML_CONFIG.stopPolicy);
  readonly addOnEnabled = signal<boolean>(DEFAULT_ML_CONFIG.addOnEnabled);
  readonly addOnMaxSteps = signal<number>(DEFAULT_ML_CONFIG.addOnMaxSteps);
  readonly addOnMaxExposurePct = signal<number>(DEFAULT_ML_CONFIG.addOnMaxExposurePct);
  readonly modelVersion = signal<string>(DEFAULT_ML_CONFIG.modelVersion);

  readonly savedConfigs = signal<MlConfig[]>(loadSavedConfigs());

  readonly config = computed<MlConfig>(() => ({
    mode: this.mode(),
    capital: this.capital(),
    maxPositions: this.maxPositions(),
    confidenceThreshold: this.confidenceThreshold(),
    sizingPolicy: this.sizingPolicy(),
    stopPolicy: this.stopPolicy(),
    addOnEnabled: this.addOnEnabled(),
    addOnMaxSteps: this.addOnMaxSteps(),
    addOnMaxExposurePct: this.addOnMaxExposurePct(),
    modelVersion: this.modelVersion(),
  }));

  readonly validationErrors = computed(() => validateMlConfig(this.config()));

  readonly riskEntries = computed(() => {
    const data = this.results();
    if (!data) {
      return [];
    }
    return Object.entries(data.riskOfRuin)
      .map(([capital, probability]) => ({ capital, probability }))
      .sort((a, b) => Number(a.capital) - Number(b.capital));
  });

  saveConfig(): void {
    if (this.validationErrors().length > 0) {
      return;
    }
    const next = [...this.savedConfigs(), { ...this.config() }];
    this.savedConfigs.set(next);
    try {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(next));
    } catch {
      // Storage may be unavailable; the in-memory version still works.
    }
  }

  formatSharpe(value: number | null): string {
    return value === null ? '—' : value.toFixed(2);
  }
}

function loadSavedConfigs(): MlConfig[] {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) {
      return [];
    }
    const parsed: unknown = JSON.parse(raw);
    return Array.isArray(parsed) ? (parsed as MlConfig[]) : [];
  } catch {
    return [];
  }
}
