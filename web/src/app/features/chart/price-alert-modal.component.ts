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

import { PriceAlert, PriceAlertCondition } from './price-alerts';

@Component({
  selector: 'app-price-alert-modal',
  standalone: true,
  imports: [FormsModule],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="alert-backdrop" (click)="close.emit()" data-testid="price-alert-backdrop">
      <section
        class="alert-dialog"
        role="dialog"
        aria-modal="true"
        [attr.aria-label]="symbol() + ' price alerts'"
        data-testid="price-alert-modal"
        (click)="$event.stopPropagation()"
      >
        <header class="dialog-header">
          <div>
            <h3>Alert on {{ symbol() }}</h3>
            <p class="muted">
              @if (currentPrice(); as price) {
                Last price ₹{{ price.toFixed(2) }}
              } @else {
                Waiting for price
              }
            </p>
          </div>
          <button
            type="button"
            class="close-btn"
            aria-label="Close alerts"
            (click)="close.emit()"
            data-testid="close-price-alert-btn"
          >
            &times;
          </button>
        </header>

        <div class="create-row">
          <select
            class="field-select"
            aria-label="Alert condition"
            [ngModel]="condition()"
            (ngModelChange)="setCondition($event)"
            data-testid="price-alert-condition"
          >
            <option value="above">Crossing above</option>
            <option value="below">Crossing below</option>
          </select>
          <input
            type="number"
            class="price-input"
            aria-label="Alert price"
            placeholder="Price"
            min="0.01"
            step="0.05"
            [value]="priceText()"
            (input)="onPriceInput($event)"
            data-testid="price-alert-price"
          />
          <button
            type="button"
            class="btn-primary create-btn"
            [disabled]="!canCreate()"
            (click)="submit()"
            data-testid="price-alert-create-btn"
          >
            Create
          </button>
        </div>

        <div class="alert-list" role="list" aria-label="Price alerts">
          @for (alert of alerts(); track alert.id) {
            <div class="alert-row" data-testid="price-alert-row">
              <span class="alert-condition">{{ alert.condition === 'above' ? '↑ Above' : '↓ Below' }}</span>
              <strong class="alert-price">₹{{ alert.price.toFixed(2) }}</strong>
              <span class="alert-state" [class.fired]="alert.triggeredAt !== undefined">
                {{ alert.triggeredAt !== undefined ? 'Triggered' : 'Active' }}
              </span>
              <button
                type="button"
                class="row-delete"
                [attr.aria-label]="'Delete alert at ' + alert.price"
                (click)="remove.emit(alert.id)"
                data-testid="price-alert-delete-btn"
              >
                &times;
              </button>
            </div>
          }
          @if (alerts().length === 0) {
            <p class="muted empty-note">No alerts for {{ symbol() }}. Create one above.</p>
          }
        </div>
      </section>
    </div>
  `,
  styles: [`
    .alert-backdrop {
      position: fixed;
      inset: 0;
      z-index: 238;
      display: flex;
      align-items: center;
      justify-content: center;
      padding: 1rem;
      background: rgba(10, 13, 20, 0.72);
    }
    .alert-dialog {
      width: min(440px, 100%);
      max-height: 80vh;
      display: flex;
      flex-direction: column;
      gap: 0.65rem;
      padding: 0.85rem;
      border-radius: 6px;
      background: #1e222d;
      border: 1px solid #363a45;
      color: var(--text-primary);
      box-shadow: 0 20px 56px rgba(0, 0, 0, 0.65);
    }
    .dialog-header { display: flex; justify-content: space-between; gap: 0.75rem; }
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
    .create-row { display: flex; gap: 0.4rem; }
    .field-select, .price-input {
      min-width: 0;
      padding: 0.32rem 0.45rem;
      border-radius: 4px;
      border: 1px solid var(--border-strong);
      background: var(--bg-canvas);
      color: var(--text-primary);
      font-size: 0.78rem;
    }
    .field-select { flex: 1; }
    .price-input { width: 110px; }
    .create-btn { padding: 0.32rem 0.75rem; font-size: 0.78rem; }
    .create-btn:disabled { opacity: 0.45; cursor: not-allowed; }
    .alert-list {
      display: flex;
      flex-direction: column;
      gap: 0.3rem;
      overflow: auto;
    }
    .alert-row {
      display: flex;
      align-items: center;
      gap: 0.5rem;
      padding: 0.4rem 0.5rem;
      border-radius: 4px;
      background: var(--bg-canvas);
      font-size: 0.76rem;
    }
    .alert-condition { color: var(--text-secondary); width: 62px; }
    .alert-price { flex: 1; font-variant-numeric: tabular-nums; }
    .alert-state {
      padding: 0.08rem 0.35rem;
      border-radius: 3px;
      background: var(--accent-soft);
      color: #5b9cf6;
      font-size: 0.66rem;
      font-weight: 600;
    }
    .alert-state.fired { background: rgba(38, 166, 154, 0.16); color: #26a69a; }
    .row-delete {
      background: transparent;
      border: none;
      color: var(--text-secondary);
      cursor: pointer;
      font-size: 1rem;
      line-height: 1;
    }
    .row-delete:hover { color: #f77c80; }
    .empty-note { padding: 0.5rem 0.25rem; font-size: 0.76rem; }
  `],
})
export class PriceAlertModalComponent {
  readonly symbol = input.required<string>();
  readonly currentPrice = input<number | null>(null);
  readonly alerts = input<readonly PriceAlert[]>([]);

  readonly create = output<{ condition: PriceAlertCondition; price: number }>();
  readonly remove = output<string>();
  readonly close = output<void>();

  protected readonly condition = signal<PriceAlertCondition>('above');
  protected readonly priceText = signal<string>('');
  private readonly userEdited = signal(false);

  constructor() {
    effect(
      () => {
        const current = this.currentPrice();
        if (
          current !== null &&
          current > 0 &&
          !this.userEdited() &&
          this.priceText() === ''
        ) {
          this.priceText.set(current.toFixed(2));
        }
      },
      { allowSignalWrites: true },
    );
  }

  protected readonly effectivePrice = computed<number | null>(() => {
    const raw = this.priceText().trim();
    if (raw === '') {
      return null;
    }
    const parsed = Number(raw);
    return Number.isFinite(parsed) && parsed > 0 ? parsed : null;
  });

  protected readonly canCreate = computed(() => this.effectivePrice() !== null);

  protected setCondition(value: string): void {
    this.condition.set(value === 'below' ? 'below' : 'above');
  }

  protected onPriceInput(ev: Event): void {
    this.userEdited.set(true);
    this.priceText.set((ev.target as HTMLInputElement).value);
  }

  protected submit(): void {
    const price = this.effectivePrice();
    if (price === null || !Number.isFinite(price) || price <= 0) {
      return;
    }
    this.create.emit({ condition: this.condition(), price });
  }
}
