import { HttpClient, HttpContext } from '@angular/common/http';
import {
  ChangeDetectionStrategy,
  Component,
  HostListener,
  OnInit,
  computed,
  inject,
  signal,
} from '@angular/core';
import { toSignal } from '@angular/core/rxjs-interop';
import { NavigationEnd, Router, RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';
import { catchError, filter, map, of, startWith, take } from 'rxjs';

import { SKIP_ERROR_TOAST } from './core/api/api.tokens';
import { HealthService } from './core/api/health.service';
import { UiStore } from './core/state/ui.store';
import { MarketStreamService } from './core/ws/market-stream.service';

interface NavItem {
  label: string;
  path: string;
  icon: 'chart' | 'strategies' | 'composer' | 'screener' | 'backtests' | 'paper' | 'portfolio' | 'analytics' | 'status' | 'docs' | 'settings';
}

@Component({
  selector: 'app-root',
  standalone: true,
  imports: [RouterOutlet, RouterLink, RouterLinkActive],
  templateUrl: './app.component.html',
  styleUrl: './app.component.css',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class AppComponent implements OnInit {
  private readonly router = inject(Router);
  private readonly http = inject(HttpClient);
  protected readonly stream = inject(MarketStreamService);
  protected readonly health = inject(HealthService);
  protected readonly uiStore = inject(UiStore);

  readonly title = 'Strategy Street';
  protected readonly upstoxConnected = signal<boolean>(false);
  protected readonly notificationsOpen = signal<boolean>(false);
  protected readonly notificationCount = computed(
    () =>
      (this.stream.connectionState() === 'degraded' ? 1 : 0) +
      this.uiStore.toasts().length,
  );

  private readonly currentUrl = toSignal(
    this.router.events.pipe(
      filter((ev): ev is NavigationEnd => ev instanceof NavigationEnd),
      map((ev) => ev.urlAfterRedirects),
      startWith(this.router.url),
    ),
    { initialValue: this.router.url },
  );

  protected readonly isChartRoute = computed(() => {
    const path = (this.currentUrl() || '/').split('?')[0];
    return path === '/' || path === '/chart';
  });

  protected readonly navItems: readonly NavItem[] = [
    { label: 'Chart', path: '/chart', icon: 'chart' },
    { label: 'Strategies', path: '/strategies', icon: 'strategies' },
    { label: 'Builder', path: '/composer', icon: 'composer' },
    { label: 'Screener', path: '/screener', icon: 'screener' },
    { label: 'Backtests', path: '/backtests', icon: 'backtests' },
    { label: 'Paper', path: '/paper', icon: 'paper' },
    { label: 'Portfolio', path: '/portfolio', icon: 'portfolio' },
    { label: 'Analytics', path: '/analytics', icon: 'analytics' },
    { label: 'Status', path: '/status', icon: 'status' },
    { label: 'Docs', path: '/docs', icon: 'docs' },
    { label: 'Settings', path: '/settings', icon: 'settings' },
  ];

  ngOnInit(): void {
    this.health.startPolling();
    this.http
      .get<{ subsystems: { name: string; detail?: string }[] }>('/api/v1/status', {
        context: new HttpContext().set(SKIP_ERROR_TOAST, true),
      })
      .pipe(take(1), catchError(() => of(null)))
      .subscribe((res) => {
        const st = res?.subsystems.find((s) => s.name === 'Upstox Auth')?.detail;
        this.upstoxConnected.set(st === 'valid' || st === 'expiring');
      });
  }

  @HostListener('document:keydown.escape')
  protected closeNotifications(): void {
    this.notificationsOpen.set(false);
  }

  protected toggleNotifications(): void {
    this.notificationsOpen.update((open) => !open);
  }

  protected loginUpstox(): void {
    window.location.assign('/api/v1/admin/upstox/login');
  }
}
