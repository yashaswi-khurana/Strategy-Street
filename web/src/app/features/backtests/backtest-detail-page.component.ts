import { ChangeDetectionStrategy, Component, inject } from '@angular/core';
import { toSignal } from '@angular/core/rxjs-interop';
import { ActivatedRoute, RouterLink } from '@angular/router';
import { map } from 'rxjs';

@Component({
  selector: 'app-backtest-detail-page',
  standalone: true,
  imports: [RouterLink],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="page-card">
      <header class="page-header">
        <div>
          <h1>Backtest Run</h1>
          <p class="muted">Run ID: <code>{{ runId() }}</code></p>
        </div>
        <a class="btn-secondary" routerLink="/backtests">Back to Backtests</a>
      </header>
      <div class="skeleton-panel">
        <p>Equity curve, drawdown &amp; trade ledger for <code>{{ runId() }}</code> will mount here in SS-032.</p>
      </div>
    </section>
  `,
})
export class BacktestDetailPageComponent {
  private readonly route = inject(ActivatedRoute);
  protected readonly runId = toSignal(
    this.route.paramMap.pipe(map((p) => p.get('runId') ?? 'unknown')),
    { initialValue: 'unknown' },
  );
}
