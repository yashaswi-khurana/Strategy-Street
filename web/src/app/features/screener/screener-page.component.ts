import { HttpClient, HttpContext, HttpErrorResponse } from '@angular/common/http';
import {
  ChangeDetectionStrategy,
  Component,
  DestroyRef,
  OnInit,
  computed,
  inject,
  signal,
} from '@angular/core';
import { RouterLink } from '@angular/router';
import { Observable, catchError, from, map, mergeMap, of, reduce } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { extractErrorEnvelope } from '../../core/api/interceptors';
import { UNIVERSE_CLUB_GROUPS, UniverseClub } from '../../core/data/universes.generated';
import { AVAILABLE_TIMEFRAMES, Timeframe } from '../../core/state/timeframe.store';
import {
  ScreenerErrorRow,
  ScreenerResponse,
  ScreenerResultRow,
  SignalFilter,
  StockInfo,
  UniverseMode,
  chunkSymbols,
  countBySignal,
  rankScreenerRows,
  resolveUniverse,
} from './screener-logic';

interface SavedStrategyOption {
  id: string;
  name: string;
  current_version: number;
  latest_version_id?: string;
}

interface StockSyncResponse {
  fetched: number;
  inserted: number;
  updated: number;
}

interface BatchOutcome {
  response?: ScreenerResponse;
  error?: unknown;
  symbols: readonly string[];
}

const SCAN_BATCH_SIZE = 100;
const SCAN_BATCH_CONCURRENCY = 4;

