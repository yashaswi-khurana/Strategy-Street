import { HttpClient, HttpContext } from '@angular/common/http';
import {
  ChangeDetectionStrategy,
  Component,
  OnInit,
  inject,
  signal,
} from '@angular/core';
import { RouterLink } from '@angular/router';
import { FormsModule } from '@angular/forms';
import { catchError, of } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { StockStore } from '../../core/state/stock.store';

interface StrategySummary {
  id: string;
  name: string;
  description: string;
  current_version: number;
  latest_version_id?: string;
}

@Component({
  selector: 'app-strategies-page',
  standalone: true,
  imports: [RouterLink, FormsModule],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="page-card strategies-page">
      <header class="page-header">
        <div>
          <h1>Strategies</h1>
          <p class="muted">Manage, version, and backtest your saved Python SDK strategies.</p>
        </div>
        <div class="strategy-header-actions">
          <a class="btn-secondary" routerLink="/composer" data-testid="open-composer-btn">+ New Combination</a>
          <a class="btn-primary" routerLink="/strategies/new" data-testid="add-strategy-btn">+ Add Strategy</a>
        </div>
      </header>

      @if (loading()) {
        <div class="skeleton-panel">
          <p>Loading strategies...</p>
        </div>
      } @else if (strategies().length === 0) {
        <div class="skeleton-panel">
          <p>No saved strategies yet. Click <strong>+ Add Strategy</strong> to create your first one.</p>
        </div>
      } @else {
        @if (errorMessage()) {
          <p class="error-banner" role="alert" data-testid="strategies-error">
            {{ errorMessage() }}
          </p>
        }
        <div class="strategies-list" data-testid="strategies-list">
          @for (st of strategies(); track st.id) {
            <div class="strategy-row" [attr.data-testid]="'strategy-row-' + st.id">
              @if (editingId() === st.id) {
                <div class="strategy-edit">
                  <label class="edit-field">
                    <span class="muted">Name</span>
                    <input
                      class="text-input"
                      aria-label="Strategy name"
                      [ngModel]="editName()"
                      (ngModelChange)="editName.set($event)"
                      [attr.data-testid]="'edit-name-' + st.id"
                    />
                  </label>
                  <label class="edit-field">
                    <span class="muted">Description</span>
                    <input
                      class="text-input"
                      aria-label="Strategy description"
                      [ngModel]="editDescription()"
                      (ngModelChange)="editDescription.set($event)"
                      [attr.data-testid]="'edit-description-' + st.id"
                    />
                  </label>
                </div>
                <div class="strategy-actions">
                  <button
                    type="button"
                    class="btn-primary"
                    (click)="saveEdit(st)"
                    [disabled]="busy()"
                    [attr.data-testid]="'save-strategy-' + st.id"
                  >
                    {{ busy() ? 'Saving…' : 'Save' }}
                  </button>
                  <button
                    type="button"
                    class="btn-secondary"
                    (click)="cancelEdit()"
                    [disabled]="busy()"
                  >
                    Cancel
                  </button>
                </div>
              } @else {
                <div class="strategy-info">
                  <div class="strategy-title">
                    <strong>{{ st.name }}</strong>
                    <span class="version-badge">v{{ st.current_version }}</span>
                  </div>
                  @if (st.description) {
                    <p class="muted strategy-desc">{{ st.description }}</p>
                  }
                </div>
                <div class="strategy-actions">
                  @if (confirmingDeleteId() === st.id) {
                    <span class="muted delete-prompt">Delete “{{ st.name }}”?</span>
                    <button
                      type="button"
                      class="btn-danger"
                      (click)="confirmDelete(st)"
                      [disabled]="busy()"
                      [attr.data-testid]="'confirm-delete-' + st.id"
                    >
                      {{ busy() ? 'Deleting…' : 'Confirm delete' }}
                    </button>
                    <button
                      type="button"
                      class="btn-secondary"
                      (click)="cancelDelete()"
                      [disabled]="busy()"
                    >
                      Cancel
                    </button>
                  } @else {
                    <a
                      class="btn-secondary"
                      [routerLink]="['/chart']"
                      [queryParams]="{ strategy: st.id, symbol: stockStore.symbol() }"
                      [attr.data-testid]="'view-chart-' + st.id"
                    >
                      View chart
                    </a>
                    <button
                      type="button"
                      class="btn-secondary"
                      (click)="startEdit(st)"
                      [attr.data-testid]="'edit-strategy-' + st.id"
                    >
                      Edit
                    </button>
                    <button
                      type="button"
                      class="btn-danger"
                      (click)="requestDelete(st)"
                      [attr.data-testid]="'delete-strategy-' + st.id"
                    >
                      Delete
                    </button>
                    <a
                      class="btn-secondary"
                      [routerLink]="['/composer', st.id]"
                      [attr.data-testid]="'open-builder-' + st.id"
                    >
                      Builder
                    </a>
                    <a
                      class="btn-primary"
                      [routerLink]="['/strategies', st.id]"
                      [attr.data-testid]="'open-strategy-' + st.id"
                    >
                      Open &amp; Backtest
                    </a>
                  }
                </div>
              }
            </div>
          }
        </div>
      }
    </section>
  `,
  styles: [`
    .strategies-page {
      display: flex;
      flex-direction: column;
      gap: 0.9rem;
    }
    .strategy-header-actions {
      display: flex;
      gap: 0.5rem;
      flex-wrap: wrap;
    }
    .strategies-list {
      display: flex;
      flex-direction: column;
      gap: 0.55rem;
    }
    .strategy-row {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 1rem;
      padding: 0.85rem 1rem;
      border-radius: 8px;
      background: var(--bg-elevated);
      border: 1px solid var(--border-subtle);
    }
    .strategy-title {
      display: flex;
      align-items: center;
      gap: 0.5rem;
    }
    .version-badge {
      padding: 0.12rem 0.45rem;
      border-radius: 999px;
      font-size: 0.72rem;
      font-weight: 600;
      background: var(--bg-surface);
      border: 1px solid var(--border-subtle);
      color: var(--accent-primary);
    }
    .strategy-desc {
      margin: 0.25rem 0 0;
      font-size: 0.85rem;
    }
    .strategy-actions {
      display: flex;
      align-items: center;
      gap: 0.5rem;
      flex-shrink: 0;
    }
    .error-banner {
      margin: 0;
      padding: 0.5rem 0.75rem;
      border-radius: 6px;
      border: 1px solid rgba(248, 113, 113, 0.4);
      background: rgba(248, 113, 113, 0.12);
      color: #fca5a5;
      font-size: 0.85rem;
    }
    .strategy-edit {
      display: flex;
      flex: 1;
      flex-wrap: wrap;
      align-items: center;
      gap: 0.6rem;
    }
    .edit-field {
      display: inline-flex;
      align-items: center;
      gap: 0.35rem;
      font-size: 0.8rem;
      flex: 1 1 180px;
    }
    .edit-field .text-input {
      flex: 1;
      min-width: 0;
    }
    .delete-prompt {
      font-size: 0.82rem;
    }
  `],
})
export class StrategiesPageComponent implements OnInit {
  private readonly http = inject(HttpClient);
  protected readonly stockStore = inject(StockStore);
  protected readonly strategies = signal<readonly StrategySummary[]>([]);
  protected readonly loading = signal<boolean>(true);
  protected readonly editingId = signal<string | null>(null);
  protected readonly editName = signal<string>('');
  protected readonly editDescription = signal<string>('');
  protected readonly confirmingDeleteId = signal<string | null>(null);
  protected readonly busy = signal<boolean>(false);
  protected readonly errorMessage = signal<string>('');

  ngOnInit(): void {
    this.http
      .get<{ strategies?: StrategySummary[] }>('/api/v1/strategies', {
        context: new HttpContext().set(SKIP_ERROR_TOAST, true),
      })
      .pipe(catchError(() => of({ strategies: [] })))
      .subscribe((res) => {
        this.strategies.set(res.strategies ?? []);
        this.loading.set(false);
      });
  }

  protected startEdit(st: StrategySummary): void {
    this.editingId.set(st.id);
    this.editName.set(st.name);
    this.editDescription.set(st.description ?? '');
    this.confirmingDeleteId.set(null);
    this.errorMessage.set('');
  }

  protected cancelEdit(): void {
    this.editingId.set(null);
    this.errorMessage.set('');
  }

  protected saveEdit(st: StrategySummary): void {
    const name = this.editName().trim();
    if (!name) {
      this.errorMessage.set('Strategy name cannot be empty.');
      return;
    }
    this.busy.set(true);
    this.errorMessage.set('');
    this.http
      .patch<StrategySummary>(
        `/api/v1/strategies/${encodeURIComponent(st.id)}`,
        { name, description: this.editDescription().trim() },
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .subscribe({
        next: (updated) => {
          this.strategies.update((list) =>
            list.map((item) => (item.id === st.id ? { ...item, ...updated } : item)),
          );
          this.editingId.set(null);
          this.busy.set(false);
        },
        error: (err: unknown) => {
          this.busy.set(false);
          this.errorMessage.set(this.describeError(err, 'Could not save strategy.'));
        },
      });
  }

  protected requestDelete(st: StrategySummary): void {
    this.confirmingDeleteId.set(st.id);
    this.editingId.set(null);
    this.errorMessage.set('');
  }

  protected cancelDelete(): void {
    this.confirmingDeleteId.set(null);
  }

  protected confirmDelete(st: StrategySummary): void {
    this.busy.set(true);
    this.errorMessage.set('');
    this.http
      .delete<void>(`/api/v1/strategies/${encodeURIComponent(st.id)}`, {
        context: new HttpContext().set(SKIP_ERROR_TOAST, true),
      })
      .subscribe({
        next: () => this.finishDelete(st.id),
        error: (err: unknown) => {
          const status = (err as { status?: number }).status;
          if (status === 404) {
            this.finishDelete(st.id);
            return;
          }
          this.busy.set(false);
          this.errorMessage.set(this.describeError(err, 'Could not delete strategy.'));
        },
      });
  }

  private finishDelete(strategyId: string): void {
    this.strategies.update((list) => list.filter((item) => item.id !== strategyId));
    this.confirmingDeleteId.set(null);
    this.busy.set(false);
  }

  private describeError(err: unknown, fallback: string): string {
    const body = (err as { error?: { error?: { message?: string } } }).error?.error;
    return body?.message || fallback;
  }
}
