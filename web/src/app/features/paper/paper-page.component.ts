import { ChangeDetectionStrategy, Component } from '@angular/core';

@Component({
  selector: 'app-paper-page',
  standalone: true,
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="page-card">
      <header class="page-header">
        <div>
          <h1>Paper Trading</h1>
          <p class="muted">Live paper deployments, kill-switch controls, and rolling P&amp;L.</p>
        </div>
        <span class="pill">SS-033 Target</span>
      </header>
      <div class="skeleton-panel">
        <p>Paper deployment cards &amp; live order blotter will mount here in SS-033.</p>
      </div>
    </section>
  `,
})
export class PaperPageComponent {}
