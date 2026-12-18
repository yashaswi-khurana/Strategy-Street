import { HttpClient, HttpContext } from '@angular/common/http';
import {
  ChangeDetectionStrategy,
  Component,
  OnInit,
  inject,
  signal,
} from '@angular/core';
import { FormsModule } from '@angular/forms';
import { ActivatedRoute } from '@angular/router';
import { catchError, of, take } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { UiStore } from '../../core/state/ui.store';

interface SystemStatusResponse {
  subsystems: { name: string; status: string; detail?: string }[];
}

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
          Dev token:
          <strong>{{ uiStore.devToken() ? 'Token configured' : 'No token set' }}</strong>
        </p>
      </form>

      <section class="upstox-connect">
        <div>
          <h2>Upstox</h2>
          <p class="muted">
            Upstox access tokens expire daily. Reconnect here instead of opening
            the Upstox URL by hand — you will be redirected back to this page.
          </p>
          <p class="muted">
            Status: <strong>{{ upstoxStatus() }}</strong>
          </p>
        </div>
        @if (upstoxStatus() !== 'valid' && upstoxStatus() !== 'expiring') {
          <button type="button" class="btn-primary" (click)="connectUpstox()">
            Connect Upstox
          </button>
        }
      </section>
    </section>
  `,
  styles: [
    `
      .upstox-connect {
        margin-top: 1.5rem;
        padding-top: 1.25rem;
        border-top: 1px solid var(--border-subtle);
        display: flex;
        flex-direction: column;
        gap: 0.75rem;
        max-width: 560px;
      }
      .upstox-connect h2 {
        margin: 0 0 0.25rem;
        font-size: 1rem;
      }
    `,
  ],
})
export class SettingsPageComponent implements OnInit {
  private readonly route = inject(ActivatedRoute);
  private readonly http = inject(HttpClient);
  protected readonly uiStore = inject(UiStore);
  protected readonly draftToken = signal<string>(this.uiStore.devToken());
  protected readonly upstoxStatus = signal<string>('checking…');

  ngOnInit(): void {
    // The OAuth callback redirects here with ?status=connected.
    this.route.queryParams.pipe(take(1)).subscribe((params) => {
      if (params['status'] === 'connected') {
        this.uiStore.showToast({
          severity: 'success',
          message: 'Upstox connected. Token is valid until its daily expiry.',
        });
      }
    });
    this.loadUpstoxStatus();
  }

  protected connectUpstox(): void {
    // Full-page navigation: the API responds with a 302 to Upstox's login dialog.
    window.location.assign('/api/v1/admin/upstox/login');
  }

  private loadUpstoxStatus(): void {
    this.http
      .get<SystemStatusResponse>('/api/v1/status', {
        context: new HttpContext().set(SKIP_ERROR_TOAST, true),
      })
      .pipe(catchError(() => of(null)))
      .subscribe((res) => {
        const sub = res?.subsystems.find((s) => s.name === 'Upstox Auth');
        this.upstoxStatus.set(sub?.detail || sub?.status || 'unknown');
      });
  }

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
