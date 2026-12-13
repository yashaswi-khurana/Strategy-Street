import {
  ChangeDetectionStrategy,
  Component,
  HostListener,
  OnInit,
  computed,
  inject,
  signal,
} from '@angular/core';
import { RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';

import { HealthService } from './core/api/health.service';
import { UiStore } from './core/state/ui.store';
import { MarketStreamService } from './core/ws/market-stream.service';

interface NavItem {
  label: string;
  path: string;
  tag: string;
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
  protected readonly stream = inject(MarketStreamService);
  protected readonly health = inject(HealthService);
  protected readonly uiStore = inject(UiStore);

  readonly title = 'Strategy Street';
  protected readonly notificationsOpen = signal<boolean>(false);
  protected readonly notificationCount = computed(
    () =>
      (this.stream.connectionState() === 'degraded' ? 1 : 0) +
      this.uiStore.toasts().length,
  );

  protected readonly navItems: readonly NavItem[] = [
    { label: 'Chart', path: '/chart', tag: 'CH' },
    { label: 'Strategies', path: '/strategies', tag: 'ST' },
    { label: 'Backtests', path: '/backtests', tag: 'BT' },
    { label: 'Paper', path: '/paper', tag: 'PP' },
    { label: 'Analytics', path: '/analytics', tag: 'AN' },
    { label: 'Status', path: '/status', tag: 'STS' },
    { label: 'Docs', path: '/docs', tag: 'DOC' },
    { label: 'Settings', path: '/settings', tag: 'CFG' },
  ];

  ngOnInit(): void {
    this.health.startPolling();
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
