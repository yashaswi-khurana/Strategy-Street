import {
  ChangeDetectionStrategy,
  Component,
  DestroyRef,
  HostListener,
  computed,
  effect,
  inject,
  input,
  output,
  signal,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';

import { Timeframe } from '../../core/state/timeframe.store';
import { ChartDataService } from './chart-data.service';
import { StrategyDebug } from './chart.models';

@Component({
  selector: 'app-signal-inspector',
  standalone: true,
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="debug-backdrop" (click)="close.emit()" data-testid="signal-inspector-backdrop">
      <section
        class="debug-panel"
        role="dialog"
        aria-modal="true"
        aria-label="Signal inspector"
        data-testid="signal-inspector"
        (click)="$event.stopPropagation()"
      >
        <header class="debug-header">
          <div>
            <h3>Signal Inspector</h3>
            <p class="muted">
              {{ symbol() }} &middot; {{ timeframe() }} &middot; {{ strategyLabel() }}
            </p>
            @if (data(); as d) {
              <p class="muted small">
                lag {{ d.config.signal_lag_bars }} bar &middot; capital
                ₹{{ fmt(d.config.initial_capital, 0) }} &middot;
                {{ d.config.segment }} &middot; costs
                {{ d.config.cost_config_version }} &middot;
                {{ d.summary.trades }} trades &middot; net
                ₹{{ fmt(d.summary.net_pnl) }}
              </p>
            }
          </div>
          <button
            type="button"
            class="close-btn"
            aria-label="Close signal inspector"
            (click)="close.emit()"
            data-testid="signal-inspector-close"
          >
            &times;
          </button>
        </header>

        @if (bar(); as b) {
          <div class="debug-toolbar">
            <button type="button" class="step-btn" [disabled]="index() === 0" (click)="step(-1)" aria-label="Previous bar">
              &larr;
            </button>
            <span class="readout" aria-live="polite" data-testid="signal-inspector-readout">
              {{ index() + 1 }} / {{ barCount() }}
            </span>
            <button type="button" class="step-btn" [disabled]="index() === barCount() - 1" (click)="step(1)" aria-label="Next bar">
              &rarr;
            </button>
            <button type="button" class="step-btn wide" [disabled]="!hasPrevEvent()" (click)="jumpEvent(-1)">
              &larr; fill
            </button>
            <button type="button" class="step-btn wide" [disabled]="!hasNextEvent()" (click)="jumpEvent(1)">
              fill &rarr;
            </button>
            <input
              class="scrub"
              type="range"
              min="0"
              [max]="barCount() - 1"
              [value]="index()"
              (input)="onScrub($event)"
              aria-label="Bar position"
              data-testid="signal-inspector-scrub"
            />
          </div>

          <div class="debug-grid">
            <section class="card">
              <h4>Bar</h4>
              <p class="time">{{ timeLabel(b.time) }}</p>
              <dl class="kv">
                <div><dt>Open</dt><dd>{{ fmt(b.open) }}</dd></div>
                <div><dt>High</dt><dd>{{ fmt(b.high) }}</dd></div>
                <div><dt>Low</dt><dd>{{ fmt(b.low) }}</dd></div>
                <div><dt>Close</dt><dd>{{ fmt(b.close) }}</dd></div>
                <div><dt>Volume</dt><dd>{{ b.volume }}</dd></div>
                <div><dt>Equity</dt><dd>₹{{ fmt(b.equity) }}</dd></div>
              </dl>
            </section>

            <section class="card">
              <h4>Decision</h4>
              <dl class="kv">
                <div>
                  <dt>Signal</dt>
                  <dd>
                    <span class="signal" [class.buy]="b.signal > 0" [class.sell]="b.signal < 0">
                      {{ signalLabel(b.signal) }}
                    </span>
                  </dd>
                </div>
                <div>
                  <dt>Executed signal</dt>
                  <dd>
                    <span class="signal" [class.buy]="b.exec_signal > 0" [class.sell]="b.exec_signal < 0">
                      {{ signalLabel(b.exec_signal) }}
                    </span>
                  </dd>
                </div>
              </dl>
              @for (note of b.notes; track note) {
                <p class="note" data-testid="signal-inspector-note">{{ noteLabel(note) }}</p>
              }
              <h4 class="sub">Position</h4>
              @if (b.position; as pos) {
                <dl class="kv" data-testid="signal-inspector-position">
                  <div><dt>Side</dt><dd>{{ pos.side }}</dd></div>
                  <div><dt>Qty</dt><dd>{{ pos.qty }}</dd></div>
                  <div><dt>Entry</dt><dd>₹{{ fmt(pos.entry_price) }}</dd></div>
                  <div><dt>Stop</dt><dd>{{ pos.stop_price === null ? '—' : '₹' + fmt(pos.stop_price) }}</dd></div>
                  <div><dt>Target</dt><dd>{{ pos.take_profit_price === null ? '—' : '₹' + fmt(pos.take_profit_price) }}</dd></div>
                </dl>
              } @else {
                <p class="muted">Flat</p>
              }
            </section>

            <section class="card">
              <h4>Indicator values</h4>
              @if (indicatorEntries().length > 0) {
                <dl class="kv" data-testid="signal-inspector-indicators">
                  @for (entry of indicatorEntries(); track entry[0]) {
                    <div>
                      <dt>{{ entry[0] }}</dt>
                      <dd>{{ entry[1] === null ? '—' : fmt(entry[1]) }}</dd>
                    </div>
                  }
                </dl>
              } @else {
                <p class="muted">This strategy declares no plottable indicators.</p>
              }
            </section>

            <section class="card fills">
              <h4>Simulated orders on this bar</h4>
              @if (b.events.length === 0) {
                <p class="muted">No order on this bar.</p>
              }
              @for (event of b.events; track $index) {
                <article class="fill" [class.entry]="event.type === 'entry'" data-testid="signal-inspector-fill">
                  <header>
                    <strong>{{ event.type === 'entry' ? 'Entry' : 'Exit' }} &mdash; {{ reasonLabel(event.reason) }}</strong>
                    <span class="side" [class.buy]="event.side === 'BUY'" [class.sell]="event.side === 'SELL'">
                      {{ event.side }}
                    </span>
                  </header>
                  <dl class="kv">
                    <div><dt>Qty</dt><dd>{{ event.qty }}</dd></div>
                    <div><dt>Fill</dt><dd>₹{{ fmt(event.price) }}</dd></div>
                    <div><dt>{{ event.charges_scope === 'round_trip' ? 'Total charges' : 'Entry charges' }}</dt><dd>₹{{ fmt(event.charges) }}</dd></div>
                    @if (event.net_pnl !== undefined) {
                      <div>
                        <dt>Net PnL</dt>
                        <dd [class.pos]="event.net_pnl > 0" [class.neg]="event.net_pnl < 0">
                          ₹{{ fmt(event.net_pnl) }}
                        </dd>
                      </div>
                    }
                    @if (event.holding_bars !== undefined) {
                      <div><dt>Held</dt><dd>{{ event.holding_bars }} bars</dd></div>
                    }
                    @if (event.stop_price !== undefined && event.stop_price !== null) {
                      <div><dt>Stop</dt><dd>₹{{ fmt(event.stop_price) }}</dd></div>
                    }
                    @if (event.take_profit_price !== undefined && event.take_profit_price !== null) {
                      <div><dt>Target</dt><dd>₹{{ fmt(event.take_profit_price) }}</dd></div>
                    }
                  </dl>
                </article>
              }
            </section>
          </div>
        } @else if (loading()) {
          <p class="muted status">Replaying bars…</p>
        } @else if (error()) {
          <p class="error status" role="alert" data-testid="signal-inspector-error">
            {{ error() }}
          </p>
        }
      </section>
    </div>
  `,
  styles: [`
    .debug-backdrop {
      position: fixed;
      inset: 0;
      z-index: 200;
      display: flex;
      align-items: center;
      justify-content: center;
      padding: 1rem;
      background: rgba(5, 8, 15, 0.78);
      backdrop-filter: blur(8px);
    }
    .debug-panel {
      width: min(980px, 96vw);
      max-height: 90vh;
      overflow: auto;
      padding: 1rem 1.1rem 1.25rem;
      border-radius: 12px;
      border: 1px solid var(--border-subtle);
      background: var(--bg-canvas);
      box-shadow: 0 28px 70px rgba(0, 0, 0, 0.65);
    }
    .debug-header {
      display: flex;
      justify-content: space-between;
      gap: 1rem;
      align-items: flex-start;
    }
    .debug-header h3 {
      margin: 0 0 0.15rem;
    }
    .debug-header p {
      margin: 0;
    }
    .small {
      font-size: 0.72rem;
    }
    .close-btn {
      background: transparent;
      border: 1px solid var(--border-subtle);
      color: var(--text-primary);
      border-radius: 8px;
      width: 30px;
      height: 30px;
      cursor: pointer;
      font-size: 1rem;
    }
    .status {
      padding: 1rem 0;
    }
    .error {
      color: #f87171;
    }
    .debug-toolbar {
      display: flex;
      align-items: center;
      gap: 0.45rem;
      flex-wrap: wrap;
      margin: 0.85rem 0;
    }
    .step-btn {
      background: var(--bg-elevated);
      border: 1px solid var(--border-subtle);
      color: var(--text-primary);
      border-radius: 7px;
      padding: 0.3rem 0.65rem;
      cursor: pointer;
      font-size: 0.8rem;
    }
    .step-btn:disabled {
      opacity: 0.4;
      cursor: default;
    }
    .step-btn:not(:disabled):hover {
      border-color: var(--accent-primary);
    }
    .step-btn.wide {
      font-size: 0.72rem;
    }
    .readout {
      font-variant-numeric: tabular-nums;
      font-size: 0.8rem;
      min-width: 4.5rem;
      text-align: center;
    }
    .scrub {
      flex: 1;
      min-width: 140px;
      accent-color: var(--accent-primary);
    }
    .debug-grid {
      display: grid;
      grid-template-columns: repeat(2, minmax(0, 1fr));
      gap: 0.75rem;
    }
    @media (max-width: 720px) {
      .debug-grid {
        grid-template-columns: minmax(0, 1fr);
      }
    }
    .card {
      border: 1px solid var(--border-subtle);
      border-radius: 9px;
      padding: 0.7rem 0.8rem;
      background: var(--bg-elevated);
      min-width: 0;
    }
    .card h4 {
      margin: 0 0 0.45rem;
      font-size: 0.8rem;
      text-transform: uppercase;
      letter-spacing: 0.04em;
      color: var(--text-secondary);
    }
    .card h4.sub {
      margin-top: 0.75rem;
    }
    .time {
      margin: 0 0 0.45rem;
      font-weight: 600;
      font-size: 0.84rem;
    }
    .kv {
      display: grid;
      grid-template-columns: repeat(2, minmax(0, 1fr));
      gap: 0.3rem 0.9rem;
      margin: 0;
    }
    .kv div {
      display: flex;
      justify-content: space-between;
      gap: 0.5rem;
      font-size: 0.8rem;
    }
    .kv dt {
      color: var(--text-secondary);
    }
    .kv dd {
      margin: 0;
      font-variant-numeric: tabular-nums;
    }
    .pos {
      color: #4ade80;
    }
    .neg {
      color: #f87171;
    }
    .signal {
      font-weight: 700;
    }
    .signal.buy {
      color: #4ade80;
    }
    .signal.sell {
      color: #f87171;
    }
    .note {
      margin: 0.4rem 0 0;
      padding: 0.3rem 0.5rem;
      border-radius: 6px;
      background: rgba(245, 158, 11, 0.12);
      color: #fbbf24;
      font-size: 0.76rem;
    }
    .fill {
      border: 1px solid var(--border-subtle);
      border-left: 3px solid #f87171;
      border-radius: 7px;
      padding: 0.5rem 0.6rem;
      margin-top: 0.5rem;
    }
    .fill.entry {
      border-left-color: #4ade80;
    }
    .fill header {
      display: flex;
      justify-content: space-between;
      align-items: center;
      gap: 0.5rem;
      margin-bottom: 0.35rem;
      font-size: 0.82rem;
    }
    .side {
      font-size: 0.7rem;
      font-weight: 700;
      padding: 0.1rem 0.4rem;
      border-radius: 5px;
      background: rgba(148, 163, 184, 0.18);
    }
    .side.buy {
      color: #4ade80;
    }
    .side.sell {
      color: #f87171;
    }
  `],
})
export class SignalInspectorComponent {
  private readonly chartData = inject(ChartDataService);
  private readonly destroyRef = inject(DestroyRef);

  readonly versionId = input.required<string>();
  readonly symbol = input.required<string>();
  readonly timeframe = input.required<Timeframe>();
  readonly strategyLabel = input<string>('');
  readonly close = output<void>();

  protected readonly data = signal<StrategyDebug | null>(null);
  protected readonly loading = signal<boolean>(false);
  protected readonly error = signal<string>('');
  protected readonly index = signal<number>(0);
  private requestSeq = 0;

  protected readonly bar = computed(() => this.data()?.bars[this.index()] ?? null);
  protected readonly barCount = computed(() => this.data()?.bars.length ?? 0);
  protected readonly indicatorEntries = computed<readonly [string, number | null][]>(
    () => Object.entries(this.bar()?.indicators ?? {}),
  );
  private readonly eventIndexes = computed<readonly number[]>(() =>
    (this.data()?.bars ?? [])
      .map((b, i) => (b.events.length > 0 ? i : -1))
      .filter((i) => i >= 0),
  );
  protected readonly hasPrevEvent = computed(() =>
    this.eventIndexes().some((i) => i < this.index()),
  );
  protected readonly hasNextEvent = computed(() =>
    this.eventIndexes().some((i) => i > this.index()),
  );

  constructor() {
    effect(() => {
      const vid = this.versionId().trim();
      const symbol = this.symbol().trim();
      const tf = this.timeframe();
      if (!vid || !symbol) {
        this.data.set(null);
        return;
      }
      this.data.set(null);
      this.loading.set(true);
      this.error.set('');
      const seq = ++this.requestSeq;
      this.chartData
        .loadStrategyDebug(vid, symbol, tf)
        .pipe(takeUntilDestroyed(this.destroyRef))
        .subscribe({
          next: (debug) => {
            if (seq !== this.requestSeq) {
              return;
            }
            this.loading.set(false);
            this.data.set(debug);
            const firstEvent = debug.bars.findIndex((b) => b.events.length > 0);
            this.index.set(
              firstEvent >= 0 ? firstEvent : Math.max(0, debug.bars.length - 1),
            );
          },
          error: () => {
            if (seq !== this.requestSeq) {
              return;
            }
            this.loading.set(false);
            this.error.set(
              'Could not replay this strategy. Is the engine running?',
            );
          },
        });
    }, { allowSignalWrites: true });
  }

  @HostListener('document:keydown.arrowleft')
  protected onLeft(): void {
    this.step(-1);
  }

  @HostListener('document:keydown.arrowright')
  protected onRight(): void {
    this.step(1);
  }

  @HostListener('document:keydown.escape')
  protected onEscape(): void {
    this.close.emit();
  }

  protected step(delta: number): void {
    const next = this.index() + delta;
    if (next >= 0 && next < this.barCount()) {
      this.index.set(next);
    }
  }

  protected jumpEvent(direction: 1 | -1): void {
    const current = this.index();
    const candidates = this.eventIndexes().filter((i) =>
      direction > 0 ? i > current : i < current,
    );
    if (candidates.length === 0) {
      return;
    }
    this.index.set(
      (direction > 0
        ? candidates[0]
        : candidates[candidates.length - 1]) ?? current,
    );
  }

  protected onScrub(event: Event): void {
    const value = Number((event.target as HTMLInputElement).value);
    if (Number.isFinite(value)) {
      this.index.set(Math.min(Math.max(0, value), this.barCount() - 1));
    }
  }

  protected signalLabel(value: number): string {
    return value > 0 ? 'BUY' : value < 0 ? 'SELL' : 'HOLD';
  }

  protected reasonLabel(reason: string): string {
    switch (reason) {
      case 'signal':
        return 'strategy signal';
      case 'stop':
        return 'stop-loss hit';
      case 'take_profit':
        return 'take-profit hit';
      case 'end_of_data':
        return 'end of window';
      default:
        return reason;
    }
  }

  protected noteLabel(note: string): string {
    switch (note) {
      case 'already_long':
        return 'Buy signal ignored: already in a position.';
      case 'no_fill':
        return 'Buy signal not filled: size or participation cap left no quantity.';
      case 'nothing_to_exit':
        return 'Sell signal ignored: no open position.';
      case 'exit_skipped':
        return 'Sell signal ignored: position side does not need an exit.';
      default:
        return note;
    }
  }

  protected timeLabel(epochSeconds: number): string {
    return new Date(epochSeconds * 1000).toLocaleString();
  }

  protected fmt(value: number, digits = 2): string {
    return Number.isFinite(value) ? value.toFixed(digits) : '—';
  }
}
