import {
  ChangeDetectionStrategy,
  Component,
  HostListener,
  OnInit,
  inject,
  input,
  output,
  signal,
} from '@angular/core';
import { FormsModule } from '@angular/forms';

import { AVAILABLE_TIMEFRAMES, Timeframe } from '../../core/state/timeframe.store';
import { ChartDataService } from './chart-data.service';
import {
  OverlaySeriesConfig,
  SeriesLineStyle,
  SeriesStyleOverride,
  StrategyAttachment,
  SubchartConfig,
} from './chart.models';

type SettingsTab = 'inputs' | 'style' | 'visibility';

interface ParamField {
  key: string;
  label: string;
  type: 'number' | 'boolean' | 'time' | 'string';
  step?: string;
  value: string | number | boolean;
}

const UPPER_TOKENS = new Set(['ema', 'sma', 'rsi', 'atr', 'orb', 'cpr', 'vwap', 'macd', 'adx', 'sd', 'pp', 'tc', 'bc', 'st']);
const CLOCK_RE = /^\d{2}:\d{2}$/;

function formatParamLabel(key: string): string {
  return key
    .split('_')
    .filter(Boolean)
    .map((part, idx) => {
      const lower = part.toLowerCase();
      if (UPPER_TOKENS.has(lower)) return lower.toUpperCase();
      return idx === 0 ? lower[0]!.toUpperCase() + lower.slice(1) : lower;
    })
    .join(' ');
}

