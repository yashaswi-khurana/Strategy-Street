import { ChangeDetectionStrategy, Component } from '@angular/core';
import { RouterLink } from '@angular/router';

@Component({
  selector: 'app-strategies-page',
  standalone: true,
  imports: [RouterLink],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="page-card">
      <header class="page-header">
        <div>
          <h1>Strategies</h1>
          <p class="muted">Manage, version, and validate Python SDK strategies.</p>
        </div>
        <a class="btn-primary" routerLink="/strategies/new" data-testid="add-strategy-btn">+ Add Strategy</a>
      </header>
      <div class="skeleton-panel">
        <p>Strategy list &amp; Monaco editor will mount here in SS-031.</p>
      </div>
    </section>
  `,
})
export class StrategiesPageComponent {}
