import {
  ChangeDetectionStrategy,
  Component,
  OnInit,
  effect,
  inject,
} from '@angular/core';
import { RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';

import { HealthService } from './core/api/health.service';
import { StockStore } from './core/state/stock.store';
import { Timeframe, TimeframeStore } from './core/state/timeframe.store';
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
  protected readonly stockStore = inject(StockStore);
  protected readonly timeframeStore = inject(TimeframeStore);
  protected readonly uiStore = inject(UiStore);

  readonly title = 'Strategy Street';

  protected readonly navItems: readonly NavItem[] = [
    { label: 'Chart', path: '/chart', tag: 'CH' },
    { label: 'Strategies', path: '/strategies', tag: 'ST' },
    { label: 'Backtests', path: '/backtests', tag: 'BT' },
    { label: 'Paper', path: '/paper', tag: 'PP' },
    { label: 'Analytics', path: '/analytics', tag: 'AN' },
    { label: 'Status', path: '/status', tag: 'STS' },
    { label: 'Settings', path: '/settings', tag: 'CFG' },
  ];

  constructor() {
    effect(() => {
      const symbol = this.stockStore.symbol();
      const tf = this.timeframeStore.timeframe();
      this.stream.watch(symbol, tf);
    });
  }

  ngOnInit(): void {
    this.health.startPolling();
  }

  protected onSymbolChange(event: Event): void {
    const select = event.target as HTMLSelectElement;
    this.stockStore.selectStock(select.value);
  }

  protected onTimeframeChange(tf: Timeframe): void {
    this.timeframeStore.selectTimeframe(tf);
  }
}