@Component({
  selector: 'app-strategy-settings-modal',
  standalone: true,
  imports: [FormsModule],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="settings-backdrop" (click)="cancel.emit()" data-testid="strategy-settings-backdrop">
      <section
        class="settings-dialog"
        role="dialog"
        aria-modal="true"
        [attr.aria-label]="attachment().name + ' settings'"
        data-testid="strategy-settings-modal"
        (click)="$event.stopPropagation()"
      >
        <header class="dialog-header">
          <h3>{{ attachment().name }}</h3>
          <button
            type="button"
            class="close-btn"
            aria-label="Close settings"
            (click)="cancel.emit()"
          >
            &times;
          </button>
        </header>

        <nav class="tabs" role="tablist" aria-label="Strategy settings tabs">
          <button
            type="button"
            role="tab"
            class="tab-btn"
            [class.active]="tab() === 'inputs'"
            [attr.aria-selected]="tab() === 'inputs'"
            (click)="tab.set('inputs')"
            data-testid="settings-tab-inputs"
          >
            Inputs
          </button>
          <button
            type="button"
            role="tab"
            class="tab-btn"
            [class.active]="tab() === 'style'"
            [attr.aria-selected]="tab() === 'style'"
            (click)="tab.set('style')"
            data-testid="settings-tab-style"
          >
            Style
          </button>
          <button
            type="button"
            role="tab"
            class="tab-btn"
            [class.active]="tab() === 'visibility'"
            [attr.aria-selected]="tab() === 'visibility'"
            (click)="tab.set('visibility')"
            data-testid="settings-tab-visibility"
          >
            Visibility
          </button>
        </nav>

        <div class="dialog-body">
          @switch (tab()) {
            @case ('inputs') {
              @if (loadingParams()) {
                <p class="muted">Loading inputs…</p>
              } @else if (paramFields().length === 0) {
                <p class="muted">This strategy version defines no configurable input parameters.</p>
              } @else {
                <div class="field-list">
                  @for (field of paramFields(); track field.key) {
                    <label class="param-row">
                      <span class="param-label">{{ field.label }}</span>
                      @if (field.type === 'boolean') {
                        <input
                          type="checkbox"
                          [checked]="field.value === true"
                          (change)="updateParam(field.key, $any($event.target).checked)"
                        />
                      } @else if (field.type === 'time') {
                        <input
                          type="time"
                          class="num-input"
                          [ngModel]="field.value"
                          (ngModelChange)="updateParam(field.key, $event)"
                        />
                      } @else if (field.type === 'number') {
                        <input
                          type="number"
                          class="num-input"
                          [attr.step]="field.step"
                          [ngModel]="field.value"
                          (ngModelChange)="updateParam(field.key, +$event)"
                        />
                      } @else {
                        <input
                          type="text"
                          class="num-input"
                          [ngModel]="field.value"
                          (ngModelChange)="updateParam(field.key, $event)"
                        />
                      }
                    </label>
                  }
                </div>
                <p class="hint">
                  Overrides are saved on this chart. Server-side indicator values use the saved strategy version.
                </p>
              }
            }

            @case ('style') {
              @if (seriesList().length === 0) {
                <p class="muted">No plottable series loaded for this strategy yet.</p>
              } @else {
                <div class="field-list">
                  @for (s of seriesList(); track s.name) {
                    <div class="style-row">
                      <label class="style-check">
                        <input
                          type="checkbox"
                          [checked]="getStyle(s.name, s.color).visible !== false"
                          (change)="patchStyle(s.name, { visible: $any($event.target).checked })"
                          [attr.data-testid]="'strategy-series-visible-' + s.name"
                        />
                        <span>{{ s.name }}</span>
                      </label>

                      <div class="style-controls">
                        <input
                          type="color"
                          class="color-box"
                          [attr.aria-label]="s.name + ' color'"
                          [value]="getStyle(s.name, s.color).color ?? s.color"
                          (input)="patchStyle(s.name, { color: $any($event.target).value })"
                        />
                        <select
                          class="mini-select"
                          [attr.aria-label]="s.name + ' width'"
                          [ngModel]="getStyle(s.name, s.color).lineWidth ?? 2"
                          (ngModelChange)="patchStyle(s.name, { lineWidth: +$event })"
                        >
                          <option [value]="1">1px</option>
                          <option [value]="2">2px</option>
                          <option [value]="3">3px</option>
                          <option [value]="4">4px</option>
                        </select>
                        <select
                          class="mini-select"
                          [attr.aria-label]="s.name + ' line style'"
                          [ngModel]="getStyle(s.name, s.color).lineStyle ?? 'solid'"
                          (ngModelChange)="patchStyle(s.name, { lineStyle: $event })"
                        >
                          <option value="solid">Solid</option>
                          <option value="dashed">Dashed</option>
                          <option value="dotted">Dotted</option>
                        </select>
                      </div>
                    </div>
                  }
                </div>
              }
            }

            @case ('visibility') {
              <p class="muted vis-intro">Choose which timeframes display this strategy on this chart.</p>
              <div class="tf-grid">
                @for (tf of allTimeframes; track tf) {
                  <label class="vis-row">
                    <input
                      type="checkbox"
                      [checked]="isTfVisible(tf)"
                      (change)="toggleTf(tf, $any($event.target).checked)"
                    />
                    <span>{{ tf }}</span>
                  </label>
                }
              </div>
            }
          }
        </div>

        <footer class="dialog-footer">
          <button type="button" class="btn-secondary" (click)="resetDefaults()">Defaults</button>
          <div class="footer-right">
            <button type="button" class="btn-secondary" (click)="cancel.emit()">Cancel</button>
            <button type="button" class="btn-ok" (click)="onOk()" data-testid="settings-ok-btn">Ok</button>
          </div>
        </footer>
      </section>
    </div>
  `,
  styles: [`
    .settings-backdrop {
      position: fixed;
      inset: 0;
      z-index: 220;
      display: flex;
      align-items: center;
      justify-content: center;
      padding: 1rem;
      background: rgba(10, 13, 20, 0.72);
    }
    .settings-dialog {
      width: min(440px, 100%);
      max-height: 82vh;
      display: flex;
      flex-direction: column;
      border-radius: 6px;
      background: #1e222d;
      border: 1px solid #363a45;
      color: var(--text-primary);
      box-shadow: 0 24px 60px rgba(0, 0, 0, 0.65);
    }
    .dialog-header {
      display: flex;
      align-items: center;
      justify-content: space-between;
      padding: 0.85rem 1rem 0.6rem;
    }
    .dialog-header h3 {
      margin: 0;
      font-size: 0.98rem;
      font-weight: 600;
    }
    .close-btn {
      background: transparent;
      border: none;
      color: var(--text-secondary);
      font-size: 1.25rem;
      cursor: pointer;
      padding: 0 4px;
    }
    .close-btn:hover {
      color: var(--text-primary);
    }
    .tabs {
      display: flex;
      gap: 1rem;
      padding: 0 1rem;
      border-bottom: 1px solid var(--border-subtle);
    }
    .tab-btn {
      background: transparent;
      border: none;
      border-bottom: 2px solid transparent;
      color: var(--text-secondary);
      font-size: 0.82rem;
      font-weight: 500;
      padding: 0.45rem 0.1rem;
      cursor: pointer;
    }
    .tab-btn.active {
      color: var(--text-primary);
      border-bottom-color: var(--text-primary);
    }
    .dialog-body {
      flex: 1;
      overflow-y: auto;
      padding: 0.85rem 1rem;
      min-height: 200px;
    }
    .field-list {
      display: flex;
      flex-direction: column;
      gap: 0.6rem;
    }
    .param-row,
    .style-row {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 0.75rem;
      font-size: 0.82rem;
    }
    .param-label {
      color: var(--text-primary);
    }
    .num-input,
    .mini-select {
      background: #131722;
      border: 1px solid #363a45;
      border-radius: 4px;
      color: var(--text-primary);
      padding: 0.28rem 0.45rem;
      font-size: 0.8rem;
    }
    .num-input {
      width: 120px;
    }
    .style-check,
    .vis-row {
      display: inline-flex;
      align-items: center;
      gap: 0.45rem;
      cursor: pointer;
      font-size: 0.82rem;
    }
    .style-controls {
      display: inline-flex;
      align-items: center;
      gap: 0.35rem;
    }
    .color-box {
      width: 28px;
      height: 24px;
      padding: 0;
      border: 1px solid #363a45;
      border-radius: 4px;
      background: transparent;
      cursor: pointer;
    }
    .vis-intro {
      margin-bottom: 0.65rem;
    }
    .tf-grid {
      display: grid;
      grid-template-columns: repeat(3, minmax(0, 1fr));
      gap: 0.55rem;
    }
    .hint {
      margin: 0.75rem 0 0;
      font-size: 0.72rem;
      color: var(--text-secondary);
    }
    .dialog-footer {
      display: flex;
      align-items: center;
      justify-content: space-between;
      padding: 0.7rem 1rem;
      border-top: 1px solid var(--border-subtle);
    }
    .footer-right {
      display: inline-flex;
      gap: 0.45rem;
    }
    .btn-ok {
      padding: 0.38rem 0.9rem;
      border-radius: 4px;
      border: none;
      background: #d1d4dc;
      color: #131722;
      font-size: 0.8rem;
      font-weight: 600;
      cursor: pointer;
    }
    .btn-ok:hover {
      background: #ffffff;
    }
  `],
})
export class StrategySettingsModalComponent implements OnInit {
  private readonly chartData = inject(ChartDataService);

  readonly attachment = input.required<StrategyAttachment>();
  readonly overlays = input<readonly OverlaySeriesConfig[]>([]);
  readonly subcharts = input<readonly SubchartConfig[]>([]);

  readonly save = output<Pick<StrategyAttachment, 'seriesStyles' | 'visibleTimeframes' | 'paramOverrides'>>();
  readonly cancel = output<void>();

  protected readonly allTimeframes = AVAILABLE_TIMEFRAMES;
  protected readonly tab = signal<SettingsTab>('inputs');
  protected readonly loadingParams = signal<boolean>(false);
  protected readonly paramFields = signal<readonly ParamField[]>([]);

  protected readonly draftStyles = signal<Record<string, SeriesStyleOverride>>({});
  protected readonly draftVisibleTfs = signal<readonly Timeframe[]>([]);

  protected seriesList(): ReadonlyArray<{ name: string; color: string }> {
    return [
      ...this.overlays().map((o) => ({ name: o.name, color: o.color })),
      ...this.subcharts().map((s) => ({ name: s.name, color: s.color })),
    ];
  }

  ngOnInit(): void {
    const att = this.attachment();
    this.draftStyles.set({ ...att.seriesStyles });
    this.draftVisibleTfs.set([...att.visibleTimeframes]);
    this.loadParams(att);
  }

  @HostListener('document:keydown.escape')
  protected onEscape(): void {
    this.cancel.emit();
  }

  protected getStyle(name: string, fallbackColor: string): SeriesStyleOverride {
    return this.draftStyles()[name] ?? { visible: true, color: fallbackColor, lineWidth: 2, lineStyle: 'solid' };
  }

  protected patchStyle(name: string, patch: Partial<SeriesStyleOverride>): void {
    this.draftStyles.update((cur) => ({
      ...cur,
      [name]: { ...cur[name], ...patch },
    }));
  }

  protected isTfVisible(tf: Timeframe): boolean {
    const list = this.draftVisibleTfs();
    return list.length === 0 || list.includes(tf);
  }

  protected toggleTf(tf: Timeframe, checked: boolean): void {
    const current = this.draftVisibleTfs();
    const base = current.length === 0 ? [...this.allTimeframes] : [...current];
    const next = checked ? Array.from(new Set([...base, tf])) : base.filter((t) => t !== tf);
    this.draftVisibleTfs.set(next.length === this.allTimeframes.length ? [] : next);
  }

  protected updateParam(key: string, value: string | number | boolean): void {
    this.paramFields.update((fields) =>
      fields.map((f) => (f.key === key ? { ...f, value } : f)),
    );
  }

  protected resetDefaults(): void {
    this.draftStyles.set({});
    this.draftVisibleTfs.set([]);
    this.loadParams({ ...this.attachment(), paramOverrides: {} });
  }

  protected onOk(): void {
    const paramOverrides: Record<string, string | number | boolean> = {};
    for (const f of this.paramFields()) {
      paramOverrides[f.key] = f.value;
    }
    this.save.emit({
      seriesStyles: this.draftStyles(),
      visibleTimeframes: this.draftVisibleTfs(),
      paramOverrides,
    });
  }

  private loadParams(att: StrategyAttachment): void {
    this.loadingParams.set(true);
    this.chartData.loadStrategyVersionParams(att.versionId).subscribe((serverParams) => {
      const merged = { ...serverParams, ...att.paramOverrides };
      this.paramFields.set(
        Object.entries(merged).map(([key, value]) => {
          const isTime = typeof value === 'string' && CLOCK_RE.test(value);
          const isNum = typeof value === 'number';
          return {
            key,
            label: formatParamLabel(key),
            type: typeof value === 'boolean' ? 'boolean' : isNum ? 'number' : isTime ? 'time' : 'string',
            step: isNum ? (Number.isInteger(value) ? '1' : 'any') : undefined,
            value,
          };
        }),
      );
      this.loadingParams.set(false);
    });
  }
}
