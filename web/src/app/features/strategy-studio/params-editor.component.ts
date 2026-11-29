import {
  ChangeDetectionStrategy,
  Component,
  computed,
  input,
  output,
} from '@angular/core';
import { FormsModule } from '@angular/forms';

export type ParamType = 'number' | 'string' | 'boolean';

export interface ParamRow {
  key: string;
  type: ParamType;
  value: number | string | boolean;
}

export type StrategyParams = Record<string, number | string | boolean>;

@Component({
  selector: 'app-params-editor',
  standalone: true,
  imports: [FormsModule],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="params-card">
      <div class="params-header">
        <h3>Parameters</h3>
        <button
          type="button"
          class="btn-secondary"
          (click)="addParam()"
          data-testid="add-param-btn"
        >
          + Add Param
        </button>
      </div>

      @if (rows().length === 0) {
        <p class="muted">No strategy parameters declared.</p>
      } @else {
        <div class="params-grid" role="group" aria-label="Strategy parameters">
          @for (row of rows(); track $index) {
            <div class="param-row">
              <input
                type="text"
                class="text-input"
                [attr.aria-label]="'Parameter name ' + ($index + 1)"
                [ngModel]="row.key"
                (ngModelChange)="updateKey($index, $event)"
                placeholder="param_name"
              />

              <select
                class="select-input"
                [attr.aria-label]="'Parameter type ' + ($index + 1)"
                [ngModel]="row.type"
                (ngModelChange)="updateType($index, $event)"
              >
                <option value="number">number</option>
                <option value="string">string</option>
                <option value="boolean">boolean</option>
              </select>

              @if (row.type === 'boolean') {
                <select
                  class="select-input"
                  [attr.aria-label]="'Parameter value ' + ($index + 1)"
                  [ngModel]="row.value"
                  (ngModelChange)="updateValue($index, $event === 'true' || $event === true)"
                >
                  <option [ngValue]="true">true</option>
                  <option [ngValue]="false">false</option>
                </select>
              } @else if (row.type === 'number') {
                <input
                  type="number"
                  class="text-input"
                  [attr.aria-label]="'Parameter value ' + ($index + 1)"
                  [ngModel]="row.value"
                  (ngModelChange)="updateValue($index, +$event)"
                />
              } @else {
                <input
                  type="text"
                  class="text-input"
                  [attr.aria-label]="'Parameter value ' + ($index + 1)"
                  [ngModel]="row.value"
                  (ngModelChange)="updateValue($index, $event)"
                />
              }

              <button
                type="button"
                class="btn-secondary"
                [attr.aria-label]="'Remove parameter ' + row.key"
                (click)="removeParam($index)"
              >
                &times;
              </button>
            </div>
          }
        </div>
      }
    </div>
  `,
  styles: [`
    .params-card {
      display: flex;
      flex-direction: column;
      gap: 0.65rem;
      padding: 0.9rem;
      border-radius: 8px;
      background: var(--bg-elevated);
      border: 1px solid var(--border-subtle);
    }
    .params-header {
      display: flex;
      align-items: center;
      justify-content: space-between;
    }
    .params-header h3 {
      margin: 0;
      font-size: 0.95rem;
    }
    .params-grid {
      display: flex;
      flex-direction: column;
      gap: 0.45rem;
    }
    .param-row {
      display: grid;
      grid-template-columns: 1.2fr 0.8fr 1fr auto;
      gap: 0.45rem;
      align-items: center;
    }
  `],
})
export class ParamsEditorComponent {
  readonly params = input<StrategyParams>({});
  readonly paramsChange = output<StrategyParams>();

  protected readonly rows = computed<ParamRow[]>(() =>
    Object.entries(this.params()).map(([key, value]) => ({
      key,
      type:
        typeof value === 'boolean'
          ? 'boolean'
          : typeof value === 'number'
            ? 'number'
            : 'string',
      value,
    })),
  );

  protected addParam(): void {
    const next = { ...this.params() };
    let idx = Object.keys(next).length + 1;
    while (`param_${idx}` in next) {
      idx += 1;
    }
    next[`param_${idx}`] = 14;
    this.paramsChange.emit(next);
  }

  protected removeParam(index: number): void {
    const list = [...this.rows()];
    list.splice(index, 1);
    this.emitRows(list);
  }

  protected updateKey(index: number, newKey: string): void {
    const trimmed = newKey.trim();
    if (!trimmed) {
      return;
    }
    const list = this.rows().map((r, i) =>
      i === index ? { ...r, key: trimmed } : r,
    );
    this.emitRows(list);
  }

  protected updateType(index: number, newType: ParamType): void {
    const list = this.rows().map((r, i) => {
      if (i !== index) {
        return r;
      }
      const value =
        newType === 'boolean'
          ? Boolean(r.value)
          : newType === 'number'
            ? Number(r.value) || 0
            : String(r.value);
      return { ...r, type: newType, value };
    });
    this.emitRows(list);
  }

  protected updateValue(index: number, newValue: number | string | boolean): void {
    const list = this.rows().map((r, i) => {
      if (i !== index) {
        return r;
      }
      if (r.type === 'number' && !Number.isFinite(Number(newValue))) {
        return r;
      }
      return { ...r, value: newValue };
    });
    this.emitRows(list);
  }

  private emitRows(rows: ParamRow[]): void {
    const out: StrategyParams = {};
    for (const row of rows) {
      if (row.key) {
        out[row.key] = row.value;
      }
    }
    this.paramsChange.emit(out);
  }
}
