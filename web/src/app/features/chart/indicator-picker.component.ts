import {
  ChangeDetectionStrategy,
  Component,
  computed,
  input,
  output,
  signal,
} from '@angular/core';
import { FormsModule } from '@angular/forms';

import {
  INDICATOR_CATALOG,
  IndicatorCategory,
} from './builtin-indicators';
import { BuiltinIndicatorInstance } from './chart.models';

type CategoryFilter = 'All' | IndicatorCategory;

@Component({
  selector: 'app-indicator-picker',
  standalone: true,
  imports: [FormsModule],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div
      class="indicator-backdrop"
      (click)="close.emit()"
      data-testid="indicator-picker-backdrop"
    >
      <section
        class="indicator-dialog"
        role="dialog"
        aria-modal="true"
        aria-label="Indicators"
        data-testid="indicator-picker-modal"
        (click)="$event.stopPropagation()"
      >
        <header class="dialog-header">
          <div>
            <h3>Indicators</h3>
            <p class="muted">{{ symbol() }} &middot; add built-in studies to this chart</p>
          </div>
          <button
            type="button"
            class="close-btn"
            aria-label="Close indicator picker"
            (click)="close.emit()"
            data-testid="close-indicator-picker-btn"
          >
            &times;
          </button>
        </header>

        <input
          type="search"
          class="text-input indicator-search"
          placeholder="Search indicators (e.g. EMA, RSI, VWAP)..."
          aria-label="Search indicators"
          [ngModel]="query()"
          (ngModelChange)="query.set($event)"
          data-testid="indicator-search"
        />

        <div class="category-row" role="tablist" aria-label="Indicator categories">
          @for (cat of categories; track cat) {
            <button
              type="button"
              role="tab"
              class="category-chip"
              [class.active]="category() === cat"
              [attr.aria-selected]="category() === cat"
              (click)="category.set(cat)"
              [attr.data-testid]="'indicator-category-' + cat"
            >
              {{ cat }}
            </button>
          }
        </div>

        <div class="indicator-list" role="listbox" aria-label="Built-in indicators">
          @for (def of filtered(); track def.id) {
            <button
              type="button"
              class="indicator-option"
              (click)="add.emit(def.id)"
              [attr.data-testid]="'indicator-option-' + def.id"
            >
              <span class="option-main">
                <span class="option-title">{{ def.name }}</span>
                <span class="option-tag">{{ def.shortName }} &middot; {{ def.category }}</span>
                <span class="option-desc">{{ def.description }}</span>
              </span>
              <span class="option-add" aria-hidden="true">+</span>
            </button>
          }
          @if (filtered().length === 0) {
            <p class="muted empty-note">No indicators match “{{ query() }}”.</p>
          }
        </div>

        <footer class="dialog-footer">
          <span class="muted active-count">
            {{ instances().length }} active on chart
          </span>
          <button type="button" class="btn-secondary" (click)="close.emit()">Close</button>
        </footer>
      </section>
    </div>
  `,
  styles: [`
    .indicator-backdrop {
      position: fixed;
      inset: 0;
      z-index: 240;
      display: flex;
      align-items: center;
      justify-content: center;
      padding: 1rem;
      background: rgba(10, 13, 20, 0.72);
    }
    .indicator-dialog {
      width: min(640px, 100%);
      max-height: 82vh;
      display: flex;
      flex-direction: column;
      gap: 0.65rem;
      padding: 0.85rem;
      border-radius: 6px;
      background: #1e222d;
      border: 1px solid #363a45;
      box-shadow: 0 20px 56px rgba(0, 0, 0, 0.65);
    }
    .dialog-header, .dialog-footer {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 0.75rem;
    }
    .dialog-header h3 { margin: 0 0 0.15rem; font-size: 0.95rem; }
    .dialog-header p { margin: 0; }
    .close-btn {
      background: transparent;
      border: none;
      color: var(--text-secondary);
      font-size: 1.2rem;
      line-height: 1;
      cursor: pointer;
    }
    .close-btn:hover { color: var(--text-primary); }
    .indicator-search { width: 100%; }
    .category-row { display: flex; flex-wrap: wrap; gap: 0.3rem; }
    .category-chip {
      padding: 0.2rem 0.55rem;
      border-radius: 4px;
      border: 1px solid var(--border-subtle);
      background: transparent;
      color: var(--text-secondary);
      font-size: 0.72rem;
      cursor: pointer;
    }
    .category-chip:hover { color: var(--text-primary); background: var(--bg-hover); }
    .category-chip.active {
      color: #5b9cf6;
      border-color: rgba(41, 98, 255, 0.5);
      background: var(--accent-soft);
    }
    .indicator-list {
      display: flex;
      flex-direction: column;
      gap: 2px;
      overflow: auto;
      min-height: 160px;
      padding-right: 0.15rem;
    }
    .indicator-option {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 0.75rem;
      width: 100%;
      padding: 0.5rem 0.6rem;
      border-radius: 4px;
      border: 1px solid transparent;
      background: transparent;
      color: var(--text-primary);
      text-align: left;
      cursor: pointer;
    }
    .indicator-option:hover {
      background: var(--bg-hover);
      border-color: var(--border-subtle);
    }
    .option-main { display: flex; flex-direction: column; gap: 0.12rem; min-width: 0; }
    .option-title { font-size: 0.82rem; font-weight: 600; }
    .option-tag { font-size: 0.68rem; color: #5b9cf6; }
    .option-desc { font-size: 0.72rem; color: var(--text-secondary); }
    .option-add {
      font-size: 1.1rem;
      color: var(--text-secondary);
      flex-shrink: 0;
    }
    .indicator-option:hover .option-add { color: #5b9cf6; }
    .empty-note { padding: 0.75rem 0.25rem; }
    .active-count { font-size: 0.74rem; }
  `],
})
export class IndicatorPickerComponent {
  readonly symbol = input<string>('');
  readonly instances = input<readonly BuiltinIndicatorInstance[]>([]);

  readonly add = output<string>();
  readonly close = output<void>();

  protected readonly categories: readonly CategoryFilter[] = [
    'All',
    'Trend',
    'Levels',
    'Momentum',
    'Volatility',
    'Volume',
  ];
  protected readonly query = signal('');
  protected readonly category = signal<CategoryFilter>('All');

  protected readonly filtered = computed(() => {
    const q = this.query().trim().toLowerCase();
    const cat = this.category();
    return INDICATOR_CATALOG.filter((def) => {
      if (cat !== 'All' && def.category !== cat) {
        return false;
      }
      if (!q) {
        return true;
      }
      return (
        def.name.toLowerCase().includes(q) ||
        def.shortName.toLowerCase().includes(q) ||
        def.description.toLowerCase().includes(q) ||
        def.category.toLowerCase().includes(q)
      );
    });
  });
}
