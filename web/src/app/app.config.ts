import {
  provideHttpClient,
  withFetch,
  withInterceptors,
} from '@angular/common/http';
import { ApplicationConfig, provideZoneChangeDetection } from '@angular/core';
import { provideRouter, withComponentInputBinding } from '@angular/router';

import { environment } from '../environments/environment';
import { provideApiConfiguration } from './core/api/generated/api-configuration';
import {
  baseUrlInterceptor,
  errorEnvelopeInterceptor,
  requestIdInterceptor,
} from './core/api/interceptors';
import { routes } from './app.routes';

export const appConfig: ApplicationConfig = {
  providers: [
    provideZoneChangeDetection({ eventCoalescing: true }),
    provideRouter(routes, withComponentInputBinding()),
    provideHttpClient(
      withFetch(),
      withInterceptors([
        baseUrlInterceptor,
        requestIdInterceptor,
        errorEnvelopeInterceptor,
      ]),
    ),
    provideApiConfiguration(environment.apiBaseUrl),
  ],
};
