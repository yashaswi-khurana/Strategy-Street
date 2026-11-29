import { ChangeDetectionStrategy, Component, inject } from '@angular/core';
import { toSignal } from '@angular/core/rxjs-interop';
import { ActivatedRoute, RouterLink } from '@angular/router';
import { map } from 'rxjs';

@Component({
  selector: 'app-strategy-detail-page',
  standalone: true,
  imports: [RouterLink],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="page-card">
      <header class="page-header">
        <div>
          <h1>Strategy Detail</h1>
          <p class="muted">Strategy ID: <code>{{ id() }}</code></p>
        </div>
        <a class="btn-secondary" routerLink="/strategies">Back to Strategies</a>
      </header>
      <div class="skeleton-panel">
        <p>Version history &amp; AST diagnostics for <code>{{ id() }}</code> will mount here in SS-031.</p>
      </div>
    </section>
  `,
})
export class StrategyDetailPageComponent {
  private readonly route = inject(ActivatedRoute);
  protected readonly id = toSignal(
    this.route.paramMap.pipe(map((p) => p.get('id') ?? 'unknown')),
    { initialValue: 'unknown' },
  );
}
