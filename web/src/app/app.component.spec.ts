import { provideHttpClient } from '@angular/common/http';
import { provideHttpClientTesting, HttpTestingController } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';

import { AppComponent } from './app.component';
import { WS_CONFIG, WS_SOCKET_FACTORY, WebSocketLike } from './core/ws/market-stream.service';

class NoopWebSocket implements WebSocketLike {
  readyState = 1;
  onopen: ((ev: Event) => unknown) | null = null;
  onmessage: ((ev: MessageEvent<string>) => unknown) | null = null;
  onerror: ((ev: Event) => unknown) | null = null;
  onclose: ((ev: CloseEvent) => unknown) | null = null;
  send(): void {}
  close(): void {
    this.readyState = 3;
  }
}

describe('AppComponent', () => {
  beforeEach(async () => {
    localStorage.removeItem('ss_side_nav_open');
    await TestBed.configureTestingModule({
      imports: [AppComponent],
      providers: [
        provideRouter([]),
        provideHttpClient(),
        provideHttpClientTesting(),
        {
          provide: WS_CONFIG,
          useValue: {
            url: '/ws/market-stream',
            baseReconnectMs: 1000,
            maxReconnectMs: 30000,
            jitterRatio: 0.3,
            heartbeatIntervalMs: 0,
            heartbeatTimeoutMs: 0,
            autoConnect: false,
          },
        },
        {
          provide: WS_SOCKET_FACTORY,
          useValue: () => new NoopWebSocket(),
        },
      ],
    }).compileComponents();
  });

  it('should create the shell, render the WS badge and Upstox login button without symbol/tf controls', () => {
    const fixture = TestBed.createComponent(AppComponent);
    fixture.detectChanges();
    const compiled = fixture.nativeElement as HTMLElement;
    expect(fixture.componentInstance.title).toBe('Strategy Street');
    const badge = compiled.querySelector('[data-testid="ws-status-badge"]');
    expect(badge?.textContent).toContain('WS:');
    expect(compiled.querySelector('[data-testid="upstox-login-btn"]')?.textContent).toContain('Login Upstox');
    expect(compiled.querySelector('.header-controls')).toBeNull();
  });

  it('hides the Upstox login button when the token is valid', () => {
    const fixture = TestBed.createComponent(AppComponent);
    fixture.detectChanges();
    const http = TestBed.inject(HttpTestingController);
    http.expectOne('/api/v1/status').flush({
      subsystems: [{ name: 'Upstox Auth', detail: 'valid' }],
    });
    http.match('/healthz');
    fixture.detectChanges();
    const compiled = fixture.nativeElement as HTMLElement;
    expect(compiled.querySelector('[data-testid="upstox-login-btn"]')).toBeNull();
  });

  it('collapses the side nav to an icon rail and expands it again', () => {
    const fixture = TestBed.createComponent(AppComponent);
    fixture.detectChanges();
    const compiled = fixture.nativeElement as HTMLElement;
    const nav = compiled.querySelector('.side-nav') as HTMLElement;
    const button = compiled.querySelector('[data-testid="toggle-sidebar-btn"]') as HTMLButtonElement;

    expect(nav.classList.contains('collapsed')).toBeFalse();

    button.click();
    fixture.detectChanges();
    expect(nav.classList.contains('collapsed')).toBeTrue();
    expect(button.getAttribute('aria-expanded')).toBe('false');

    button.click();
    fixture.detectChanges();
    expect(nav.classList.contains('collapsed')).toBeFalse();
    expect(button.getAttribute('aria-expanded')).toBe('true');
  });

  it('toggles the top-left notifications panel from the bell button without a degraded banner', () => {
    const fixture = TestBed.createComponent(AppComponent);
    fixture.detectChanges();
    const compiled = fixture.nativeElement as HTMLElement;

    expect(compiled.querySelector('[data-testid="degraded-banner"]')).toBeNull();
    const bell = compiled.querySelector('[data-testid="notifications-bell-btn"]') as HTMLButtonElement;
    expect(bell).toBeTruthy();
    expect(compiled.querySelector('[data-testid="notifications-panel"]')).toBeNull();

    bell.click();
    fixture.detectChanges();
    expect(compiled.querySelector('[data-testid="notifications-panel"]')).toBeTruthy();
  });
});
