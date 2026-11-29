import { provideHttpClient } from '@angular/common/http';
import {
  HttpTestingController,
  provideHttpClientTesting,
} from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';

import { StatusPageComponent } from './status-page.component';

describe('StatusPageComponent', () => {
  it('renders subsystem statuses from /api/v1/status', () => {
    TestBed.configureTestingModule({
      imports: [StatusPageComponent],
      providers: [provideHttpClient(), provideHttpClientTesting()],
    });

    const fixture = TestBed.createComponent(StatusPageComponent);
    const httpMock = TestBed.inject(HttpTestingController);
    fixture.detectChanges();

    const req = httpMock.expectOne('/api/v1/status');
    req.flush({
      overall: 'healthy',
      checked_at: '2026-11-29T12:00:00Z',
      subsystems: [
        { name: 'API Server', status: 'ok', detail: 'HTTP/WS serving' },
        { name: 'TimescaleDB', status: 'ok', detail: 'connected' },
      ],
    });
    fixture.detectChanges();

    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('HEALTHY');
    expect(text).toContain('TimescaleDB');
    httpMock.verify();
  });
});
