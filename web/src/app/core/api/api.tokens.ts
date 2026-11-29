import { HttpContextToken } from '@angular/common/http';
import { InjectionToken, inject } from '@angular/core';
import { Router } from '@angular/router';

import { environment } from '../../../environments/environment';

export const SKIP_ERROR_TOAST = new HttpContextToken<boolean>(() => false);

export const API_BASE_URL = new InjectionToken<string>('API_BASE_URL', {
  providedIn: 'root',
  factory: () => environment.apiBaseUrl,
});

export type AuthRedirectHandler = () => void;

export const AUTH_REDIRECT_HANDLER = new InjectionToken<AuthRedirectHandler>(
  'AUTH_REDIRECT_HANDLER',
  {
    providedIn: 'root',
    factory: () => {
      const router = inject(Router);
      return () => {
        void router.navigate(['/settings'], {
          queryParams: { reason: 'unauthorized' },
        });
      };
    },
  },
);