@Component({
  selector: 'app-screener-page',
  standalone: true,
  imports: [RouterLink],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="screener-layout">
      <header class="page-card screener-header">
        <div>
          <h1>Live Screener</h1>
          <p class="muted">
            Scan stocks for the latest BUY / SELL / HOLD signal from a saved
            strategy (including composite strategies) on your chosen timeframe.
          </p>
        </div>
        <div class="header-actions">
          <span class="pill" data-testid="screener-symbol-count">
            {{ universeCount() }} symbols
          </span>
          <button
            type="button"
            class="btn-secondary"
            data-testid="screener-sync-btn"
            [disabled]="syncing()"
            (click)="syncStocks()"
          >
            {{ syncing() ? 'Syncing…' : 'Sync stocks' }}
          </button>
        </div>
      </header>

      <section class="page-card screener-controls" aria-label="Screener filters">
        <div class="control-grid">
          <label class="field">
            <span class="field-label">Strategy</span>
            <select
              class="select-input"
              data-testid="screener-strategy-select"
              [value]="selectedVersionId()"
              (change)="onStrategyChange($event)"
            >
              <option value="">-- Select a saved strategy --</option>
              @for (s of strategies(); track s.id) {
                @if (s.latest_version_id) {
                  <option [value]="s.latest_version_id">
                    {{ s.name }} (v{{ s.current_version }})
                  </option>
                }
              }
            </select>
          </label>

          <label class="field">
            <span class="field-label">Timeframe</span>
            <select
              class="select-input"
              data-testid="screener-timeframe-select"
              [value]="timeframe()"
              (change)="onTimeframeChange($event)"
            >
              @for (tf of timeframes; track tf) {
                <option [value]="tf">{{ tf }}</option>
              }
            </select>
          </label>

          <label class="field">
            <span class="field-label">Universe</span>
            <select
              class="select-input"
              data-testid="screener-universe-select"
              [value]="universeMode()"
              (change)="onUniverseChange($event)"
            >
              <option value="all">All active stocks ({{ stocks().length }})</option>
              <option value="holdings">My holdings ({{ holdingsSymbols().length }})</option>
              <option value="sector">By sector</option>
              <option value="club">Index / Sector Club</option>
              <option value="symbols">Specific symbols</option>
            </select>
          </label>

          <label class="field">
            <span class="field-label">Auto refresh</span>
            <select
              class="select-input"
              data-testid="screener-auto-refresh-select"
              [value]="autoRefreshSec()"
              (change)="onAutoRefreshChange($event)"
            >
              <option value="0">Off</option>
              <option value="15">Every 15s</option>
              <option value="30">Every 30s</option>
              <option value="60">Every 60s</option>
            </select>
          </label>
        </div>

        @if (universeMode() === 'club') {
          <label class="field extra-field">
            <span class="field-label">
              Club @if (selectedClub(); as club) { ({{ club.symbols.length }} stocks) }
            </span>
            <select
              class="select-input"
              data-testid="screener-club-select"
              [value]="selectedClubId()"
              (change)="onClubChange($event)"
            >
              @for (group of clubGroups; track group.category) {
                <optgroup [label]="group.category">
                  @for (club of group.clubs; track club.id) {
                    <option [value]="club.id">{{ club.name }} ({{ club.symbols.length }})</option>
                  }
                </optgroup>
              }
            </select>
          </label>
        }

        @if (universeMode() === 'symbols') {
          <label class="field extra-field">
            <span class="field-label">Symbols (comma-separated)</span>
            <input
              type="text"
              class="text-input"
              data-testid="screener-symbols-input"
              [value]="symbolsCsv()"
              (input)="onSymbolsInput($event)"
              placeholder="TCS, INFY, RELIANCE"
            />
          </label>
        }

        @if (universeMode() === 'sector') {
          <label class="field extra-field">
            <span class="field-label">Sector</span>
            <select
              class="select-input"
              data-testid="screener-sector-select"
              [value]="selectedSector()"
              (change)="onSectorChange($event)"
            >
              @for (sector of sectors(); track sector) {
                <option [value]="sector">{{ sector }}</option>
              }
            </select>
          </label>
        }

        <div class="scan-row">
          <button
            type="button"
            class="btn-primary"
            data-testid="screener-scan-btn"
            [disabled]="!canScan()"
            (click)="scan()"
          >
            {{
              scanning()
                ? 'Scanning ' + universeCount() + ' stocks...'
                : 'Scan Now'
            }}
          </button>
          <span class="muted">
            {{
              selectedVersionId()
                ? 'Uses the latest completed bar per stock.'
                : 'Select a strategy to start scanning.'
            }}
          </span>
        </div>

        @if (banner(); as msg) {
          <p
            class="error-banner"
            role="alert"
            data-testid="screener-banner"
          >
            {{ msg }}
          </p>
        }
      </section>

      @if (hasScanned()) {
        <section class="page-card screener-results">
          <div class="results-header">
            <div class="summary" data-testid="screener-summary">
              <strong>{{ results().length }}</strong> stocks scanned
              @if (lastScannedAt()) {
                <span class="muted"> at {{ formatTime(lastScannedAt()) }}</span>
              }
              @if (elapsedMs() !== null) {
                <span class="muted"> ({{ elapsedMs() }} ms)</span>
              }
            </div>
            <label class="search-field">
              <span class="sr-only">Filter by symbol or name</span>
              <input
                type="text"
                class="text-input"
                data-testid="screener-search-input"
                [value]="query()"
                (input)="onQueryInput($event)"
                placeholder="Filter symbol or name"
              />
            </label>
          </div>

          <div class="filter-chips" role="group" aria-label="Filter by signal">
            @for (chip of filterChips(); track chip.value) {
              <button
                type="button"
                class="chip"
                [class.active]="filter() === chip.value"
                [attr.aria-pressed]="filter() === chip.value"
                [attr.data-testid]="'screener-filter-' + chip.value"
                (click)="filter.set(chip.value)"
              >
                {{ chip.label }} ({{ chip.count }})
              </button>
            }
          </div>

          @if (visibleRows().length === 0) {
            <div class="skeleton-panel" data-testid="screener-empty">
              <p>No stocks match the current signal filter.</p>
            </div>
          } @else {
            <div class="table-scroll">
              <table class="results-table" data-testid="screener-results-table">
                <thead>
                  <tr>
                    <th scope="col">Symbol</th>
                    <th scope="col">Name</th>
                    <th scope="col">Sector</th>
                    <th scope="col">Signal</th>
                    <th scope="col">Price</th>
                    <th scope="col">Bar time</th>
                    <th scope="col">Chart</th>
                  </tr>
                </thead>
                <tbody>
                  @for (row of visibleRows(); track row.result.symbol) {
                    <tr [attr.data-testid]="'screener-row-' + row.result.symbol">
                      <td><strong>{{ row.result.symbol }}</strong></td>
                      <td>{{ row.name || '—' }}</td>
                      <td>{{ row.sector || '—' }}</td>
                      <td>
                        <span
                          class="signal-badge"
                          [attr.data-signal]="row.filter"
                          [attr.data-testid]="'screener-signal-' + row.result.symbol"
                        >
                          {{ row.result.state }}
                        </span>
                      </td>
                      <td>{{ formatPrice(row.result.price) }}</td>
                      <td>{{ formatTime(row.result.bar_time) }}</td>
                      <td>
                        <a
                          class="btn-secondary chart-link"
                          routerLink="/chart"
                          [queryParams]="chartParams(row.result)"
                          [attr.data-testid]="'screener-chart-' + row.result.symbol"
                        >
                          Open
                        </a>
                      </td>
                    </tr>
                  }
                </tbody>
              </table>
            </div>
          }

          @if (errors().length > 0) {
            <details class="errors-block" data-testid="screener-errors">
              <summary>{{ errors().length }} symbols could not be scanned</summary>
              <ul>
                @for (err of errors(); track err.symbol) {
                  <li>
                    <strong>{{ err.symbol }}</strong>: {{ err.error }}
                  </li>
                }
              </ul>
            </details>
          }
        </section>
      } @else if (!scanning()) {
        <div class="skeleton-panel" data-testid="screener-placeholder">
          <p>
            Pick a strategy and timeframe, then click
            <strong>Scan Now</strong> to see which stocks currently satisfy its
            BUY or SELL condition.
          </p>
        </div>
      }
    </section>
  `,
  styles: [`
    .screener-layout { display: flex; flex-direction: column; gap: 0.85rem; }
    .screener-header { display: flex; align-items: center; justify-content: space-between; gap: 1rem; flex-wrap: wrap; }
    .header-actions { display: flex; align-items: center; gap: 0.5rem; }
    .screener-header h1 { margin: 0 0 0.2rem; font-size: 1.15rem; }
    .control-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 0.75rem; }
    .field { display: flex; flex-direction: column; gap: 0.25rem; }
    .field-label { font-size: 0.78rem; color: var(--text-secondary); }
    .extra-field { margin-top: 0.6rem; max-width: 360px; }
    .scan-row { display: flex; align-items: center; gap: 0.75rem; margin-top: 0.75rem; flex-wrap: wrap; }
    .error-banner { margin: 0.6rem 0 0; padding: 0.5rem 0.7rem; border-radius: 6px; font-size: 0.82rem; background: rgba(239, 83, 80, 0.14); border: 1px solid var(--status-offline); }
    .screener-results { display: flex; flex-direction: column; gap: 0.6rem; }
    .results-header { display: flex; align-items: center; justify-content: space-between; gap: 0.75rem; flex-wrap: wrap; }
    .search-field input { min-width: 220px; }
    .filter-chips { display: flex; gap: 0.4rem; flex-wrap: wrap; }
    .chip { border: 1px solid var(--border-strong); background: var(--bg-elevated); color: var(--text-secondary); border-radius: 999px; padding: 0.25rem 0.7rem; font-size: 0.78rem; cursor: pointer; }
    .chip.active { border-color: var(--accent-primary); color: var(--text-primary); background: var(--accent-soft); }
    .table-scroll { overflow-x: auto; }
    .results-table { width: 100%; border-collapse: collapse; font-size: 0.82rem; }
    .results-table th { text-align: left; color: var(--text-secondary); font-weight: 500; padding: 0.4rem 0.5rem; border-bottom: 1px solid var(--border-subtle); }
    .results-table td { padding: 0.45rem 0.5rem; border-bottom: 1px solid var(--border-subtle); }
    .signal-badge { font-size: 0.7rem; font-weight: 700; padding: 0.12rem 0.45rem; border-radius: 4px; background: var(--bg-hover); }
    .signal-badge[data-signal='buy'] { color: var(--status-live); }
    .signal-badge[data-signal='sell'] { color: var(--status-offline); }
    .signal-badge[data-signal='hold'] { color: var(--text-secondary); }
    .chart-link { padding: 0.15rem 0.5rem; font-size: 0.75rem; }
    .errors-block { font-size: 0.78rem; color: var(--text-secondary); }
    .errors-block ul { margin: 0.4rem 0 0; padding-left: 1.1rem; }
    .sr-only { position: absolute; width: 1px; height: 1px; overflow: hidden; clip: rect(0, 0, 0, 0); white-space: nowrap; }
    @media (max-width: 900px) { .control-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
  `],
})
export class ScreenerPageComponent implements OnInit {
  private readonly http = inject(HttpClient);
  private readonly destroyRef = inject(DestroyRef);

  protected readonly timeframes = AVAILABLE_TIMEFRAMES;
  protected readonly strategies = signal<readonly SavedStrategyOption[]>([]);
  protected readonly stocks = signal<readonly StockInfo[]>([]);
  protected readonly holdingsSymbols = signal<readonly string[]>([]);
  protected readonly selectedVersionId = signal('');
  protected readonly timeframe = signal<Timeframe>('5m');
  protected readonly universeMode = signal<UniverseMode>('all');
  protected readonly clubGroups = UNIVERSE_CLUB_GROUPS;
  protected readonly selectedClubId = signal<string>('nifty200');
  protected readonly selectedClub = computed<UniverseClub | null>(() => {
    for (const group of UNIVERSE_CLUB_GROUPS) {
      for (const club of group.clubs) {
        if (club.id === this.selectedClubId()) return club;
      }
    }
    return UNIVERSE_CLUB_GROUPS[0]?.clubs[0] ?? null;
  });
  protected readonly symbolsCsv = signal('TCS, INFY');
  protected readonly selectedSector = signal('');
  protected readonly autoRefreshSec = signal(0);

  protected readonly syncing = signal(false);
  protected readonly scanning = signal(false);
  protected readonly hasScanned = signal(false);
  protected readonly results = signal<readonly ScreenerResultRow[]>([]);
  protected readonly errors = signal<readonly ScreenerErrorRow[]>([]);
  protected readonly lastScannedAt = signal('');
  protected readonly elapsedMs = signal<number | null>(null);
  protected readonly filter = signal<SignalFilter>('all');
  protected readonly query = signal('');
  protected readonly banner = signal<string | null>(null);

  protected readonly sectors = computed(() => {
    const set = new Set<string>();
    for (const stock of this.stocks()) {
      if (stock.sector?.trim()) set.add(stock.sector.trim());
    }
    return [...set].sort();
  });

  protected readonly selectedStrategy = computed(
    () =>
      this.strategies().find(
        (s) => s.latest_version_id === this.selectedVersionId(),
      ) ?? null,
  );

  protected readonly universeSymbols = computed(() =>
    resolveUniverse(
      this.universeMode(),
      this.stocks(),
      this.symbolsCsv(),
      this.selectedSector(),
      this.selectedClub()?.symbols ?? [],
      this.holdingsSymbols(),
    ),
  );
  protected readonly universeCount = computed(
    () => this.universeSymbols().length,
  );

  protected readonly counts = computed(() => countBySignal(this.results()));
  protected readonly filterChips = computed(() => {
    const counts = this.counts();
    return [
      { value: 'all' as const, label: 'All', count: counts.all },
      { value: 'buy' as const, label: 'BUY', count: counts.buy },
      { value: 'sell' as const, label: 'SELL', count: counts.sell },
      { value: 'hold' as const, label: 'HOLD', count: counts.hold },
    ];
  });

  protected readonly visibleRows = computed(() =>
    rankScreenerRows(
      this.results(),
      this.filter(),
      this.query(),
      this.stocks(),
    ),
  );

  protected readonly canScan = computed(
    () =>
      !this.scanning() &&
      this.selectedVersionId().length > 0 &&
      this.universeCount() > 0,
  );

  private refreshTimer: ReturnType<typeof setInterval> | null = null;

  constructor() {
    this.destroyRef.onDestroy(() => this.clearRefreshTimer());
  }

  ngOnInit(): void {
    this.loadStrategies();
    this.loadStocks();
    this.loadHoldingSymbols();
  }

  protected onStrategyChange(event: Event): void {
    this.selectedVersionId.set((event.target as HTMLSelectElement).value);
    this.invalidateResults();
  }

  protected onTimeframeChange(event: Event): void {
    const value = (event.target as HTMLSelectElement).value as Timeframe;
    if (!AVAILABLE_TIMEFRAMES.includes(value)) return;
    this.timeframe.set(value);
    this.invalidateResults();
  }

  protected onUniverseChange(event: Event): void {
    const value = (event.target as HTMLSelectElement).value;
    if (
      value !== 'all' &&
      value !== 'sector' &&
      value !== 'symbols' &&
      value !== 'club' &&
      value !== 'holdings'
    )
      return;
    this.universeMode.set(value);
    this.invalidateResults();
  }

  protected onClubChange(event: Event): void {
    this.selectedClubId.set((event.target as HTMLSelectElement).value);
    this.invalidateResults();
  }

  protected onSectorChange(event: Event): void {
    this.selectedSector.set((event.target as HTMLSelectElement).value);
    this.invalidateResults();
  }

  protected onSymbolsInput(event: Event): void {
    this.symbolsCsv.set((event.target as HTMLInputElement).value);
    this.invalidateResults();
  }

  protected onQueryInput(event: Event): void {
    this.query.set((event.target as HTMLInputElement).value);
  }

  protected onAutoRefreshChange(event: Event): void {
    const seconds = Number((event.target as HTMLSelectElement).value);
    this.autoRefreshSec.set(Number.isFinite(seconds) && seconds > 0 ? seconds : 0);
    this.resetRefreshTimer();
  }

  protected scan(): void {
    if (this.scanning()) return;
    const versionId = this.selectedVersionId();
    if (!versionId) {
      this.banner.set('Select a saved strategy first.');
      return;
    }
    const symbols = this.universeSymbols();
    if (symbols.length === 0) {
      this.banner.set('No stocks in the selected universe.');
      return;
    }
    const batches = chunkSymbols(symbols, SCAN_BATCH_SIZE);
    this.scanning.set(true);
    this.banner.set(null);
    from(batches)
      .pipe(
        mergeMap(
          (batch) => this.screenBatch(versionId, batch, this.timeframe()),
          SCAN_BATCH_CONCURRENCY,
        ),
        reduce(
          (acc, outcome) => {
            if (!outcome.response) {
              const message = this.errorMessage(outcome.error);
              return {
                ...acc,
                firstError: acc.firstError ?? outcome.error,
                errors: acc.errors.concat(
                  outcome.symbols.map((symbol) => ({ symbol, error: message })),
                ),
              };
            }
            const res = outcome.response;
            return {
              ...acc,
              succeeded: acc.succeeded + 1,
              results: acc.results.concat(res.results ?? []),
              errors: acc.errors.concat(res.errors ?? []),
              elapsedMs:
                res.elapsed_ms === undefined
                  ? acc.elapsedMs
                  : (acc.elapsedMs ?? 0) + res.elapsed_ms,
              generatedAt: res.generated_at || acc.generatedAt,
            };
          },
          {
            results: [] as ScreenerResultRow[],
            errors: [] as ScreenerErrorRow[],
            elapsedMs: null as number | null,
            generatedAt: '',
            succeeded: 0,
            firstError: null as unknown,
          },
        ),
      )
      .subscribe({
        next: (merged) => {
          this.scanning.set(false);
          if (merged.succeeded === 0) {
            this.results.set([]);
            this.errors.set([]);
            this.hasScanned.set(false);
            this.banner.set(this.errorMessage(merged.firstError));
            return;
          }
          this.results.set(merged.results);
          this.errors.set(merged.errors);
          this.hasScanned.set(true);
          this.lastScannedAt.set(merged.generatedAt);
          this.elapsedMs.set(merged.elapsedMs);
        },
      });
  }

  protected syncStocks(): void {
    if (this.syncing()) return;
    this.syncing.set(true);
    this.banner.set(null);
    this.http
      .post<StockSyncResponse>(
        '/api/v1/stocks/sync',
        {},
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .subscribe({
        next: () => {
          this.syncing.set(false);
          this.loadStocks();
        },
        error: (err: unknown) => {
          this.syncing.set(false);
          this.banner.set(this.errorMessage(err, 'Stock sync failed.'));
        },
      });
  }

  private screenBatch(
    versionId: string,
    symbols: readonly string[],
    timeframe: Timeframe,
  ): Observable<BatchOutcome> {
    const params = new URLSearchParams();
    params.set('symbols', symbols.join(','));
    params.set('tf', timeframe);
    return this.http
      .get<ScreenerResponse>(
        `/api/v1/strategy-versions/${encodeURIComponent(versionId)}/screen?${params.toString()}`,
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .pipe(
        map((response) => ({ response, symbols })),
        catchError((error: unknown) => of({ error, symbols })),
      );
  }

  protected formatPrice(price: number): string {
    return Number.isFinite(price) ? price.toFixed(2) : '—';
  }

  protected formatTime(iso: string): string {
    if (!iso) return '—';
    const date = new Date(iso);
    if (Number.isNaN(date.getTime())) return iso;
    return date.toLocaleTimeString();
  }

  protected chartParams(result: ScreenerResultRow): Record<string, string> {
    const params: Record<string, string> = {
      symbol: result.symbol,
      tf: this.timeframe(),
    };
    const strategy = this.selectedStrategy();
    if (strategy) params['strategy'] = strategy.id;
    return params;
  }

  private invalidateResults(): void {
    this.results.set([]);
    this.errors.set([]);
    this.hasScanned.set(false);
    this.lastScannedAt.set('');
    this.elapsedMs.set(null);
    this.banner.set(null);
  }

  private loadStrategies(): void {
    this.http
      .get<{ strategies?: SavedStrategyOption[] }>('/api/v1/strategies', {
        context: new HttpContext().set(SKIP_ERROR_TOAST, true),
      })
      .pipe(catchError(() => of({ strategies: [] })))
      .subscribe((res) => this.strategies.set(res.strategies ?? []));
  }

  private loadStocks(): void {
    this.http
      .get<{ stocks?: StockInfo[] }>('/api/v1/stocks', {
        context: new HttpContext().set(SKIP_ERROR_TOAST, true),
      })
      .pipe(catchError(() => of({ stocks: [] })))
      .subscribe((res) => {
        const stocks = (res.stocks ?? []).filter(
          (s): s is StockInfo => typeof s.symbol === 'string' && !!s.symbol.trim(),
        );
        this.stocks.set(stocks);
        const available = this.sectors();
        if (!this.selectedSector() && available.length > 0) {
          this.selectedSector.set(available[0] ?? '');
        }
      });
  }

  private loadHoldingSymbols(): void {
    this.http
      .get<{ holdings?: Array<{ symbol?: string }> }>(
        '/api/v1/portfolio/holdings',
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .pipe(catchError(() => of({ holdings: [] })))
      .subscribe((res) => {
        const seen = new Set<string>();
        const symbols: string[] = [];
        for (const holding of res.holdings ?? []) {
          const symbol = holding.symbol?.trim().toUpperCase();
          if (!symbol || seen.has(symbol)) continue;
          seen.add(symbol);
          symbols.push(symbol);
        }
        this.holdingsSymbols.set(symbols);
      });
  }

  private resetRefreshTimer(): void {
    this.clearRefreshTimer();
    const seconds = this.autoRefreshSec();
    if (seconds > 0) {
      this.refreshTimer = setInterval(() => {
        if (!this.scanning() && this.selectedVersionId()) this.scan();
      }, seconds * 1000);
    }
  }

  private clearRefreshTimer(): void {
    if (this.refreshTimer !== null) {
      clearInterval(this.refreshTimer);
      this.refreshTimer = null;
    }
  }

  private errorMessage(err: unknown, fallback = 'Screener scan failed.'): string {
    if (err instanceof HttpErrorResponse) {
      const envelope = extractErrorEnvelope(err);
      if (envelope?.message) return envelope.message;
      if (err.status === 503) {
        return 'Market data is still being prepared. Try scanning again shortly.';
      }
    }
    return fallback;
  }
}
