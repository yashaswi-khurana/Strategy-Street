import {
  ChangeDetectionStrategy,
  Component,
  HostListener,
  computed,
  input,
  signal,
} from '@angular/core';

import { ScoreBreakdown } from '../../core/api/generated/models/score-breakdown';
import { MetricValueComponent } from '../../shared/metric-value/metric-value.component';

export interface MatrixStrategyColumn {
  strategyId: string;
  strategyName: string;
}

export interface MatrixCellValue {
  strategyId: string;
  strategyName: string;
  symbol: string;
  score: number | null;
  returnPct: number | null;
  breakdown?: ScoreBreakdown;
}

export interface MatrixRow {
  symbol: string;
  cells: Record<string, MatrixCellValue>;
}

const ROW_HEIGHT_PX = 42;
const VIEWPORT_HEIGHT_PX = 420;
const OVERSCAN = 5;

@Component({
  selector: 'app-matrix-view',
  standalone: true,
  imports: [MetricValueComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="page-card matrix-card">
      <header class="matrix-header">
        <div>
          <h3>Stock &times; Strategy Matrix</h3>
          <p class="muted">{{ sortedRows().length }} symbols &times; {{ strategies().length }} strategies (virtual scrolled)</p>
        </div>
      </header>

      <div
        class="matrix-viewport"
        (scroll)="onScroll($event)"
        data-testid="matrix-viewport"
      >
        <table class="matrix-table">
          <thead>
            <tr>
              <th class="sticky-col sticky-head">
                <button type="button" class="sort-btn" (click)="sortBySymbol()">
                  Symbol {{ sortKey() === 'symbol' ? (sortDir() === 'asc' ? '▲' : '▼') : '' }}
                </button>
              </th>
              @for (strat of strategies(); track strat.strategyId) {
                <th class="sticky-head">
                  <button type="button" class="sort-btn" (click)="sortByStrategy(strat.strategyId)">
                    {{ strat.strategyName }}
                    {{ sortKey() === strat.strategyId ? (sortDir() === 'desc' ? '▼' : '▲') : '' }}
                  </button>
                </th>
              }
            </tr>
          </thead>
          <tbody>
            @if (topSpacerPx() > 0) {
              <tr aria-hidden="true">
                <td [attr.colspan]="strategies().length + 1" [style.height.px]="topSpacerPx()" class="spacer-cell"></td>
              </tr>
            }
            @for (row of visibleRows(); track row.symbol) {
              <tr class="matrix-row">
                <td class="sticky-col symbol-cell"><strong>{{ row.symbol }}</strong></td>
                @for (strat of strategies(); track strat.strategyId) {
                  <td>
                    @if (row.cells[strat.strategyId]; as cell) {
                      <button
                        type="button"
                        class="cell-btn"
                        (click)="openDrawer(cell)"
                        [attr.aria-label]="row.symbol + ' ' + strat.strategyName + ' score details'"
                      >
                        <app-metric-value [value]="cell.score" kind="ratio" [colorize]="false" />
                        <span class="cell-sub">
                          <app-metric-value [value]="cell.returnPct" kind="pct" />
                        </span>
                      </button>
                    } @else {
                      <span class="muted">n/a</span>
                    }
                  </td>
                }
              </tr>
            }
            @if (bottomSpacerPx() > 0) {
              <tr aria-hidden="true">
                <td [attr.colspan]="strategies().length + 1" [style.height.px]="bottomSpacerPx()" class="spacer-cell"></td>
              </tr>
            }
          </tbody>
        </table>
      </div>

      @if (selectedCell(); as cell) {
        <aside
          class="detail-drawer"
          role="dialog"
          aria-modal="true"
          [attr.aria-label]="cell.symbol + ' score breakdown'"
          data-testid="score-breakdown-drawer"
        >
          <header class="drawer-header">
            <div>
              <h4>{{ cell.symbol }} &middot; {{ cell.strategyName }}</h4>
              <p class="muted">Composite Score Breakdown</p>
            </div>
            <button
              type="button"
              class="btn-secondary"
              (click)="closeDrawer()"
              aria-label="Close score breakdown"
              data-testid="close-drawer-btn"
            >
              Close
            </button>
          </header>

          @if (cell.breakdown; as bd) {
            <dl class="breakdown-grid">
              <div><dt>Normalisation</dt><dd>{{ bd.normalisation }}</dd></div>
              <div><dt>Sharpe Component</dt><dd><app-metric-value [value]="bd.sharpe_component" kind="ratio" /></dd></div>
              <div><dt>PF Component</dt><dd><app-metric-value [value]="bd.pf_component" kind="ratio" /></dd></div>
              <div><dt>Win Rate Component</dt><dd><app-metric-value [value]="bd.win_rate_component" kind="ratio" /></dd></div>
              <div><dt>Drawdown Penalty</dt><dd><app-metric-value [value]="bd.drawdown_penalty" kind="ratio" /></dd></div>
            </dl>
          } @else {
            <p class="muted">No score breakdown available for this cell.</p>
          }
        </aside>
      }
    </section>
  `,
  styles: [`
    .matrix-card {
      position: relative;
      display: flex;
      flex-direction: column;
      gap: 0.75rem;
    }
    .matrix-header h3 {
      margin: 0 0 0.2rem;
      font-size: 1rem;
    }
    .matrix-viewport {
      height: 420px;
      overflow: auto;
      border: 1px solid var(--border-subtle);
      border-radius: 8px;
    }
    .matrix-table {
      width: 100%;
      border-collapse: collapse;
      font-size: 0.82rem;
    }
    .matrix-table th,
    .matrix-table td {
      padding: 0.35rem 0.6rem;
      border-bottom: 1px solid var(--border-subtle);
      white-space: nowrap;
    }
    .matrix-row {
      height: 42px;
    }
    .sticky-head {
      position: sticky;
      top: 0;
      z-index: 2;
      background: var(--bg-surface);
    }
    .sticky-col {
      position: sticky;
      left: 0;
      z-index: 1;
      background: var(--bg-surface);
    }
    .sticky-col.sticky-head {
      z-index: 3;
    }
    .sort-btn {
      background: transparent;
      border: none;
      color: var(--text-secondary);
      font-weight: 600;
      cursor: pointer;
    }
    .cell-btn {
      display: inline-flex;
      align-items: center;
      gap: 0.45rem;
      background: transparent;
      border: 1px solid transparent;
      border-radius: 4px;
      padding: 0.15rem 0.35rem;
      color: var(--text-primary);
      cursor: pointer;
    }
    .cell-btn:hover,
    .cell-btn:focus-visible {
      border-color: var(--accent-primary);
      background: rgba(56, 189, 248, 0.12);
    }
    .cell-sub {
      font-size: 0.75rem;
    }
    .spacer-cell {
      padding: 0 !important;
      border: none !important;
    }
    .detail-drawer {
      margin-top: 0.5rem;
      padding: 1rem;
      border-radius: 8px;
      background: var(--bg-elevated);
      border: 1px solid var(--accent-primary);
    }
    .drawer-header {
      display: flex;
      justify-content: space-between;
      align-items: center;
      margin-bottom: 0.75rem;
    }
    .drawer-header h4 {
      margin: 0 0 0.2rem;
    }
    .breakdown-grid {
      display: grid;
      grid-template-columns: repeat(5, minmax(0, 1fr));
      gap: 0.75rem;
      margin: 0;
    }
    .breakdown-grid dt {
      font-size: 0.75rem;
      color: var(--text-secondary);
    }
    .breakdown-grid dd {
      margin: 0.2rem 0 0;
      font-weight: 600;
    }
  `],
})
export class MatrixViewComponent {
  readonly strategies = input<readonly MatrixStrategyColumn[]>([]);
  readonly rows = input<readonly MatrixRow[]>([]);

  protected readonly sortKey = signal<string>('symbol');
  protected readonly sortDir = signal<'asc' | 'desc'>('asc');
  protected readonly scrollTop = signal<number>(0);
  protected readonly selectedCell = signal<MatrixCellValue | null>(null);

  protected readonly sortedRows = computed(() => {
    const key = this.sortKey();
    const dir = this.sortDir();
    const list = [...this.rows()];
    list.sort((a, b) => {
      if (key === 'symbol') {
        return dir === 'asc'
          ? a.symbol.localeCompare(b.symbol)
          : b.symbol.localeCompare(a.symbol);
      }
      const sa = a.cells[key]?.score ?? -Infinity;
      const sb = b.cells[key]?.score ?? -Infinity;
      return dir === 'desc' ? sb - sa : sa - sb;
    });
    return list;
  });

  private readonly startIndex = computed(() =>
    Math.max(0, Math.floor(this.scrollTop() / ROW_HEIGHT_PX) - OVERSCAN),
  );

  private readonly endIndex = computed(() => {
    const visibleCount = Math.ceil(VIEWPORT_HEIGHT_PX / ROW_HEIGHT_PX) + OVERSCAN * 2;
    return Math.min(this.sortedRows().length, this.startIndex() + visibleCount);
  });

  protected readonly visibleRows = computed(() =>
    this.sortedRows().slice(this.startIndex(), this.endIndex()),
  );

  protected readonly topSpacerPx = computed(
    () => this.startIndex() * ROW_HEIGHT_PX,
  );

  protected readonly bottomSpacerPx = computed(
    () => Math.max(0, (this.sortedRows().length - this.endIndex()) * ROW_HEIGHT_PX),
  );

  @HostListener('document:keydown.escape')
  protected onEscape(): void {
    this.closeDrawer();
  }

  protected onScroll(event: Event): void {
    const el = event.target as HTMLElement;
    this.scrollTop.set(el.scrollTop);
  }

  protected sortBySymbol(): void {
    if (this.sortKey() === 'symbol') {
      this.sortDir.set(this.sortDir() === 'asc' ? 'desc' : 'asc');
    } else {
      this.sortKey.set('symbol');
      this.sortDir.set('asc');
    }
  }

  protected sortByStrategy(strategyId: string): void {
    if (this.sortKey() === strategyId) {
      this.sortDir.set(this.sortDir() === 'desc' ? 'asc' : 'desc');
    } else {
      this.sortKey.set(strategyId);
      this.sortDir.set('desc');
    }
  }

  protected openDrawer(cell: MatrixCellValue): void {
    this.selectedCell.set(cell);
  }

  protected closeDrawer(): void {
    this.selectedCell.set(null);
  }
}
