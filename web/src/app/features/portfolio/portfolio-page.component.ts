import { HttpClient } from '@angular/common/http';
import {
  ChangeDetectionStrategy,
  Component,
  OnInit,
  computed,
  inject,
  signal,
} from '@angular/core';
import { FormsModule } from '@angular/forms';
import { EMPTY, catchError, of } from 'rxjs';

import { MetricValueComponent } from '../../shared/metric-value/metric-value.component';

interface HoldingRow {
  id: number;
  stock_id: number;
  symbol: string;
  company_name: string;
  quantity: number;
  buy_price: number;
  bought_at: string | null;
  source: string;
  current_price: number | null;
  invested: number;
  current_value: number | null;
  pnl: number | null;
  pnl_pct: number | null;
}

interface PortfolioTotals {
  invested: number;
  current_value: number;
  pnl: number;
  pnl_pct: number;
}

interface HoldingsResponse {
  holdings: HoldingRow[];
  totals: PortfolioTotals;
}

interface StockOption {
  id: number;
  symbol: string;
  name: string;
}

interface SystemStatusResponse {
  subsystems?: Array<{ name: string; detail?: string }>;
}

const EMPTY_TOTALS: PortfolioTotals = {
  invested: 0,
  current_value: 0,
  pnl: 0,
  pnl_pct: 0,
};

