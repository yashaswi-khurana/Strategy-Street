import { ChangeDetectionStrategy, Component } from '@angular/core';
import { RouterLink } from '@angular/router';

@Component({
  selector: 'app-backtests-page',
  standalone: true,
  imports: [RouterLink],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="page-card">
      <header class="page-header">
        <div>
          <h1>Backtests</h1>
          <p class="muted">Launch and compare multi-stock deterministic backtest runs.</p>
        </div>
        <a class="btn-secondary" routerLink="/backtests/sample-run">Inspect Sample Run</a>
      </header>
      <div class="skeleton-panel">
        <p>Backtest launcher &amp; run table will mount here in SS-032.</p>
      </div>
    </section>
  `,
})
export class BacktestsPageComponent {}
