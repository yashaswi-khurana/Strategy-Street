import { ChangeDetectionStrategy, Component, inject } from '@angular/core';
import { StockStore } from '../../core/state/stock.store';
import { TimeframeStore } from '../../core/state/timeframe.store';

@Component({
  selector: 'app-chart-page',
  standalone: true,
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="page-card">
      <header class="page-header">
        <div>
          <h1>Chart Workspace</h1>
          <p class="muted">
            Active instrument: <strong>{{ stockStore.symbol() }}</strong>
            &middot; Timeframe: <strong>{{ timeframeStore.timeframe() }}</strong>
          </p>
        </div>
        <span class="pill">SS-030 Target</span>
      </header>
      <div class="skeleton-panel" aria-label="Chart workspace placeholder">
        <p>Lightweight-charts canvas &amp; indicator overlays will mount here in SS-030.</p>
      </div>
    </section>
  `,
})
export class ChartPageComponent {
  protected readonly stockStore = inject(StockStore);
  protected readonly timeframeStore = inject(TimeframeStore);
}
