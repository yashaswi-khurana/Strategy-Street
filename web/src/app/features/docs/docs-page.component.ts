import { ChangeDetectionStrategy, Component, signal } from '@angular/core';

interface EngineDoc {
  id: string;
  name: string;
  hook: string;
  why: string;
  when: string;
  how: string;
  example: string;
}

const ENGINE_DOCS: readonly EngineDoc[] = [
  {
    id: 'default',
    name: 'Default (Vectorized)',
    hook: 'generate_signals(self, df) -> pd.DataFrame',
    why: 'Fastest engine. Computes indicators and signals across the entire DataFrame at once using pandas/numpy, and is the only engine that honors RL/hybrid policy weights.',
    when: 'Use for rapid parameter sweeps, multi-stock scans, and strategies expressed cleanly as vectorized DataFrame columns.',
    how: 'Implement generate_signals(self, df) returning a copy of df with a "signal" column (Signal.BUY, Signal.SELL, Signal.HOLD). Signals execute at the next bar open.',
    example: `import pandas as pd
from sdk import BaseStrategy, Signal

class UserStrategy(BaseStrategy):
    params = {"ema_fast": 9, "ema_slow": 21}
    plot_overlays = ["ema_fast", "ema_slow"]

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        out["ema_fast"] = out["close"].ewm(span=self.params["ema_fast"]).mean()
        out["ema_slow"] = out["close"].ewm(span=self.params["ema_slow"]).mean()
        out["signal"] = int(Signal.HOLD)
        out.loc[out["ema_fast"] > out["ema_slow"], "signal"] = int(Signal.BUY)
        out.loc[out["ema_fast"] < out["ema_slow"], "signal"] = int(Signal.SELL)
        return out`,
  },
  {
    id: 'bar-by-bar',
    name: 'Bar-by-Bar (Event-Driven)',
    hook: 'on_bar(self, current_bar, history) -> Signal',
    why: 'Strictly causal point-in-time execution. Each bar only sees current_bar and a read-only HistoryView of prior bars, preventing lookahead bias and matching live/paper trading.',
    when: 'Use for stateful strategies (custom trailing stops, position-aware rules, cooldowns) or before promoting a strategy to Paper/Live.',
    how: 'Implement on_bar(self, current_bar, history) returning Signal.BUY, Signal.SELL, or Signal.HOLD (and keep generate_signals since BaseStrategy requires it). Set warmup_bars for minimum prior bars.',
    example: `import pandas as pd
from sdk import BaseStrategy, Signal

class UserStrategy(BaseStrategy):
    params = {"ema_fast": 9, "ema_slow": 21}
    warmup_bars = 21

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        out["signal"] = int(Signal.HOLD)
        return out

    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        if len(history) < self.warmup_bars:
            return Signal.HOLD
        closes = pd.concat([history["close"], pd.Series([current_bar["close"]])])
        fast = float(closes.ewm(span=self.params["ema_fast"]).mean().iat[-1])
        slow = float(closes.ewm(span=self.params["ema_slow"]).mean().iat[-1])
        if fast > slow:
            return Signal.BUY
        if fast < slow:
            return Signal.SELL
        return Signal.HOLD`,
  },
  {
    id: 'backtrader',
    name: 'Backtrader',
    hook: 'generate_signals(self, df) -> pd.DataFrame',
    why: 'Cross-checks Strategy Street fills against Backtrader broker order management, portfolio accounting, and statutory cost rules.',
    when: 'Use when validating portfolio accounting and next-bar-open fills against an independent third-party backtester (requires engine[backtrader]).',
    how: 'Write standard generate_signals(self, df) returning the "signal" column and select Backtrader in Run Backtest.',
    example: `import pandas as pd
from sdk import BaseStrategy, Signal

class UserStrategy(BaseStrategy):
    params = {"lookback": 20}

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        sma = out["close"].rolling(self.params["lookback"]).mean()
        out["signal"] = int(Signal.HOLD)
        out.loc[out["close"] > sma, "signal"] = int(Signal.BUY)
        out.loc[out["close"] < sma, "signal"] = int(Signal.SELL)
        return out`,
  },
  {
    id: 'zipline',
    name: 'Zipline',
    hook: 'generate_signals(self, df) -> pd.DataFrame',
    why: 'Runs signals through a Zipline bundle on the XBOM (BSE) Indian session calendar (09:16-15:30 IST) for calendar-strict verification.',
    when: 'Use for Indian-session minute-level calendar parity checks (requires engine[zipline]; intraday/minute bars only).',
    how: 'Implement generate_signals(self, df) returning the "signal" column and select Zipline in Run Backtest.',
    example: `import pandas as pd
from sdk import BaseStrategy, Signal

class UserStrategy(BaseStrategy):
    params = {"fast": 5, "slow": 15}

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        f = out["close"].rolling(self.params["fast"]).mean()
        s = out["close"].rolling(self.params["slow"]).mean()
        out["signal"] = int(Signal.HOLD)
        out.loc[f > s, "signal"] = int(Signal.BUY)
        out.loc[f < s, "signal"] = int(Signal.SELL)
        return out`,
  },
];

