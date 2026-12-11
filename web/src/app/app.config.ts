import {
  provideHttpClient,
  withFetch,
  withInterceptors,
} from '@angular/common/http';
import { ApplicationConfig, provideZoneChangeDetection } from '@angular/core';
import {
  RouteReuseStrategy,
  provideRouter,
  withComponentInputBinding,
} from '@angular/router';

import { environment } from '../environments/environment';
import { provideApiConfiguration } from './core/api/generated/api-configuration';
import {
  baseUrlInterceptor,
  errorEnvelopeInterceptor,
  requestIdInterceptor,
} from './core/api/interceptors';
import { ChartRouteReuseStrategy } from './features/chart/chart-route-reuse.strategy';
import { routes } from './app.routes';

export const appConfig: ApplicationConfig = {
  providers: [
    provideZoneChangeDetection({ eventCoalescing: true }),
    provideRouter(routes, withComponentInputBinding()),
    { provide: RouteReuseStrategy, useClass: ChartRouteReuseStrategy },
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
