import {
  ChangeDetectionStrategy,
  Component,
  HostListener,
  computed,
  effect,
  inject,
  input,
  output,
  signal,
} from '@angular/core';

import { AVAILABLE_TIMEFRAMES, Timeframe } from '../../core/state/timeframe.store';
import { ChartDataService } from './chart-data.service';
import { ChartComponent } from './chart.component';
import {
  CHART_STYLES,
  ChartMode,
  ChartStyle,
  OverlaySeriesConfig,
  RangeChangeEvent,
  StrategyAttachment,
  StrategySummary,
  SubchartConfig,
} from './chart.models';
import { SignalInspectorComponent } from './signal-inspector.component';
import { StrategySettingsModalComponent } from './strategy-settings-modal.component';

@Component({
  selector: 'app-chart-pane',
  standalone: true,
  imports: [ChartComponent, SignalInspectorComponent, StrategySettingsModalComponent],
  providers: [ChartDataService],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    @if (enlarged()) {
      <div
        class="enlarge-backdrop"
        (click)="enlarged.set(false)"
        data-testid="chart-enlarge-backdrop"
      ></div>
    }

    <article
      class="chart-pane"
      [class.enlarged]="enlarged()"
      [attr.data-chart-id]="chartId()"
      data-testid="chart-pane"
    >
      <header class="tv-pane-toolbar">
        <div class="toolbar-left">
          <button
            type="button"
            class="tv-tool-btn tv-symbol-btn"
            (click)="openStockPicker.emit()"
            aria-label="Select stock"
            data-testid="chart-symbol-btn"
          >
            <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <circle cx="11" cy="11" r="7"/>
              <path d="M21 21l-4.3-4.3"/>
            </svg>
            <span class="symbol-text">{{ symbol() }}</span>
          </button>

          <span class="tv-sep" aria-hidden="true"></span>

          <div
            class="tf-group"
            role="group"
            [attr.aria-label]="'Timeframe for ' + symbol()"
          >
            @for (tf of availableTimeframes; track tf) {
              <button
                type="button"
                class="tf-btn"
                [class.active]="tf === timeframe()"
                (click)="timeframeChange.emit(tf)"
                [attr.data-testid]="'chart-tf-' + tf"
              >
                {{ tf }}
              </button>
            }
          </div>

          <span class="tv-sep" aria-hidden="true"></span>

          <button
            type="button"
            class="tv-tool-btn"
            title="Chart style"
            aria-label="Chart style"
            [attr.aria-expanded]="styleMenuOpen()"
            (click)="styleMenuOpen.set(!styleMenuOpen())"
            data-testid="chart-style-btn"
          >
            <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" aria-hidden="true">
              <path d="M9 4v3m0 8v5M7 7h4v8H7z"/>
              <path d="M17 6v4m0 6v4m-2-10h4v6h-4z"/>
            </svg>
            <span class="style-label">{{ chartStyleLabel() }}</span>
          </button>

          <span class="tv-sep" aria-hidden="true"></span>

          <button
            type="button"
            class="tv-tool-btn"
            (click)="openStrategyPicker.emit()"
            data-testid="chart-strategy-btn"
          >
            <span class="fx-glyph" aria-hidden="true">fx</span>
            <span class="strategy-text">{{ strategyLabel() }}</span>
          </button>

          @if (primaryDebugVersionId()) {
            <button
              type="button"
              class="tv-tool-btn"
              (click)="openDebugFor(primaryDebugVersionId(), strategyLabel())"
              data-testid="chart-debug-btn"
            >
              Debug
            </button>
          }
        </div>

        <div class="toolbar-right">
          <span class="mode-tag" [class.backtest]="chartMode() === 'backtest'">
            {{ chartMode() === 'backtest' ? 'BACKTEST' : 'LIVE' }}
          </span>

          <button
            type="button"
            class="tv-icon-btn"
            [attr.aria-label]="enlarged() ? 'Restore chart size' : 'Enlarge chart'"
            [title]="enlarged() ? 'Restore chart size' : 'Enlarge chart'"
            (click)="toggleEnlarge()"
            data-testid="chart-enlarge-btn"
          >
            @if (enlarged()) {
              <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path d="M4 14h6v6M20 10h-6V4M14 10l7-7M10 14l-7 7"/>
              </svg>
            } @else {
              <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path d="M15 3h6v6M9 21H3v-6M21 3l-7 7M3 21l7-7"/>
              </svg>
            }
          </button>

          @if (removable()) {
            <button
              type="button"
              class="tv-icon-btn danger"
              aria-label="Remove chart"
              title="Remove chart"
              (click)="remove.emit()"
              data-testid="remove-chart-btn"
            >
              &times;
            </button>
          }
        </div>
      </header>

      @if (styleMenuOpen()) {
        <div class="style-menu" role="menu" aria-label="Chart styles" data-testid="chart-style-menu">
          @for (s of chartStyles; track s.id) {
            <button
              type="button"
              role="menuitem"
              class="style-option"
              [class.active]="activeChartStyle() === s.id"
              (click)="selectChartStyle(s.id)"
              [attr.data-testid]="'chart-style-' + s.id"
            >
              {{ s.label }}
            </button>
          }
        </div>
      }

      <div class="chart-stage-wrap">
        <app-chart
          [symbol]="symbol()"
          [timeframe]="timeframe()"
          [bars]="chartData.bars()"
          [liveUpdate]="chartData.liveUpdate()"
          [overlays]="renderedOverlays()"
          [subcharts]="renderedSubcharts()"
          [markers]="chartData.markers()"
          [equityCurve]="chartData.equityCurve()"
          [chartStyle]="activeChartStyle()"
          [mode]="chartMode()"
          [isLive]="chartData.isLive()"
          [lastTickTime]="chartData.lastTickTime()"
          [backfillProgress]="chartData.backfillProgress()"
          (rangeChange)="onChartRangeChange($event)"
        >
          <ng-container chart-overlay-controls>
            <div class="tv-legend-stack">
              <div class="tv-symbol-legend">
                <span class="legend-symbol">{{ symbol() }}</span>
                <span class="legend-dot">&middot;</span>
                <span class="legend-tf">{{ timeframe() }}</span>
                <span class="legend-dot">&middot;</span>
                <span class="legend-exch">NSE</span>
              </div>

              @if (chartData.loadingOlder()) {
                <p class="indicator-status muted" data-testid="loading-older-bars">
                  loading older bars&hellip;
                </p>
              } @else if (chartData.olderHistoryError()) {
                <p class="indicator-status error" role="alert" data-testid="older-bars-error">
                  {{ chartData.olderHistoryError() }}
                </p>
              } @else if (
                chartData.historyLoaded() &&
                !chartData.loadingHistory() &&
                chartData.bars().length === 0
              ) {
                <p class="indicator-status error" role="alert" data-testid="chart-empty-state">
                  No candle data available for {{ symbol() }} on {{ timeframe() }}.
                </p>
              }

              @for (att of effectiveAttachments(); track att.id) {
                <div
                  class="strategy-legend-row"
                  [class.dim]="att.hidden || !isVisibleOnTf(att)"
                  data-testid="strategy-legend"
                >
                  <span class="legend-label">{{ att.name }}</span>
                  <span class="legend-actions">
                    <button
                      type="button"
                      class="legend-icon-btn"
                      [title]="att.hidden ? 'Show' : 'Hide'"
                      [attr.aria-label]="att.hidden ? 'Show ' + att.name : 'Hide ' + att.name"
                      (click)="toggleStrategyHidden.emit(att.id)"
                      [attr.data-testid]="'strategy-toggle-eye-' + att.id"
                    >
                      @if (att.hidden) {
                        <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.8"><path d="M17.9 17.9A10 10 0 0 1 12 20c-7 0-11-8-11-8a18 18 0 0 1 5.1-5.9M9.9 4.2A9.1 9.1 0 0 1 12 4c7 0 11 8 11 8a18 18 0 0 1-2.2 3.2"/><path d="M1 1l22 22"/></svg>
                      } @else {
                        <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.8"><path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z"/><circle cx="12" cy="12" r="3"/></svg>
                      }
                    </button>
                    <button
                      type="button"
                      class="legend-icon-btn"
                      title="Settings"
                      [attr.aria-label]="att.name + ' settings'"
                      (click)="settingsTargetId.set(att.id)"
                      [attr.data-testid]="'strategy-settings-btn-' + att.id"
                    >
                      <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.8"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.6.85 1 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/></svg>
                    </button>
                    <button
                      type="button"
                      class="legend-icon-btn"
                      title="Inspect signals"
                      [attr.aria-label]="'Debug ' + att.name"
                      (click)="openDebugFor(att.versionId, att.name)"
                    >
                      &#123;&#125;
                    </button>
                    <button
                      type="button"
                      class="legend-icon-btn danger"
                      title="Remove strategy"
                      [attr.aria-label]="'Remove ' + att.name"
                      (click)="removeStrategy.emit(att.id)"
                      [attr.data-testid]="'strategy-remove-btn-' + att.id"
                    >
                      <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M3 6h18M8 6V4h8v2M19 6l-1 14H6L5 6"/></svg>
                    </button>
                  </span>
                  @for (chip of chipsFor(att); track chip.name) {
                    <span class="legend-chip">
                      <i [style.background]="chip.color"></i>{{ chip.name }}
                    </span>
                  }
                </div>
              }

              @if (chartData.indicatorStatus() === 'loading') {
                <p class="indicator-status muted" data-testid="strategy-indicator-loading">
                  Computing strategy indicators…
                </p>
              } @else if (chartData.indicatorStatus() === 'error') {
                <p class="indicator-status error" role="alert" data-testid="strategy-indicator-error">
                  Strategy indicators unavailable: {{ chartData.indicatorError() }}
                </p>
              } @else if (chartData.indicatorStatus() === 'empty') {
                <p class="indicator-status muted" data-testid="strategy-indicator-empty">
                  This strategy declares no plottable indicator columns.
                </p>
              }
            </div>
          </ng-container>
        </app-chart>
      </div>

      @if (debugTarget(); as dbg) {
        <app-signal-inspector
          [versionId]="dbg.versionId"
          [symbol]="symbol()"
          [timeframe]="timeframe()"
          [strategyLabel]="dbg.label"
          (close)="debugTarget.set(null)"
        />
      }

      @if (settingsTarget(); as att) {
        <app-strategy-settings-modal
          [attachment]="att"
          [overlays]="overlaysFor(att)"
          [subcharts]="subchartsFor(att)"
          (save)="onSettingsSaved(att.id, $event)"
          (cancel)="settingsTargetId.set(null)"
        />
      }
    </article>
  `,
  styles: [`
    :host { display: flex; min-width: 0; min-height: 0; }
    .enlarge-backdrop { position: fixed; inset: 0; z-index: 150; background: rgba(10, 13, 20, 0.78); backdrop-filter: blur(6px); }
    .chart-pane { position: relative; display: flex; flex-direction: column; background: var(--bg-canvas); min-width: 0; min-height: 0; flex: 1; overflow: hidden; }
    .chart-pane.enlarged { position: fixed; inset: 1rem; z-index: 160; border: 1px solid var(--border-strong); border-radius: 4px; box-shadow: 0 24px 64px rgba(0, 0, 0, 0.7); }
    .tv-pane-toolbar { display: flex; align-items: center; justify-content: space-between; gap: 0.25rem; height: 38px; padding: 0 0.35rem 0 0.5rem; background: var(--bg-surface); border-bottom: 1px solid var(--border-subtle); flex-shrink: 0; overflow: hidden; }
    .toolbar-left { display: flex; align-items: center; gap: 0.25rem; flex: 1; min-width: 0; overflow-x: auto; scrollbar-width: none; }
    .toolbar-left::-webkit-scrollbar { display: none; }
    .toolbar-right { display: inline-flex; align-items: center; gap: 0.2rem; flex-shrink: 0; padding-left: 0.35rem; background: var(--bg-surface); border-left: 1px solid var(--border-subtle); }
    .tv-sep { width: 1px; height: 20px; background: var(--border-subtle); margin: 0 0.15rem; flex-shrink: 0; }
    .tv-tool-btn, .tf-btn, .tv-icon-btn, .legend-icon-btn { display: inline-flex; align-items: center; justify-content: center; border: none; border-radius: 4px; background: transparent; color: var(--text-secondary); cursor: pointer; }
    .tv-tool-btn { gap: 0.3rem; height: 28px; padding: 0 0.5rem; color: var(--text-primary); font-size: 0.78rem; font-weight: 500; white-space: nowrap; }
    .tv-symbol-btn { font-weight: 700; }
    .fx-glyph { font-family: Georgia, serif; font-style: italic; font-weight: 700; color: var(--text-secondary); }
    .style-label { font-size: 0.74rem; color: var(--text-secondary); }
    .tf-group { display: inline-flex; align-items: center; gap: 1px; }
    .tf-btn { height: 26px; min-width: 24px; padding: 0 0.35rem; font-size: 0.75rem; font-weight: 500; }
    .tv-tool-btn:hover, .tf-btn:hover, .tv-icon-btn:hover, .legend-icon-btn:hover { background: var(--bg-hover); color: var(--text-primary); }
    .tf-btn.active { background: var(--accent-soft); color: #5b9cf6; font-weight: 700; }
    .mode-tag { font-size: 0.65rem; font-weight: 700; letter-spacing: 0.05em; padding: 0.15rem 0.4rem; border-radius: 3px; background: rgba(38, 166, 154, 0.14); color: #26a69a; }
    .mode-tag.backtest { background: rgba(41, 98, 255, 0.16); color: #5b9cf6; }
    .tv-icon-btn { width: 28px; height: 28px; font-size: 1.05rem; }
    .tv-icon-btn.danger:hover, .legend-icon-btn.danger:hover { color: #f77c80; }
    .style-menu { position: absolute; top: 38px; left: 160px; z-index: 40; display: flex; flex-direction: column; min-width: 170px; padding: 4px; border-radius: 4px; background: #1e222d; border: 1px solid #363a45; box-shadow: 0 12px 32px rgba(0, 0, 0, 0.55); }
    .style-option { padding: 0.4rem 0.65rem; border: none; border-radius: 3px; background: transparent; color: var(--text-primary); font-size: 0.78rem; text-align: left; cursor: pointer; }
    .style-option:hover { background: var(--bg-hover); }
    .style-option.active { background: var(--accent-soft); color: #5b9cf6; font-weight: 600; }
    .chart-stage-wrap { position: relative; display: flex; flex: 1; min-width: 0; min-height: 0; }
    .tv-legend-stack { position: absolute; top: 8px; left: 52px; z-index: 12; pointer-events: none; display: flex; flex-direction: column; gap: 3px; max-width: calc(100% - 120px); }
    .tv-symbol-legend { display: inline-flex; align-items: center; gap: 0.35rem; font-size: 0.85rem; }
    .legend-symbol { font-weight: 700; color: var(--text-primary); }
    .legend-tf, .legend-exch, .legend-dot { color: var(--text-secondary); font-size: 0.76rem; }
    .strategy-legend-row { pointer-events: auto; display: inline-flex; align-items: center; flex-wrap: wrap; gap: 0.35rem; width: fit-content; padding: 1px 6px; border-radius: 3px; background: rgba(19, 23, 34, 0.72); font-size: 0.74rem; }
    .strategy-legend-row.dim { opacity: 0.5; }
    .legend-label { font-weight: 600; color: #5b9cf6; }
    .legend-actions { display: inline-flex; align-items: center; gap: 1px; }
    .legend-icon-btn { width: 20px; height: 20px; font-size: 0.68rem; padding: 0; }
    .legend-chip { display: inline-flex; align-items: center; gap: 0.25rem; color: var(--text-primary); }
    .legend-chip i { display: inline-block; width: 8px; height: 8px; border-radius: 2px; }
    .indicator-status { margin: 0; font-size: 0.74rem; }
    .indicator-status.error { color: #f77c80; }
  `],
})
export class ChartPaneComponent {
  protected readonly chartData = inject(ChartDataService);
  protected readonly availableTimeframes = AVAILABLE_TIMEFRAMES;
  protected readonly chartStyles = CHART_STYLES;

  readonly chartId = input.required<string>();
  readonly symbol = input.required<string>();
  readonly timeframe = input.required<Timeframe>();
  readonly watchlist = input.required<readonly string[]>();
  readonly strategies = input.required<readonly StrategySummary[]>();
  readonly attachments = input<readonly StrategyAttachment[]>([]);
  readonly strategyId = input<string>('');
  readonly versionId = input<string>('');
  readonly runId = input<string>('');
  readonly chartStyle = input<ChartStyle>('candles');
  readonly removable = input<boolean>(false);

  readonly symbolChange = output<string>();
  readonly timeframeChange = output<Timeframe>();
  readonly chartStyleChange = output<ChartStyle>();
  readonly openStockPicker = output<void>();
  readonly openStrategyPicker = output<void>();
  readonly remove = output<void>();
  readonly removeStrategy = output<string>();
  readonly toggleStrategyHidden = output<string>();
  readonly updateStrategySettings = output<{
    attachmentId: string;
    patch: Pick<StrategyAttachment, 'seriesStyles' | 'visibleTimeframes' | 'paramOverrides'>;
  }>();

  protected readonly enlarged = signal<boolean>(false);
  protected readonly styleMenuOpen = signal<boolean>(false);
  private readonly localChartStyle = signal<ChartStyle | null>(null);
  protected readonly activeChartStyle = computed<ChartStyle>(
    () => this.localChartStyle() ?? this.chartStyle(),
  );
  protected readonly settingsTargetId = signal<string | null>(null);
  protected readonly debugTarget = signal<{ versionId: string; label: string } | null>(null);

  protected readonly chartMode = computed<ChartMode>(() =>
    this.runId().trim() ? 'backtest' : 'live',
  );

  protected readonly chartStyleLabel = computed<string>(
    () => this.chartStyles.find((s) => s.id === this.activeChartStyle())?.label ?? 'Candles',
  );

  protected readonly effectiveAttachments = computed<readonly StrategyAttachment[]>(() => {
    const list = this.attachments();
    if (list.length > 0) {
      return list;
    }
    const vid = this.versionId().trim();
    if (!vid) {
      return [];
    }
    return [
      {
        id: `legacy-${vid}`,
        strategyId: this.strategyId(),
        versionId: vid,
        name: this.strategyLabel(),
        hidden: false,
        visibleTimeframes: [],
        seriesStyles: {},
        paramOverrides: {},
      },
    ];
  });

  protected readonly primaryDebugVersionId = computed<string>(
    () => this.effectiveAttachments()[0]?.versionId ?? '',
  );

  protected readonly settingsTarget = computed<StrategyAttachment | null>(() => {
    const id = this.settingsTargetId();
    return id ? (this.effectiveAttachments().find((a) => a.id === id) ?? null) : null;
  });

  protected readonly strategyLabel = computed<string>(() => {
    const list = this.attachments();
    if (list.length > 1) {
      return `${list.length} strategies`;
    }
    if (list.length === 1) {
      return list[0]!.name;
    }
    const sid = this.strategyId().trim();
    if (sid) {
      const match = this.strategies().find((st) => st.id === sid);
      if (match) {
        return `${match.name} (v${match.current_version})`;
      }
    }
    const vid = this.versionId().trim();
    return vid ? `Version ${vid.slice(0, 8)}…` : 'None';
  });

  protected readonly renderedOverlays = computed<readonly OverlaySeriesConfig[]>(() =>
    this.applyAttachmentStyles(this.chartData.overlays()),
  );

  protected readonly renderedSubcharts = computed<readonly SubchartConfig[]>(() =>
    this.applyAttachmentStyles(this.chartData.subcharts()),
  );

  constructor() {
    effect(
      () => {
        const id = this.chartId();
        const symbol = this.symbol();
        const tf = this.timeframe();
        this.chartData.setSlotId(id);
        this.chartData.activateView(symbol, tf);
      },
      { allowSignalWrites: true },
    );

    effect(
      () => {
        const symbol = this.symbol();
        const tf = this.timeframe();
        const vids = this.effectiveAttachments().map((a) => a.versionId);
        this.chartData.loadStrategiesIndicators(vids, symbol, tf);
      },
      { allowSignalWrites: true },
    );

    effect(
      () => {
        const symbol = this.symbol();
        const run = this.runId();
        this.chartData.loadBacktestResults(run, symbol);
      },
      { allowSignalWrites: true },
    );
  }

  @HostListener('document:keydown.escape')
  protected onEscape(): void {
    this.debugTarget.set(null);
    this.settingsTargetId.set(null);
    this.styleMenuOpen.set(false);
    this.enlarged.set(false);
  }

  protected toggleEnlarge(): void {
    this.enlarged.update((v) => !v);
  }

  protected selectChartStyle(style: ChartStyle): void {
    this.localChartStyle.set(style);
    this.chartStyleChange.emit(style);
    this.styleMenuOpen.set(false);
  }

  protected openDebugFor(versionId: string, label: string): void {
    this.debugTarget.set({ versionId, label });
  }

  protected isVisibleOnTf(att: StrategyAttachment): boolean {
    return att.visibleTimeframes.length === 0 || att.visibleTimeframes.includes(this.timeframe());
  }

  protected overlaysFor(att: StrategyAttachment): readonly OverlaySeriesConfig[] {
    return this.chartData.strategyResults()[att.versionId]?.overlays ?? [];
  }

  protected subchartsFor(att: StrategyAttachment): readonly SubchartConfig[] {
    return this.chartData.strategyResults()[att.versionId]?.subcharts ?? [];
  }

  protected chipsFor(att: StrategyAttachment): ReadonlyArray<{ name: string; color: string }> {
    const raw = [...this.overlaysFor(att), ...this.subchartsFor(att)];
    return raw
      .filter((s) => att.seriesStyles[s.name]?.visible !== false)
      .map((s) => ({ name: s.name, color: att.seriesStyles[s.name]?.color ?? s.color }));
  }

  protected onSettingsSaved(
    attachmentId: string,
    patch: Pick<StrategyAttachment, 'seriesStyles' | 'visibleTimeframes' | 'paramOverrides'>,
  ): void {
    this.updateStrategySettings.emit({ attachmentId, patch });
    this.settingsTargetId.set(null);
  }

  protected onChartRangeChange(ev: RangeChangeEvent): void {
    if (ev.from < 10) {
      queueMicrotask(() => this.chartData.loadOlderHistory());
    }
  }

  private applyAttachmentStyles<T extends OverlaySeriesConfig | SubchartConfig>(
    series: readonly T[],
  ): T[] {
    const atts = this.effectiveAttachments();
    if (atts.length === 0) {
      return [...series];
    }
    const byVid = new Map(atts.map((a) => [a.versionId, a]));
    const out: T[] = [];
    for (const s of series) {
      const att = (s.sourceVersionId ? byVid.get(s.sourceVersionId) : atts[0]) ?? null;
      if (att && (att.hidden || !this.isVisibleOnTf(att))) {
        continue;
      }
      const override = att?.seriesStyles[s.name];
      if (override?.visible === false) {
        continue;
      }
      out.push({
        ...s,
        color: override?.color ?? s.color,
        lineWidth: override?.lineWidth ?? s.lineWidth,
        lineStyle: override?.lineStyle ?? s.lineStyle,
      });
    }
    return out;
  }
}