@Component({
  selector: 'app-docs-page',
  standalone: true,
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="page-card docs-page">
      <header class="page-header">
        <div>
          <h1>Backtest Engines Guide</h1>
          <p class="muted">How, when, and why to use each execution engine, with copy-ready strategy templates.</p>
        </div>
      </header>

      <div class="docs-grid" data-testid="docs-grid">
        @for (doc of engines; track doc.id) {
          <article class="doc-card" [attr.data-testid]="'doc-card-' + doc.id">
            <div class="doc-top">
              <h2>{{ doc.name }}</h2>
              <code class="hook-pill">{{ doc.hook }}</code>
            </div>

            <dl class="doc-points">
              <div>
                <dt>Why</dt>
                <dd>{{ doc.why }}</dd>
              </div>
              <div>
                <dt>When</dt>
                <dd>{{ doc.when }}</dd>
              </div>
              <div>
                <dt>How</dt>
                <dd>{{ doc.how }}</dd>
              </div>
            </dl>

            <div class="code-wrap">
              <div class="code-bar">
                <span class="muted">Example</span>
                <button
                  type="button"
                  class="btn-secondary copy-btn"
                  (click)="copyExample(doc.id, doc.example)"
                  [attr.data-testid]="'copy-doc-' + doc.id"
                >
                  {{ copiedId() === doc.id ? 'Copied' : 'Copy' }}
                </button>
              </div>
              <pre class="code-block"><code>{{ doc.example }}</code></pre>
            </div>
          </article>
        }
      </div>
    </section>
  `,
  styles: [`
    .docs-page {
      display: flex;
      flex-direction: column;
      gap: 1rem;
    }
    .docs-grid {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(min(100%, 460px), 1fr));
      gap: 1rem;
    }
    .doc-card {
      display: flex;
      flex-direction: column;
      gap: 0.75rem;
      padding: 1rem;
      border-radius: 10px;
      background: var(--bg-elevated);
      border: 1px solid var(--border-subtle);
    }
    .doc-top {
      display: flex;
      flex-direction: column;
      gap: 0.35rem;
    }
    .doc-top h2 {
      margin: 0;
      font-size: 1rem;
    }
    .hook-pill {
      align-self: flex-start;
      padding: 0.15rem 0.5rem;
      border-radius: 6px;
      background: var(--bg-surface);
      border: 1px solid var(--border-subtle);
      color: var(--accent-primary);
      font-size: 0.78rem;
    }
    .doc-points {
      display: flex;
      flex-direction: column;
      gap: 0.45rem;
      margin: 0;
      font-size: 0.84rem;
    }
    .doc-points dt {
      font-weight: 700;
      color: var(--text-primary);
      display: inline;
      margin-right: 0.4rem;
    }
    .doc-points dd {
      display: inline;
      margin: 0;
      color: var(--text-secondary);
    }
    .code-wrap {
      display: flex;
      flex-direction: column;
      gap: 0.35rem;
      margin-top: auto;
    }
    .code-bar {
      display: flex;
      align-items: center;
      justify-content: space-between;
      font-size: 0.76rem;
    }
    .copy-btn {
      padding: 0.2rem 0.55rem;
      font-size: 0.74rem;
    }
    .code-block {
      margin: 0;
      padding: 0.7rem;
      border-radius: 8px;
      background: #0b101b;
      border: 1px solid var(--border-subtle);
      color: #e2e8f0;
      font-size: 0.76rem;
      line-height: 1.45;
      overflow-x: auto;
    }
  `],
})
export class DocsPageComponent {
  protected readonly engines = ENGINE_DOCS;
  protected readonly copiedId = signal<string | null>(null);

  protected copyExample(id: string, code: string): void {
    navigator.clipboard?.writeText(code).catch(() => undefined);
    this.copiedId.set(id);
  }
}
