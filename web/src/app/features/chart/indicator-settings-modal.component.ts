import {
  ChangeDetectionStrategy,
  Component,
  computed,
  effect,
  input,
  output,
  signal,
} from '@angular/core';
import { FormsModule } from '@angular/forms';

import {
  IndicatorParamDef,
  defaultIndicatorParams,
  getIndicatorDefinition,
  indicatorParamSummary,
} from './builtin-indicators';
import { BuiltinIndicatorInstance } from './chart.models';

@Component({
  selector: 'app-indicator-settings-modal',
  standalone: true,
  imports: [FormsModule],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div
      class="settings-backdrop"
      (click)="cancel.emit()"
      data-testid="indicator-settings-backdrop"
    >
      <section
        class="settings-dialog"
        role="dialog"
        aria-modal="true"
        [attr.aria-label]="(definition()?.name ?? 'Indicator') + ' settings'"
        data-testid="indicator-settings-modal"
        (click)="$event.stopPropagation()"
      >
        <header class="dialog-header">
          <div>
            <h3>{{ definition()?.name ?? instance().type }}</h3>
            <p class="muted">{{ summary() }}</p>
          </div>
          <button
            type="button"
            class="close-btn"
            aria-label="Close indicator settings"
            (click)="cancel.emit()"
          >
            &times;
          </button>
        </header>

        @if (definition(); as def) {
          <div class="dialog-body">
            @if (def.description) {
              <p class="muted description">{{ def.description }}</p>
            }
            @if (def.params.length > 0) {
              <div class="field-list">
                @for (p of def.params; track p.key) {
                  <label class="param-row">
                    <span class="param-label">{{ p.label }}</span>
                    <input
                      type="number"
                      class="num-input"
                      [attr.min]="p.min"
                      [attr.max]="p.max"
                      [attr.step]="p.step"
                      [attr.data-testid]="'indicator-param-' + p.key"
                      [ngModel]="draft()[p.key] ?? p.default"
                      (ngModelChange)="setParam(p, $event)"
                    />
                  </label>
                }
              </div>
            } @else {
              <p class="muted">This indicator has no configurable inputs.</p>
            }
            <label class="visible-row">
              <input
                type="checkbox"
                [checked]="visible()"
                (change)="visible.set($any($event.target).checked)"
                data-testid="indicator-visible-input"
              />
              <span>Visible on chart</span>
            </label>
          </div>

          <footer class="dialog-footer">
            <button type="button" class="btn-secondary" (click)="resetDefaults(def)">
              Defaults
            </button>
            <div class="footer-right">
              <button type="button" class="btn-secondary" (click)="cancel.emit()">
                Cancel
              </button>
              <button
                type="button"
                class="btn-ok"
                (click)="save.emit(nextInstance())"
                data-testid="indicator-settings-ok-btn"
              >
                Ok
              </button>
            </div>
          </footer>
        }
      </section>
    </div>
  `,
  styles: [`
    .settings-backdrop {
      position: fixed;
      inset: 0;
      z-index: 235;
      display: flex;
      align-items: center;
      justify-content: center;
      padding: 1rem;
      background: rgba(10, 13, 20, 0.72);
    }
    .settings-dialog {
      width: min(420px, 100%);
      max-height: 82vh;
      display: flex;
      flex-direction: column;
      gap: 0.7rem;
      padding: 0.85rem;
      border-radius: 6px;
      background: #1e222d;
      border: 1px solid #363a45;
      color: var(--text-primary);
      box-shadow: 0 20px 56px rgba(0, 0, 0, 0.65);
    }
    .dialog-header, .dialog-footer {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 0.75rem;
    }
    .dialog-header h3 { margin: 0 0 0.15rem; font-size: 0.92rem; }
    .dialog-header p { margin: 0; font-size: 0.72rem; }
    .close-btn {
      background: transparent;
      border: none;
      color: var(--text-secondary);
      font-size: 1.2rem;
      line-height: 1;
      cursor: pointer;
    }
    .close-btn:hover { color: var(--text-primary); }
    .dialog-body { display: flex; flex-direction: column; gap: 0.65rem; overflow: auto; }
    .description { margin: 0; font-size: 0.76rem; }
    .field-list { display: flex; flex-direction: column; gap: 0.35rem; }
    .param-row {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 0.75rem;
      font-size: 0.78rem;
    }
    .num-input {
      width: 112px;
      padding: 0.3rem 0.45rem;
      border-radius: 4px;
      border: 1px solid var(--border-strong);
      background: var(--bg-canvas);
      color: var(--text-primary);
      font-size: 0.78rem;
    }
    .visible-row { display: flex; align-items: center; gap: 0.45rem; font-size: 0.78rem; }
    .footer-right { display: inline-flex; gap: 0.4rem; }
    .btn-ok {
      padding: 0.35rem 0.8rem;
      border-radius: 4px;
      border: none;
      background: var(--accent-primary);
      color: #ffffff;
      font-size: 0.78rem;
      font-weight: 600;
      cursor: pointer;
    }
  `],
})
export class IndicatorSettingsModalComponent {
  readonly instance = input.required<BuiltinIndicatorInstance>();

  readonly save = output<BuiltinIndicatorInstance>();
  readonly cancel = output<void>();

  protected readonly definition = computed(() =>
    getIndicatorDefinition(this.instance().type),
  );
  protected readonly draft = signal<Record<string, number>>({});
  protected readonly visible = signal(true);

  constructor() {
    effect(
      () => {
        const inst = this.instance();
        const def = this.definition();
        this.draft.set({
          ...(def ? defaultIndicatorParams(def) : {}),
          ...inst.params,
        });
        this.visible.set(inst.visible !== false);
      },
      { allowSignalWrites: true },
    );
  }

  protected readonly summary = computed(() => {
    const def = this.definition();
    return def ? indicatorParamSummary(def, this.draft()) : '';
  });

  protected setParam(def: IndicatorParamDef, value: number | string): void {
    const raw = typeof value === 'number' ? value : Number(value);
    const fallback = Number.isFinite(raw) ? raw : def.default;
    const clamped = Math.min(def.max, Math.max(def.min, fallback));
    const step = def.step > 0 ? def.step : 1;
    const snapped =
      step >= 1
        ? Math.round(clamped)
        : Math.round(clamped / step) * step;
    const next = Number(snapped.toFixed(4));
    this.draft.update((params) => ({ ...params, [def.key]: next }));
  }

  protected resetDefaults(def: ReturnType<typeof getIndicatorDefinition>): void {
    if (!def) {
      return;
    }
    this.draft.set(defaultIndicatorParams(def));
    this.visible.set(true);
  }

  protected nextInstance(): BuiltinIndicatorInstance {
    const inst = this.instance();
    const def = this.definition();
    return {
      ...inst,
      params: {
        ...(def ? defaultIndicatorParams(def) : {}),
        ...this.draft(),
      },
      visible: this.visible(),
    };
  }
}
