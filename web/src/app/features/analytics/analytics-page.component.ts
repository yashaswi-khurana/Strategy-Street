import { ChangeDetectionStrategy, Component } from '@angular/core';

@Component({
  selector: 'app-analytics-page',
  standalone: true,
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="page-card">
      <header class="page-header">
        <div>
          <h1>Analytics</h1>
          <p class="muted">Sector scoring heatmaps and best-strategy-per-stock rankings.</p>
        </div>
        <span class="pill">SS-033 Target</span>
      </header>
      <div class="skeleton-panel">
        <p>Sector analytics &amp; composite scorecards will mount here in SS-033.</p>
      </div>
    </section>
  `,
})
export class AnalyticsPageComponent {}
