import {
  ChangeDetectionStrategy,
  Component,
  effect,
  input,
  output,
  signal,
} from '@angular/core';

import {
  ChartDisplayOptions,
  DEFAULT_CHART_DISPLAY_OPTIONS,
} from './chart.models';

@Component({
  selector: 'app-chart-settings-modal',
  standalone: true,
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="settings-backdrop" (click)="cancel.emit()" data-testid="chart-settings-backdrop">
      <section
        class="settings-dialog"
        role="dialog"
        aria-modal="true"
        aria-label="Chart settings"
        data-testid="chart-settings-modal"
        (click)="$event.stopPropagation()"
      >
        <header class="dialog-header">
          <div>
            <h3>Chart Settings</h3>
            <p class="muted">Appearance for this chart pane</p>
          </div>
          <button
            type="button"
            class="close-btn"
            aria-label="Close chart settings"
            (click)="cancel.emit()"
          >
            &times;
          </button>
        </header>

        <div class="dialog-body">
          <label class="toggle-row">
            <input
              type="checkbox"
              [checked]="draft().gridVisible"
              (change)="patch({ gridVisible: $any($event.target).checked })"
              data-testid="chart-setting-grid"
            />
            <span>Show grid lines</span>
          </label>
          <label class="toggle-row">
            <input
              type="checkbox"
              [checked]="draft().volumeVisible"
              (change)="patch({ volumeVisible: $any($event.target).checked })"
              data-testid="chart-setting-volume"
            />
            <span>Show volume histogram</span>
          </label>
          <div class="color-row">
            <span>Bullish candles</span>
            <input
              type="color"
              class="color-box"
              aria-label="Bullish candle color"
              [value]="draft().upColor"
              (input)="patch({ upColor: $any($event.target).value })"
              data-testid="chart-setting-up-color"
            />
          </div>
          <div class="color-row">
            <span>Bearish candles</span>
            <input
              type="color"
              class="color-box"
              aria-label="Bearish candle color"
              [value]="draft().downColor"
              (input)="patch({ downColor: $any($event.target).value })"
              data-testid="chart-setting-down-color"
            />
          </div>
        </div>

        <footer class="dialog-footer">
          <button type="button" class="btn-secondary" (click)="reset()">Defaults</button>
          <div class="footer-right">
            <button type="button" class="btn-secondary" (click)="cancel.emit()">Cancel</button>
            <button
              type="button"
              class="btn-ok"
              (click)="save.emit(draft())"
              data-testid="chart-settings-ok-btn"
            >
              Ok
            </button>
          </div>
        </footer>
      </section>
    </div>
  `,
  styles: [`
    .settings-backdrop { position: fixed; inset: 0; z-index: 236; display: flex; align-items: center; justify-content: center; padding: 1rem; background: rgba(10, 13, 20, 0.72); }
    .settings-dialog { width: min(400px, 100%); display: flex; flex-direction: column; gap: 0.75rem; padding: 0.85rem; border-radius: 6px; background: #1e222d; border: 1px solid #363a45; color: var(--text-primary); box-shadow: 0 20px 56px rgba(0, 0, 0, 0.65); }
    .dialog-header, .dialog-footer { display: flex; align-items: center; justify-content: space-between; gap: 0.75rem; }
    .dialog-header h3 { margin: 0 0 0.15rem; font-size: 0.92rem; }
    .dialog-header p { margin: 0; font-size: 0.72rem; }
    .close-btn { background: transparent; border: none; color: var(--text-secondary); font-size: 1.2rem; line-height: 1; cursor: pointer; }
    .close-btn:hover { color: var(--text-primary); }
    .dialog-body { display: flex; flex-direction: column; gap: 0.55rem; }
    .toggle-row, .color-row { display: flex; align-items: center; justify-content: space-between; gap: 0.75rem; font-size: 0.78rem; }
    .toggle-row { justify-content: flex-start; }
    .color-box { width: 34px; height: 22px; padding: 0; border: 1px solid var(--border-strong); border-radius: 4px; background: transparent; cursor: pointer; }
    .footer-right { display: inline-flex; gap: 0.4rem; }
    .btn-ok { padding: 0.35rem 0.8rem; border-radius: 4px; border: none; background: var(--accent-primary); color: #ffffff; font-size: 0.78rem; font-weight: 600; cursor: pointer; }
  `],
})
export class ChartSettingsModalComponent {
  readonly options = input.required<ChartDisplayOptions>();

  readonly save = output<ChartDisplayOptions>();
  readonly cancel = output<void>();

  protected readonly draft = signal<ChartDisplayOptions>({
    ...DEFAULT_CHART_DISPLAY_OPTIONS,
  });

  constructor() {
    effect(
      () => {
        this.draft.set({ ...this.options() });
      },
      { allowSignalWrites: true },
    );
  }

  protected patch(patch: Partial<ChartDisplayOptions>): void {
    this.draft.update((options) => ({ ...options, ...patch }));
  }

  protected reset(): void {
    this.draft.set({ ...DEFAULT_CHART_DISPLAY_OPTIONS });
  }
}
