import { ChangeDetectionStrategy, Component, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { UiStore } from '../../core/state/ui.store';

@Component({
  selector: 'app-settings-page',
  standalone: true,
  imports: [FormsModule],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="page-card">
      <header class="page-header">
        <div>
          <h1>Settings</h1>
          <p class="muted">Development token injector (real auth UI is a follow-up issue).</p>
        </div>
        <span class="pill">Dev Mode</span>
      </header>

      <form class="token-form" (ngSubmit)="saveToken()">
        <label class="field-label" for="dev-token-input">Bearer Auth Token</label>
        <div class="token-row">
          <input
            id="dev-token-input"
            type="password"
            name="devToken"
            class="text-input"
            [ngModel]="draftToken()"
            (ngModelChange)="draftToken.set($event)"
            placeholder="Paste dev JWT / Bearer token"
          />
          <button type="submit" class="btn-primary">Save Token</button>
          <button type="button" class="btn-secondary" (click)="clearToken()">Clear</button>
        </div>
        <p class="muted">
          Status:
          <strong>{{ uiStore.devToken() ? 'Token configured' : 'No token set' }}</strong>
        </p>
      </form>
    </section>
  `,
})
export class SettingsPageComponent {
  protected readonly uiStore = inject(UiStore);
  protected readonly draftToken = signal<string>(this.uiStore.devToken());

  protected saveToken(): void {
    this.uiStore.setDevToken(this.draftToken());
    this.uiStore.showToast({
      severity: 'success',
      message: 'Development token updated.',
    });
  }

  protected clearToken(): void {
    this.draftToken.set('');
    this.uiStore.clearDevToken();
    this.uiStore.showToast({
      severity: 'info',
      message: 'Development token cleared.',
    });
  }
}
