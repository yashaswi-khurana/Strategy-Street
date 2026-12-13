import { Injectable, computed, signal } from '@angular/core';

export type ToastSeverity = 'info' | 'success' | 'warning' | 'error';

export interface ToastMessage {
  id: string;
  severity: ToastSeverity;
  code?: string;
  message: string;
  requestId?: string;
}

export interface ShowToastInput {
  severity?: ToastSeverity;
  code?: string;
  message: string;
  requestId?: string;
  durationMs?: number;
}

const DEV_TOKEN_STORAGE_KEY = 'ss_dev_auth_token';

@Injectable({ providedIn: 'root' })
export class UiStore {
  private readonly _toasts = signal<readonly ToastMessage[]>([]);
  private readonly _activeRequests = signal<number>(0);
  private readonly _sideNavOpen = signal<boolean>(true);
  private readonly _devToken = signal<string>(this.readStoredToken());
  private toastCounter = 0;

  readonly toasts = this._toasts.asReadonly();
  readonly isLoading = computed(() => this._activeRequests() > 0);
  readonly sideNavOpen = this._sideNavOpen.asReadonly();
  readonly devToken = this._devToken.asReadonly();

  showToast(input: ShowToastInput): string {
    if (input.durationMs === 0 && input.code) {
      const existing = this._toasts().find((t) => t.code === input.code);
      if (existing) {
        return existing.id;
      }
    }
    const id = `toast-${++this.toastCounter}`;
    const toast: ToastMessage = {
      id,
      severity: input.severity ?? 'info',
      code: input.code,
      message: input.message,
      requestId: input.requestId,
    };

    this._toasts.update((list) => [...list, toast]);

    const durationMs = input.durationMs ?? 5000;
    if (durationMs > 0) {
      setTimeout(() => this.dismissToast(id), durationMs);
    }

    return id;
  }

  dismissToast(id: string): void {
    this._toasts.update((list) => list.filter((t) => t.id !== id));
  }

  clearToasts(): void {
    this._toasts.set([]);
  }

  beginRequest(): void {
    this._activeRequests.update((n) => n + 1);
  }

  endRequest(): void {
    this._activeRequests.update((n) => Math.max(0, n - 1));
  }

  toggleSideNav(): void {
    this._sideNavOpen.update((open) => !open);
  }

  setSideNavOpen(open: boolean): void {
    this._sideNavOpen.set(open);
  }

  setDevToken(token: string): void {
    const trimmed = token.trim();
    this._devToken.set(trimmed);
    this.writeStoredToken(trimmed);
  }

  clearDevToken(): void {
    this._devToken.set('');
    this.writeStoredToken('');
  }

  private readStoredToken(): string {
    try {
      return typeof localStorage !== 'undefined'
        ? (localStorage.getItem(DEV_TOKEN_STORAGE_KEY) ?? '')
        : '';
    } catch {
      return '';
    }
  }

  private writeStoredToken(token: string): void {
    try {
      if (typeof localStorage === 'undefined') {
        return;
      }
      if (token) {
        localStorage.setItem(DEV_TOKEN_STORAGE_KEY, token);
      } else {
        localStorage.removeItem(DEV_TOKEN_STORAGE_KEY);
      }
    } catch {
      // Ignore storage failures in restricted contexts.
    }
  }
}