@Component({
  selector: 'app-portfolio-page',
  standalone: true,
  imports: [FormsModule, MetricValueComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="portfolio-layout">
      <header class="page-card portfolio-header">
        <div>
          <h1>Portfolio</h1>
          <p class="muted">
            Track holdings bought manually or imported from Upstox and compare against current prices.
          </p>
        </div>
        <div class="header-actions">
          <button
            type="button"
            class="btn-secondary"
            (click)="loadHoldings()"
            [disabled]="loading()"
          >
            Refresh
          </button>
          <button
            type="button"
            class="btn-secondary"
            (click)="importFromUpstox()"
            [disabled]="importing()"
            data-testid="import-upstox-btn"
          >
            {{ importing() ? 'Importing...' : 'Sync from Upstox' }}
          </button>
        </div>
      </header>

      <div class="summary-grid">
        <div class="page-card summary-tile">
          <span class="muted">Invested</span>
          <app-metric-value [value]="totals().invested" kind="money" [colorize]="false" />
        </div>
        <div class="page-card summary-tile">
          <span class="muted">Current Value</span>
          <app-metric-value [value]="totals().current_value" kind="money" [colorize]="false" />
        </div>
        <div class="page-card summary-tile">
          <span class="muted">Unrealized P&amp;L</span>
          <app-metric-value [value]="totals().pnl" kind="money" />
        </div>
        <div class="page-card summary-tile">
          <span class="muted">Return</span>
          <app-metric-value [value]="totals().pnl_pct" kind="pct" />
        </div>
      </div>

      <div class="portfolio-grid">
        <section class="page-card holdings-card">
          <h2>Holdings ({{ holdings().length }})</h2>

          @if (loading() && holdings().length === 0) {
            <div class="skeleton-panel"><p>Loading holdings...</p></div>
          } @else if (holdings().length === 0) {
            <div class="skeleton-panel" data-testid="holdings-empty">
              <p>No holdings yet. Add a buy using the form or sync from Upstox.</p>
            </div>
          } @else {
            <div class="table-wrap">
              <table class="holdings-table" data-testid="holdings-table">
                <thead>
                  <tr>
                    <th>Stock</th>
                    <th class="num">Qty</th>
                    <th class="num">Buy Price</th>
                    <th>Bought</th>
                    <th class="num">Current Price</th>
                    <th class="num">Invested</th>
                    <th class="num">Current Value</th>
                    <th class="num">P&amp;L</th>
                    <th class="num">P&amp;L %</th>
                    <th></th>
                  </tr>
                </thead>
                <tbody>
                  @for (h of holdings(); track h.id) {
                    <tr>
                      <td>
                        <strong>{{ h.symbol }}</strong>
                        <div class="company-name">{{ h.company_name }}</div>
                      </td>
                      <td class="num">{{ h.quantity }}</td>
                      <td class="num"><app-metric-value [value]="h.buy_price" kind="money" [colorize]="false" /></td>
                      <td>{{ h.bought_at ? h.bought_at.slice(0, 10) : '—' }}</td>
                      <td class="num">
                        @if (h.current_price !== null) {
                          <app-metric-value [value]="h.current_price" kind="money" [colorize]="false" />
                        } @else {
                          <span class="muted">n/a</span>
                        }
                      </td>
                      <td class="num"><app-metric-value [value]="h.invested" kind="money" [colorize]="false" /></td>
                      <td class="num">
                        <app-metric-value [value]="h.current_value" kind="money" [colorize]="false" />
                      </td>
                      <td class="num"><app-metric-value [value]="h.pnl" kind="money" /></td>
                      <td class="num"><app-metric-value [value]="h.pnl_pct" kind="pct" /></td>
                      <td>
                        <button
                          type="button"
                          class="btn-danger"
                          [attr.aria-label]="'Remove ' + h.symbol + ' holding'"
                          (click)="removeHolding(h)"
                          data-testid="remove-holding-btn"
                        >
                          Remove
                        </button>
                      </td>
                    </tr>
                  }
                </tbody>
              </table>
            </div>
          }
        </section>

        <aside class="page-card add-form-card">
          <h2>Add Holding</h2>
          <form class="add-form" (ngSubmit)="submitHolding()">
            <label class="field">
              <span class="field-label">Stock Symbol</span>
              <input
                type="text"
                name="symbol"
                class="text-input"
                list="portfolio-stock-symbols"
                placeholder="e.g. RELIANCE"
                [ngModel]="symbol()"
                (ngModelChange)="symbol.set($event)"
                required
                data-testid="holding-symbol-input"
              />
              <datalist id="portfolio-stock-symbols">
                @for (s of stockOptions(); track s.id) {
                  <option [value]="s.symbol">{{ s.name }}</option>
                }
              </datalist>
            </label>

            <div class="two-col">
              <label class="field">
                <span class="field-label">Quantity</span>
                <input
                  type="number"
                  name="quantity"
                  class="text-input"
                  min="1"
                  step="1"
                  [ngModel]="quantity()"
                  (ngModelChange)="quantity.set(+$event)"
                  required
                  data-testid="holding-qty-input"
                />
              </label>

              <label class="field">
                <span class="field-label">Buy Price (INR)</span>
                <input
                  type="number"
                  name="buyPrice"
                  class="text-input"
                  min="0.01"
                  step="0.01"
                  [ngModel]="buyPrice()"
                  (ngModelChange)="buyPrice.set(+$event)"
                  required
                  data-testid="holding-price-input"
                />
              </label>
            </div>

            <label class="field">
              <span class="field-label">Bought On</span>
              <input
                type="date"
                name="boughtAt"
                class="text-input"
                [ngModel]="boughtAt()"
                (ngModelChange)="boughtAt.set($event)"
                [max]="today()"
              />
            </label>

            @if (formError()) {
              <span class="field-error" role="alert">{{ formError() }}</span>
            }
            @if (importStatus()) {
              <span class="import-status" role="status">{{ importStatus() }}</span>
            }

            <button
              type="submit"
              class="btn-primary"
              [disabled]="saving()"
              data-testid="holding-submit-btn"
            >
              {{ saving() ? 'Saving...' : 'Add Holding' }}
            </button>
          </form>
        </aside>
      </div>
    </section>
  `,
  styles: [`
    .portfolio-layout {
      display: flex;
      flex-direction: column;
      gap: 0.9rem;
    }
    .portfolio-header {
      display: flex;
      align-items: center;
      justify-content: space-between;
      flex-wrap: wrap;
      gap: 0.75rem;
    }
    .portfolio-header h1 {
      margin: 0 0 0.2rem;
      font-size: 1.2rem;
    }
    .header-actions {
      display: flex;
      gap: 0.5rem;
    }
    .summary-grid {
      display: grid;
      grid-template-columns: repeat(4, minmax(0, 1fr));
      gap: 0.9rem;
    }
    .summary-tile {
      display: flex;
      flex-direction: column;
      gap: 0.35rem;
      font-size: 1.05rem;
      font-weight: 600;
    }
    .portfolio-grid {
      display: grid;
      grid-template-columns: minmax(0, 1fr) 320px;
      gap: 0.9rem;
      align-items: start;
    }
    .holdings-card h2,
    .add-form-card h2 {
      margin: 0 0 0.75rem;
      font-size: 1rem;
    }
    .table-wrap {
      overflow-x: auto;
    }
    .holdings-table {
      width: 100%;
      border-collapse: collapse;
      font-size: 0.82rem;
    }
    .holdings-table th,
    .holdings-table td {
      padding: 0.55rem 0.5rem;
      border-bottom: 1px solid var(--border-subtle);
      text-align: left;
      vertical-align: top;
    }
    .holdings-table th {
      color: var(--text-secondary);
      font-weight: 500;
      white-space: nowrap;
    }
    .holdings-table .num {
      text-align: right;
      font-variant-numeric: tabular-nums;
      white-space: nowrap;
    }
    .company-name {
      color: var(--text-secondary);
      font-size: 0.72rem;
    }
    .add-form {
      display: flex;
      flex-direction: column;
      gap: 0.7rem;
    }
    .two-col {
      display: grid;
      grid-template-columns: repeat(2, minmax(0, 1fr));
      gap: 0.5rem;
    }
    .field {
      display: flex;
      flex-direction: column;
      gap: 0.25rem;
    }
    .field-error {
      color: var(--status-offline);
      font-size: 0.78rem;
    }
    .import-status {
      color: var(--status-live);
      font-size: 0.78rem;
    }
    @media (max-width: 1024px) {
      .portfolio-grid {
        grid-template-columns: minmax(0, 1fr);
      }
      .summary-grid {
        grid-template-columns: repeat(2, minmax(0, 1fr));
      }
    }
  `],
})
export class PortfolioPageComponent implements OnInit {
  private readonly http = inject(HttpClient);

  protected readonly holdings = signal<readonly HoldingRow[]>([]);
  protected readonly totals = signal<PortfolioTotals>(EMPTY_TOTALS);
  protected readonly stockOptions = signal<readonly StockOption[]>([]);
  protected readonly loading = signal<boolean>(false);
  protected readonly saving = signal<boolean>(false);
  protected readonly importing = signal<boolean>(false);

  protected readonly symbol = signal<string>('');
  protected readonly quantity = signal<number>(1);
  protected readonly buyPrice = signal<number>(0);
  protected readonly today = signal<string>(new Date().toISOString().slice(0, 10));
  protected readonly boughtAt = signal<string>(new Date().toISOString().slice(0, 10));

  protected readonly formError = computed(() => {
    if (!this.symbol().trim()) {
      return 'Enter a stock symbol.';
    }
    if (!(this.quantity() > 0)) {
      return 'Quantity must be greater than 0.';
    }
    if (!(this.buyPrice() > 0)) {
      return 'Buy price must be greater than 0.';
    }
    return '';
  });
  protected readonly importStatus = signal<string>('');

  ngOnInit(): void {
    this.loadHoldings();
    this.http
      .get<{ stocks?: StockOption[] }>('/api/v1/stocks')
      .pipe(catchError(() => of({ stocks: [] as StockOption[] })))
      .subscribe((res) => this.stockOptions.set(res.stocks ?? []));
    // Auto-import broker holdings when Upstox is connected so they appear right after login.
    this.http
      .get<SystemStatusResponse>('/api/v1/status')
      .pipe(catchError(() => of(null)))
      .subscribe((res) => {
        const detail = res?.subsystems?.find(
          (s) => s.name === 'Upstox Auth',
        )?.detail;
        if (detail === 'valid' || detail === 'expiring') {
          this.importFromUpstox();
        }
      });
  }

  protected loadHoldings(): void {
    this.loading.set(true);
    this.http
      .get<HoldingsResponse>('/api/v1/portfolio/holdings')
      .pipe(catchError(() => of({ holdings: [], totals: EMPTY_TOTALS })))
      .subscribe((res) => {
        this.holdings.set(res.holdings ?? []);
        this.totals.set(res.totals ?? EMPTY_TOTALS);
        this.loading.set(false);
      });
  }

  protected submitHolding(): void {
    if (this.formError() || this.saving()) {
      return;
    }
    this.saving.set(true);
    this.http
      .post('/api/v1/portfolio/holdings', {
        symbol: this.symbol().trim().toUpperCase(),
        quantity: this.quantity(),
        buy_price: this.buyPrice(),
        bought_at: this.boughtAt(),
      })
      .pipe(catchError(() => of(null)))
      .subscribe((res) => {
        this.saving.set(false);
        if (res === null) {
          return;
        }
        this.symbol.set('');
        this.quantity.set(1);
        this.buyPrice.set(0);
        this.loadHoldings();
      });
  }

  protected removeHolding(h: HoldingRow): void {
    this.http
      .delete(`/api/v1/portfolio/holdings/${h.id}`)
      .pipe(catchError(() => EMPTY))
      .subscribe(() => this.loadHoldings());
  }

  protected importFromUpstox(): void {
    this.importing.set(true);
    this.importStatus.set('');
    this.http
      .post<{ imported: number; skipped: number }>(
        '/api/v1/portfolio/import-upstox',
        {},
      )
      .pipe(catchError(() => of(null)))
      .subscribe((res) => {
        this.importing.set(false);
        if (!res) {
          return;
        }
        const skipped = res.skipped > 0 ? ` (${res.skipped} skipped — not in local stock list)` : '';
        this.importStatus.set(`Imported ${res.imported} holdings from Upstox${skipped}.`);
        this.loadHoldings();
      });
  }
}
