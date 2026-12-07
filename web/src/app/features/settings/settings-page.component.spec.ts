import { provideHttpClient } from '@angular/common/http';
import {
  HttpTestingController,
  provideHttpClientTesting,
} from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { ActivatedRoute, convertToParamMap } from '@angular/router';
import { of } from 'rxjs';

import { SettingsPageComponent } from './settings-page.component';

describe('SettingsPageComponent', () => {
  it('renders the Upstox status from /api/v1/status', () => {
    TestBed.configureTestingModule({
      imports: [SettingsPageComponent],
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        {
          provide: ActivatedRoute,
          useValue: { queryParams: of(convertToParamMap({})) },
        },
      ],
    });

    const fixture = TestBed.createComponent(SettingsPageComponent);
    const httpMock = TestBed.inject(HttpTestingController);
    fixture.detectChanges();

    const req = httpMock.expectOne('/api/v1/status');
    req.flush({
      subsystems: [
        { name: 'API Server', status: 'ok', detail: 'HTTP/WS serving' },
        { name: 'Upstox Auth', status: 'ok', detail: 'valid' },
      ],
    });
    fixture.detectChanges();

    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('Status:');
    expect(text).toContain('valid');
    httpMock.verify();
  });
});
