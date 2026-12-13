import { HttpClient, HttpContext } from '@angular/common/http';
import {
  ChangeDetectionStrategy,
  Component,
  DestroyRef,
  inject,
  signal,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { ActivatedRoute, RouterLink } from '@angular/router';
import { catchError, of } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { formatPct } from '../../shared/metric-value/metric-format';

export interface EquityPoint {
  ts: string;
  value: number;
}

export type PeriodMode = 'day' | 'week' | 'month' | 'year';

export interface PeriodReturn {
  label: string;
  returnPct: number;
}

interface StockRunResponse {
  symbol: string;
  timeframe: string;
  return_pct: number;
  equity_curve?: EquityPoint[];
  equity_url?: string;
}

interface PeriodBlock {
  title: string;
  column: string;
  rows: readonly PeriodReturn[];
}

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

/** Parse the date part of the engine's IST ISO timestamps in UTC, avoiding host-TZ drift. */
function parseDay(ts: string): Date {
  const [y, m, d] = ts.slice(0, 10).split('-').map(Number);
  return new Date(Date.UTC(y ?? 1970, (m ?? 1) - 1, d ?? 1));
}

function periodKey(date: Date, mode: PeriodMode): string {
  const y = date.getUTCFullYear();
  const m = String(date.getUTCMonth() + 1).padStart(2, '0');
  if (mode === 'year') return String(y);
  if (mode === 'month') return `${y}-${m}`;
  if (mode === 'day') return `${y}-${m}-${String(date.getUTCDate()).padStart(2, '0')}`;
  // ISO week: backtrack to Monday.
  const monday = new Date(date);
  monday.setUTCDate(date.getUTCDate() - ((date.getUTCDay() + 6) % 7));
  return monday.toISOString().slice(0, 10);
}

function periodLabel(key: string, mode: PeriodMode): string {
  if (mode === 'year') return key;
  if (mode === 'week') return `Week of ${key}`;
  const date = parseDay(key);
  if (mode === 'month') {
    return `${MONTHS[date.getUTCMonth()]} ${date.getUTCFullYear()}`;
  }
  return key;
}

/** Period return = last equity in the period vs the previous period's last equity. */
export function periodReturns(
  points: readonly EquityPoint[],
  mode: PeriodMode,
): PeriodReturn[] {
  const sorted = points
    .filter((p) => Number.isFinite(p.value) && p.ts.length >= 10)
    .sort((a, b) => a.ts.localeCompare(b.ts));
  if (sorted.length === 0) {
    return [];
  }

  const last = new Map<string, number>();
  for (const point of sorted) {
    last.set(periodKey(parseDay(point.ts), mode), point.value);
  }

  const rows: PeriodReturn[] = [];
  let previous = sorted[0]!.value; // first bar's equity is the starting capital
  for (const key of [...last.keys()].sort()) {
    const value = last.get(key)!;
    rows.push({
      label: periodLabel(key, mode),
      returnPct: previous > 0 ? (value / previous - 1) * 100 : 0,
    });
    previous = value;
  }
  return rows;
}

@Component({
  selector: 'app-stock-run-detail-page',
  standalone: true,
  imports: [RouterLink],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="detail-layout">
      <header class="page-card detail-header">
        <div>
          <h1>
            {{ symbol() }}
            <span class="muted">{{ timeframe() }}</span>
          </h1>
          <p class="muted">
            Backtest <code>{{ runId() }}</code>
            @if (totalReturn() !== null) {
              &middot; total return {{ formatPct(totalReturn()) }}
            }
          </p>
        </div>
        <div class="actions">
          <a class="btn-secondary" [routerLink]="['/backtests', runId()]">All stocks</a>
          <a
            class="btn-secondary"
            [routerLink]="['/chart']"
            [queryParams]="{ symbol: symbol(), tf: timeframe(), runId: runId() }"
          >
            Chart
          </a>
        </div>
      </header>

      @if (error()) {
        <section class="page-card muted" data-testid="stock-detail-error">{{ error() }}</section>
      }

      @for (block of blocks(); track block.title) {
        <section class="page-card period-card">
          <h3>{{ block.title }}</h3>
          @if (block.rows.length === 0) {
            <p class="muted">No data.</p>
          } @else {
            <div class="table-scroll">
              <table class="period-table" [attr.data-testid]="'period-' + block.title">
                <thead>
                  <tr>
                    <th>{{ block.column }}</th>
                    <th>Return %</th>
                  </tr>
                </thead>
                <tbody>
                  @for (row of block.rows; track row.label) {
                    <tr>
                      <td>{{ row.label }}</td>
                      <td
                        class="num"
                        [class.pos]="row.returnPct > 0"
                        [class.neg]="row.returnPct < 0"
                      >
                        {{ formatPct(row.returnPct) }}
                      </td>
                    </tr>
                  }
                </tbody>
              </table>
            </div>
          }
        </section>
      }
    </section>
  `,
  styles: [`
    .detail-layout {
      display: flex;
      flex-direction: column;
      gap: 0.9rem;
    }
    .detail-header {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 1rem;
    }
    .detail-header h1 {
      margin: 0 0 0.35rem;
      font-size: 1.15rem;
    }
    .actions {
      display: flex;
      align-items: center;
      gap: 0.6rem;
    }
    .period-card h3 {
      margin: 0 0 0.5rem;
      font-size: 1rem;
    }
    .table-scroll {
      max-height: 22rem;
      overflow: auto;
    }
    .period-table {
      width: 100%;
      border-collapse: collapse;
      font-size: 0.84rem;
    }
    .period-table th,
    .period-table td {
      padding: 0.4rem 0.6rem;
      border-bottom: 1px solid var(--border-subtle);
      text-align: left;
    }
    .period-table th:last-child,
    .period-table td.num {
      text-align: right;
    }
    .pos {
      color: var(--status-live);
    }
    .neg {
      color: var(--status-offline);
    }
  `],
})
export class StockRunDetailPageComponent {
  private readonly http = inject(HttpClient);
  private readonly route = inject(ActivatedRoute);
  private readonly destroyRef = inject(DestroyRef);

  protected readonly runId = signal('');
  protected readonly symbol = signal('');
  protected readonly timeframe = signal('');
  protected readonly totalReturn = signal<number | null>(null);
  protected readonly error = signal('');
  protected readonly blocks = signal<readonly PeriodBlock[]>([]);
  protected readonly formatPct = formatPct;

  constructor() {
    this.route.paramMap
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe((params) => {
        const runId = params.get('runId') ?? '';
        const symbol = params.get('symbol') ?? '';
        this.runId.set(runId);
        this.symbol.set(symbol);
        if (runId && symbol) {
          this.load(runId, symbol);
        }
      });
  }

  private load(runId: string, symbol: string): void {
    this.error.set('');
    this.http
      .get<StockRunResponse>(
        `/api/v1/backtests/${encodeURIComponent(runId)}/results/${encodeURIComponent(symbol)}`,
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .pipe(catchError(() => of(null)))
      .subscribe((res) => {
        if (!res) {
          this.error.set('Could not load this stock run.');
          return;
        }
        this.timeframe.set(res.timeframe ?? '');
        this.totalReturn.set(res.return_pct);
        const inline = res.equity_curve ?? [];
        if (inline.length > 0) {
          this.setBlocks(inline);
        } else if (res.equity_url) {
          this.http
            .get<{ equity?: EquityPoint[] }>(res.equity_url)
            .pipe(catchError(() => of({} as { equity?: EquityPoint[] })))
            .subscribe((artifact) => {
              const points = artifact.equity ?? [];
              if (points.length > 0) {
                this.setBlocks(points);
              } else {
                this.error.set('Equity curve is not available for this run.');
              }
            });
        } else {
          this.error.set('Equity curve is not available for this run.');
        }
      });
  }

  private setBlocks(points: readonly EquityPoint[]): void {
    this.blocks.set([
      { title: 'Day-wise returns', column: 'Date', rows: periodReturns(points, 'day') },
      { title: 'Week-wise returns', column: 'Week', rows: periodReturns(points, 'week') },
      { title: 'Month-wise returns', column: 'Month', rows: periodReturns(points, 'month') },
      { title: 'Year-wise returns', column: 'Year', rows: periodReturns(points, 'year') },
    ]);
  }
}
