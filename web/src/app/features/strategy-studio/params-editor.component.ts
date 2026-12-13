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

function parseLiteral(raw: string): number | string | boolean | undefined {
  const s = raw.trim();
  if (s === 'True') return true;
  if (s === 'False') return false;
  if (/^-?\d+(\.\d+)?$/.test(s)) return Number(s);
  const strMatch = s.match(/^(["'])(.*)\1$/);
  if (strMatch) return strMatch[2];
  return undefined;
}

function extractDictParams(code: string): StrategyParams {
  const out: StrategyParams = {};
  const dictMatch = code.match(/\bparams\s*(?::[^=]+)?=\s*\{([\s\S]*?)\}/);
  const dictBody = dictMatch?.[1];
  if (dictBody) {
    const entryRe = /["']([A-Za-z_][A-Za-z0-9_]*)["']\s*:\s*([^,\n}#]+)/g;
    for (const m of dictBody.matchAll(entryRe)) {
      const key = m[1];
      const raw = m[2];
      if (!key || raw === undefined) continue;
      const val = parseLiteral(raw);
      if (val !== undefined) out[key] = val;
    }
  }
  return out;
}

/** Scan Python strategy code for `params = {...}` and `self.params["k"]` / `.get("k", default)`. */
export function extractParamsFromCode(code: string): StrategyParams {
  const out = extractDictParams(code);
  const getRe = /\bself\.params\.get\(\s*["']([A-Za-z_][A-Za-z0-9_]*)["'](?:\s*,\s*([^)]+))?\)/g;
  for (const m of code.matchAll(getRe)) {
    const key = m[1];
    if (!key || key in out) continue;
    const val = m[2] !== undefined ? parseLiteral(m[2]) : undefined;
    out[key] = val ?? 0;
  }
  const idxRe = /\bself\.params\[\s*["']([A-Za-z_][A-Za-z0-9_]*)["']\s*\]/g;
  for (const m of code.matchAll(idxRe)) {
    const key = m[1];
    if (key && !(key in out)) out[key] = 0;
  }
  return out;
}

/** Add newly scanned keys without overwriting values the user already adjusted. */
export function mergeScannedParams(
  current: StrategyParams,
  scanned: StrategyParams,
): StrategyParams {
  let changed = false;
  const next: StrategyParams = { ...current };
  for (const [k, v] of Object.entries(scanned)) {
    if (!(k in next)) {
      next[k] = v;
      changed = true;
    }
  }
  return changed ? next : current;
}

/** Sync parameter panel values from explicit literals in `params = {...}` and add any newly scanned keys. */
export function syncParamsFromCode(
  current: StrategyParams,
  code: string,
): StrategyParams {
  const base = mergeScannedParams(current, extractParamsFromCode(code));
  const dict = extractDictParams(code);
  let changed = base !== current;
  const next: StrategyParams = { ...base };
  for (const [k, v] of Object.entries(dict)) {
    if (next[k] !== v) {
      next[k] = v;
      changed = true;
    }
  }
  return changed ? next : current;
}

function toPythonLiteral(val: number | string | boolean): string {
  if (typeof val === 'boolean') return val ? 'True' : 'False';
  if (typeof val === 'number') return Number.isFinite(val) ? String(val) : '0';
  return JSON.stringify(val);
}

/** Update matching keys inside `params = {...}` in Python code when the user edits the Parameters panel. */
export function syncCodeFromParams(
  code: string,
  params: StrategyParams,
): string {
  return code.replace(
    /(\bparams\s*(?::[^=]+)?=\s*\{)([\s\S]*?)(\})/,
    (_full, prefix: string, body: string, suffix: string) => {
      let nextBody = body;
      for (const [k, v] of Object.entries(params)) {
        const escaped = k.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
        const re = new RegExp(`(["']${escaped}["']\\s*:\\s*)([^,\\n}#]+)`, 'g');
        nextBody = nextBody.replace(re, `$1${toPythonLiteral(v)}`);
      }
      return `${prefix}${nextBody}${suffix}`;
    },
  );
}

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
