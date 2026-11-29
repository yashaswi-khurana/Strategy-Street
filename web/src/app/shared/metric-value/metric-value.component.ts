import { ChangeDetectionStrategy, Component, computed, input } from '@angular/core';

import {
  formatCount,
  formatInr,
  formatPct,
  formatRatio,
  isMissingMetric,
} from './metric-format';

export type MetricKind = 'money' | 'pct' | 'ratio' | 'count';

@Component({
  selector: 'app-metric-value',
  standalone: true,
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <span
      class="metric-val"
      [class.metric-na]="isMissing()"
      [class.metric-neg]="isNegative()"
      [class.metric-pos]="isPositive()"
    >
      {{ formatted() }}
    </span>
  `,
  styles: [`
    .metric-val {
      font-variant-numeric: tabular-nums;
    }
    .metric-na {
      color: var(--text-secondary);
    }
    .metric-neg {
      color: var(--status-offline);
    }
    .metric-pos {
      color: var(--status-live);
    }
  `],
})
export class MetricValueComponent {
  readonly value = input<number | null | undefined>(null);
  readonly kind = input<MetricKind>('ratio');
  readonly colorize = input<boolean>(true);

  protected readonly isMissing = computed(() => isMissingMetric(this.value()));

  protected readonly isNegative = computed(() => {
    const v = this.value();
    return this.colorize() && !isMissingMetric(v) && v < 0;
  });

  protected readonly isPositive = computed(() => {
    const v = this.value();
    const k = this.kind();
    return (
      this.colorize() &&
      (k === 'money' || k === 'pct') &&
      !isMissingMetric(v) &&
      v > 0
    );
  });

  protected readonly formatted = computed(() => {
    const v = this.value();
    switch (this.kind()) {
      case 'money':
        return formatInr(v);
      case 'pct':
        return formatPct(v);
      case 'count':
        return formatCount(v);
      case 'ratio':
        return formatRatio(v);
    }
  });
}
