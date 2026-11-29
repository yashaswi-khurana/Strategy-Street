import { HttpClient, HttpContext } from '@angular/common/http';
import {
  ChangeDetectionStrategy,
  Component,
  OnInit,
  inject,
  signal,
} from '@angular/core';
import { catchError, of } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { MarketStreamService } from '../../core/ws/market-stream.service';

export interface SubsystemStatus {
  name: string;
  status: 'ok' | 'degraded' | 'unavailable' | 'disabled' | string;
  detail?: string;
}

export interface SystemStatusResponse {
  overall: string;
  checked_at: string;
  subsystems: SubsystemStatus[];
}

@Component({
  selector: 'app-status-page',
  standalone: true,
  template: `
    <section class="status-page">
      <header class="status-header">
        <div>
          <h1>Platform Status</h1>
          <p class="subtitle">
            Subsystem health across API, TimescaleDB, Redis, Upstox Auth, and WebSocket stream.
          </p>
        </div>
        <button type="button" class="refresh-btn" (click)="refresh()" [disabled]="loading()">
          {{ loading() ? 'Checking…' : 'Refresh' }}
        </button>
      </header>

      @if (error()) {
        <div class="error-banner" role="alert">{{ error() }}</div>
      }

      @if (data(); as status) {
        <div class="overall-card" [attr.data-overall]="status.overall">
          <span class="overall-label">Overall State:</span>
          <strong class="overall-value">{{ status.overall.toUpperCase() }}</strong>
          <span class="checked-at">Last checked: {{ status.checked_at }}</span>
        </div>

        <table class="status-table">
          <thead>
            <tr>
              <th>Subsystem</th>
              <th>State</th>
              <th>Detail</th>
            </tr>
          </thead>
          <tbody>
            @for (sub of status.subsystems; track sub.name) {
              <tr>
                <td>{{ sub.name }}</td>
                <td>
                  <span class="pill" [attr.data-status]="sub.status">{{ sub.status }}</span>
                </td>
                <td class="detail">{{ sub.detail || '—' }}</td>
              </tr>
            }
            <tr>
              <td>WebSocket Market Stream</td>
              <td>
                <span class="pill" [attr.data-status]="stream.connectionState()">
                  {{ stream.connectionState() }}
                </span>
              </td>
              <td class="detail">/ws/market-stream</td>
            </tr>
          </tbody>
        </table>
      }
    </section>
  `,
  styles: [
    `
      .status-page {
        padding: 1.5rem;
        max-width: 900px;
      }
      .status-header {
        display: flex;
        justify-content: space-between;
        align-items: flex-start;
        gap: 1rem;
        margin-bottom: 1.25rem;
      }
      .subtitle {
        margin: 0.25rem 0 0;
        opacity: 0.75;
        font-size: 0.9rem;
      }
      .refresh-btn {
        padding: 0.5rem 1rem;
        border-radius: 6px;
        border: 1px solid #334155;
        background: #1e293b;
        color: #f8fafc;
        cursor: pointer;
      }
      .overall-card {
        display: flex;
        align-items: center;
        gap: 0.75rem;
        padding: 0.85rem 1rem;
        border-radius: 8px;
        border: 1px solid #334155;
        margin-bottom: 1rem;
      }
      .checked-at {
        margin-left: auto;
        font-size: 0.85rem;
        opacity: 0.75;
      }
      .status-table {
        width: 100%;
        border-collapse: collapse;
      }
      .status-table th,
      .status-table td {
        text-align: left;
        padding: 0.75rem;
        border-bottom: 1px solid #1e293b;
      }
      .pill {
        display: inline-block;
        padding: 0.2rem 0.6rem;
        border-radius: 999px;
        font-size: 0.8rem;
        font-weight: 600;
        text-transform: uppercase;
        background: #334155;
      }
      .pill[data-status='ok'],
      .pill[data-status='connected'] {
        background: #14532d;
        color: #bbf7d0;
      }
      .pill[data-status='degraded'] {
        background: #78350f;
        color: #fde68a;
      }
      .pill[data-status='unavailable'] {
        background: #7f1d1d;
        color: #fecaca;
      }
      .error-banner {
        padding: 0.75rem 1rem;
        border-radius: 6px;
        background: #7f1d1d;
        color: #fecaca;
        margin-bottom: 1rem;
      }
    `,
  ],
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class StatusPageComponent implements OnInit {
  private readonly http = inject(HttpClient);
  protected readonly stream = inject(MarketStreamService);

  protected readonly loading = signal(false);
  protected readonly error = signal<string | null>(null);
  protected readonly data = signal<SystemStatusResponse | null>(null);

  ngOnInit(): void {
    this.refresh();
  }

  refresh(): void {
    this.loading.set(true);
    this.error.set(null);
    this.http
      .get<SystemStatusResponse>('/api/v1/status', {
        context: new HttpContext().set(SKIP_ERROR_TOAST, true),
      })
      .pipe(
        catchError(() => {
          this.error.set('Unable to reach /api/v1/status');
          return of(null);
        }),
      )
      .subscribe((res) => {
        this.loading.set(false);
        if (res) {
          this.data.set(res);
        }
      });
  }
}
