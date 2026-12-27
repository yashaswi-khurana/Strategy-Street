import {
  ChangeDetectionStrategy,
  Component,
  computed,
  input,
  output,
  signal,
} from '@angular/core';
import { FormsModule } from '@angular/forms';

@Component({
  selector: 'app-compare-symbol-modal',
  standalone: true,
  imports: [FormsModule],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="compare-backdrop" (click)="close.emit()" data-testid="compare-symbol-backdrop">
      <section
        class="compare-dialog"
        role="dialog"
        aria-modal="true"
        aria-label="Compare symbol"
        data-testid="compare-symbol-modal"
        (click)="$event.stopPropagation()"
      >
        <header class="dialog-header">
          <div>
            <h3>Compare Symbol</h3>
            <p class="muted">Overlay another symbol on {{ currentSymbol() }}</p>
          </div>
          <button
            type="button"
            class="close-btn"
            aria-label="Close compare symbol"
            (click)="close.emit()"
            data-testid="close-compare-btn"
          >
            &times;
          </button>
        </header>

        <input
          type="search"
          class="text-input compare-search"
          placeholder="Search symbol (e.g. INFY)..."
          aria-label="Search compare symbol"
          [ngModel]="query()"
          (ngModelChange)="query.set($event)"
          data-testid="compare-search"
        />

        <div class="compare-list" role="listbox" aria-label="Symbols to compare">
          @if (compareSymbol()) {
            <button
              type="button"
              class="compare-option"
              (click)="select.emit('')"
              data-testid="compare-option-clear"
            >
              <span class="option-title">Clear comparison</span>
              <span class="muted">Remove overlay</span>
            </button>
          }
          @for (sym of filtered(); track sym) {
            <button
              type="button"
              class="compare-option"
              [class.active]="compareSymbol() === sym"
              (click)="select.emit(sym)"
              [attr.data-testid]="'compare-option-' + sym"
            >
              <span class="option-title">{{ sym }}</span>
              <span class="muted exch-tag">NSE</span>
            </button>
          }
          @if (filtered().length === 0) {
            <p class="muted empty-note">No matching symbols.</p>
          }
        </div>
      </section>
    </div>
  `,
  styles: [`
    .compare-backdrop { position: fixed; inset: 0; z-index: 239; display: flex; align-items: center; justify-content: center; padding: 1rem; background: rgba(10, 13, 20, 0.72); }
    .compare-dialog { width: min(480px, 100%); max-height: 80vh; display: flex; flex-direction: column; gap: 0.65rem; padding: 0.85rem; border-radius: 6px; background: #1e222d; border: 1px solid #363a45; color: var(--text-primary); box-shadow: 0 20px 56px rgba(0, 0, 0, 0.65); }
    .dialog-header { display: flex; justify-content: space-between; gap: 0.75rem; }
    .dialog-header h3 { margin: 0 0 0.15rem; font-size: 0.92rem; }
    .dialog-header p { margin: 0; font-size: 0.72rem; }
    .close-btn { background: transparent; border: none; color: var(--text-secondary); font-size: 1.2rem; line-height: 1; cursor: pointer; }
    .close-btn:hover { color: var(--text-primary); }
    .compare-search { width: 100%; }
    .compare-list { display: flex; flex-direction: column; gap: 2px; overflow: auto; min-height: 140px; }
    .compare-option { display: flex; align-items: center; justify-content: space-between; gap: 0.5rem; width: 100%; padding: 0.45rem 0.55rem; border-radius: 4px; border: 1px solid transparent; background: transparent; color: var(--text-primary); text-align: left; cursor: pointer; }
    .compare-option:hover { background: var(--bg-hover); }
    .compare-option.active { background: var(--accent-soft); border-color: rgba(41, 98, 255, 0.45); }
    .option-title { font-size: 0.8rem; font-weight: 600; }
    .exch-tag { font-size: 0.68rem; }
    .empty-note { padding: 0.5rem 0.25rem; font-size: 0.76rem; }
  `],
})
export class CompareSymbolModalComponent {
  readonly watchlist = input<readonly string[]>([]);
  readonly currentSymbol = input<string>('');
  readonly compareSymbol = input<string>('');

  readonly select = output<string>();
  readonly close = output<void>();

  protected readonly query = signal('');

  protected readonly filtered = computed<readonly string[]>(() => {
    const current = this.currentSymbol().trim().toUpperCase();
    const q = this.query().trim().toUpperCase();
    const options = this.watchlist().filter((sym) => sym.toUpperCase() !== current);
    if (!q) {
      return options.slice(0, 120);
    }
    const matches = options.filter((sym) => sym.toUpperCase().includes(q));
    if (matches.length === 0) {
      return [q];
    }
    return matches.slice(0, 120);
  });
}
