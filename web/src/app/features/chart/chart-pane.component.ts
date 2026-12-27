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
import { FormsModule } from '@angular/forms';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';

import { AVAILABLE_TIMEFRAMES, Timeframe } from '../../core/state/timeframe.store';
import { UiStore } from '../../core/state/ui.store';
import { ChartDataService } from './chart-data.service';
import { ChartComponent } from './chart.component';
import { computeBuiltinIndicators, defaultIndicatorParams, getIndicatorDefinition } from './builtin-indicators';
import {
  BuiltinIndicatorInstance,
  ChartBar,
  CHART_STYLES,
  ChartDisplayOptions,
  ChartMode,
  ChartStyle,
  DEFAULT_CHART_DISPLAY_OPTIONS,
  OverlaySeriesConfig,
  RangeChangeEvent,
  StrategyAttachment,
  StrategySummary,
  SubchartConfig,
} from './chart.models';
import { ChartSettingsModalComponent } from './chart-settings-modal.component';
import { CompareSymbolModalComponent } from './compare-symbol-modal.component';
import { IndicatorPickerComponent } from './indicator-picker.component';
import { IndicatorSettingsModalComponent } from './indicator-settings-modal.component';
import { PriceAlertModalComponent } from './price-alert-modal.component';
import {
  PriceAlert,
  PriceAlertCondition,
  PriceAlertStore,
} from './price-alerts';
import { SignalInspectorComponent } from './signal-inspector.component';
import { StrategySettingsModalComponent } from './strategy-settings-modal.component';

@Component({
  selector: 'app-chart-pane',
  standalone: true,
  imports: [
    FormsModule,
    ChartComponent,
    SignalInspectorComponent,
    StrategySettingsModalComponent,
    IndicatorPickerComponent,
    IndicatorSettingsModalComponent,
    PriceAlertModalComponent,
    ChartSettingsModalComponent,
    CompareSymbolModalComponent,
  ],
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

          <button
            type="button"
            class="tv-tool-btn"
            title="Indicators"
            aria-label="Add indicator"
            (click)="indicatorPickerOpen.set(true)"
            data-testid="chart-indicators-btn"
          >
            <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="M3 15c2-5 4-8 6-8s3 4 5 4 3-5 5-5 2 3 2 3"/>
              <path d="M3 19h18"/>
            </svg>
            <span class="strategy-text">{{ indicatorButtonLabel() }}</span>
          </button>

          <button
            type="button"
            class="tv-tool-btn"
            [class.active-tool]="replayActive()"
            title="Bar replay"
            aria-label="Bar replay"
            (click)="toggleReplay()"
            data-testid="chart-replay-btn"
          >
            <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="M4 12a8 8 0 1 0 2.3-5.6L4 8"/>
              <path d="M4 3v5h5"/>
              <path d="M10 9l5 3-5 3z"/>
            </svg>
            <span class="strategy-text">Replay</span>
          </button>

          <button
            type="button"
            class="tv-tool-btn"
            title="Price alerts"
            aria-label="Price alerts"
            (click)="alertModalOpen.set(true)"
            data-testid="chart-alert-btn"
          >
            <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="M18 8a6 6 0 0 0-12 0c0 7-3 9-3 9h18s-3-2-3-9"/>
              <path d="M13.7 21a2 2 0 0 1-3.4 0"/>
            </svg>
            <span class="strategy-text">{{ alertButtonLabel() }}</span>
          </button>

          <button
            type="button"
            class="tv-tool-btn"
            title="Compare symbol"
            aria-label="Compare symbol"
            (click)="compareModalOpen.set(true)"
            data-testid="chart-compare-btn"
          >
            <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="M4 17l5-6 4 4 7-8"/>
              <path d="M4 7h5M15 17h5"/>
            </svg>
            <span class="strategy-text">{{ compareSymbol() || 'Compare' }}</span>
          </button>

          <button
            type="button"
            class="tv-tool-btn"
            title="Chart settings"
            aria-label="Chart settings"
            (click)="chartSettingsOpen.set(true)"
            data-testid="chart-settings-btn"
          >
            <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <circle cx="12" cy="12" r="3"/>
              <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.6.85 1 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/>
            </svg>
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
          [bars]="displayedBars()"
          [liveUpdate]="displayedLiveUpdate()"
          [overlays]="renderedOverlays()"
          [subcharts]="renderedSubcharts()"
          [markers]="replayActive() ? [] : chartData.markers()"
          [equityCurve]="replayActive() ? [] : chartData.equityCurve()"
          [chartStyle]="activeChartStyle()"
          [mode]="chartMode()"
          [isLive]="chartData.isLive()"
          [lastTickTime]="chartData.lastTickTime()"
          [backfillProgress]="chartData.backfillProgress()"
          [drawingStorageKey]="drawingStorageKey()"
          [displayOptions]="displayOptions()"
          (rangeChange)="onChartRangeChange($event)"
        >
          <ng-container chart-overlay-controls>
            @if (orderBookPie(); as pie) {
              <div
                class="orderbook-pie"
                role="img"
                [attr.aria-label]="pie.label"
                [title]="pie.label"
                data-testid="orderbook-pie"
              >
                <div class="orderbook-pie-ring" [style.background]="pie.background"></div>
                <span class="orderbook-pie-label">B {{ pie.buyPct }}% · S {{ pie.sellPct }}%</span>
              </div>
            }
            <div class="tv-legend-stack">
              <div class="tv-symbol-legend">
                <span class="legend-symbol">{{ symbol() }}</span>
                <span class="legend-dot">&middot;</span>
                <span class="legend-tf">{{ timeframe() }}</span>
                <span class="legend-dot">&middot;</span>
                <span class="legend-exch">NSE</span>
                @if (latestBar(); as bar) {
                  <span class="legend-ohlc">
                    O {{ bar.open.toFixed(2) }} H {{ bar.high.toFixed(2) }} L {{ bar.low.toFixed(2) }} C {{ bar.close.toFixed(2) }}
                  </span>
                }
                @if (latestChangePct(); as pct) {
                  <span class="legend-change" [class.up]="pct >= 0" [class.down]="pct < 0">
                    {{ pct >= 0 ? '+' : '' }}{{ pct.toFixed(2) }}%
                  </span>
                }
              </div>

              @if (compareOverlay(); as cmp) {
                <div class="strategy-legend-row" data-testid="compare-legend">
                  <span class="legend-label">{{ cmp.name }}</span>
                  <span class="legend-actions">
                    <button
                      type="button"
                      class="legend-icon-btn danger"
                      title="Remove comparison"
                      aria-label="Remove comparison"
                      (click)="clearCompare()"
                      data-testid="compare-remove-btn"
                    >
                      &times;
                    </button>
                  </span>
                  <span class="legend-chip"><i [style.background]="cmp.color"></i>Normalized</span>
                </div>
              }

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
                    <button
                      type="button"
                      class="legend-chip"
                      [class.dim]="!chip.visible"
                      [attr.aria-pressed]="chip.visible"
                      [attr.title]="(chip.visible ? 'Hide ' : 'Show ') + chip.name"
                      (click)="toggleStrategySeries(att, chip.name)"
                      [attr.data-testid]="'strategy-series-toggle-' + att.id + '-' + chip.name"
                    >
                      <i [style.background]="chip.color"></i>{{ chip.name }}
                    </button>
                  }
                </div>
              }

              @for (ind of indicators(); track ind.id) {
                @if (indicatorInfo(ind.id); as info) {
                  <div
                    class="strategy-legend-row indicator-legend-row"
                    [class.dim]="ind.visible === false"
                    data-testid="indicator-legend"
                    [attr.data-indicator-id]="ind.id"
                  >
                    <span class="legend-label">{{ info.title }}</span>
                    <span class="legend-actions">
                      <button
                        type="button"
                        class="legend-icon-btn"
                        [title]="ind.visible === false ? 'Show' : 'Hide'"
                        [attr.aria-label]="(ind.visible === false ? 'Show ' : 'Hide ') + info.title"
                        (click)="toggleIndicatorVisible(ind.id)"
                        [attr.data-testid]="'indicator-toggle-eye-' + ind.id"
                      >
                        @if (ind.visible === false) {
                          <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.8"><path d="M17.9 17.9A10 10 0 0 1 12 20c-7 0-11-8-11-8a18 18 0 0 1 5.1-5.9M9.9 4.2A9.1 9.1 0 0 1 12 4c7 0 11 8 11 8a18 18 0 0 1-2.2 3.2"/><path d="M1 1l22 22"/></svg>
                        } @else {
                          <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.8"><path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z"/><circle cx="12" cy="12" r="3"/></svg>
                        }
                      </button>
                      <button
                        type="button"
                        class="legend-icon-btn"
                        title="Settings"
                        [attr.aria-label]="info.title + ' settings'"
                        (click)="openIndicatorSettings(ind.id)"
                        [attr.data-testid]="'indicator-settings-btn-' + ind.id"
                      >
                        <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.8"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9c.26.6.85 1 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/></svg>
                      </button>
                      <button
                        type="button"
                        class="legend-icon-btn danger"
                        title="Remove indicator"
                        [attr.aria-label]="'Remove ' + info.title"
                        (click)="removeIndicator(ind.id)"
                        [attr.data-testid]="'indicator-remove-btn-' + ind.id"
                      >
                        <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M3 6h18M8 6V4h8v2M19 6l-1 14H6L5 6"/></svg>
                      </button>
                    </span>
                    @for (chip of info.series; track chip.key) {
                      <button
                        type="button"
                        class="legend-chip"
                        [class.dim]="!chip.visible"
                        [attr.aria-pressed]="chip.visible"
                        [attr.title]="(chip.visible ? 'Hide ' : 'Show ') + chip.label"
                        (click)="toggleIndicatorSeries(ind.id, chip.key)"
                        [attr.data-testid]="'indicator-series-toggle-' + ind.id + '-' + chip.key"
                      >
                        <i [style.background]="chip.color"></i>{{ chip.label }}
                      </button>
                    }
                  </div>
                }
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
        @if (replayActive()) {
          <div class="replay-bar" role="group" aria-label="Bar replay controls" data-testid="replay-controls">
            <button
              type="button"
              class="replay-btn"
              aria-label="Previous bar"
              title="Previous bar"
              [disabled]="replayIndex() <= 0"
              (click)="stepReplay(-1)"
              data-testid="replay-prev-btn"
            >
              &#9698;
            </button>
            <button
              type="button"
              class="replay-btn primary"
              [attr.aria-label]="replayPlaying() ? 'Pause replay' : 'Play replay'"
              [title]="replayPlaying() ? 'Pause' : 'Play'"
              (click)="toggleReplayPlay()"
              data-testid="replay-play-btn"
            >
              {{ replayPlaying() ? '❚❚' : '▶' }}
            </button>
            <button
              type="button"
              class="replay-btn"
              aria-label="Next bar"
              title="Next bar"
              [disabled]="replayIndex() >= replayMax()"
              (click)="stepReplay(1)"
              data-testid="replay-next-btn"
            >
              &#9699;
            </button>
            <input
              type="range"
              class="replay-slider"
              aria-label="Replay position"
              min="0"
              [max]="replayMax()"
              [value]="replayIndex()"
              (input)="onReplaySlider($event)"
              data-testid="replay-slider"
            />
            <span class="replay-readout" data-testid="replay-readout">{{ replayIndex() + 1 }} / {{ replayMax() + 1 }}</span>
            <select
              class="replay-speed"
              aria-label="Replay speed"
              [ngModel]="replaySpeed()"
              (ngModelChange)="setReplaySpeed($event)"
              data-testid="replay-speed"
            >
              <option [value]="1">1x</option>
              <option [value]="2">2x</option>
              <option [value]="4">4x</option>
            </select>
            <button
              type="button"
              class="replay-exit"
              (click)="exitReplay()"
              data-testid="replay-exit-btn"
            >
              Exit
            </button>
          </div>
        }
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

      @if (indicatorPickerOpen()) {
        <app-indicator-picker
          [symbol]="symbol()"
          [instances]="indicators()"
          (add)="onIndicatorAdded($event)"
          (close)="indicatorPickerOpen.set(false)"
        />
      }

      @if (settingsIndicator(); as ind) {
        <app-indicator-settings-modal
          [instance]="ind"
          (save)="onIndicatorSaved($event)"
          (cancel)="settingsIndicatorId.set(null)"
        />
      }

      @if (alertModalOpen()) {
        <app-price-alert-modal
          [symbol]="symbol()"
          [currentPrice]="currentPrice()"
          [alerts]="symbolAlerts()"
          (create)="onCreateAlert($event)"
          (remove)="onRemoveAlert($event)"
          (close)="alertModalOpen.set(false)"
        />
      }

      @if (compareModalOpen()) {
        <app-compare-symbol-modal
          [watchlist]="watchlist()"
          [currentSymbol]="symbol()"
          [compareSymbol]="compareSymbol()"
          (select)="onCompareSelected($event)"
          (close)="compareModalOpen.set(false)"
        />
      }

      @if (chartSettingsOpen()) {
        <app-chart-settings-modal
          [options]="displayOptions()"
          (save)="onChartSettingsSaved($event)"
          (cancel)="chartSettingsOpen.set(false)"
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
    .tv-tool-btn.active-tool { color: #5b9cf6; background: var(--accent-soft); }
    .chart-stage-wrap { position: relative; display: flex; flex: 1; min-width: 0; min-height: 0; }
    .orderbook-pie { position: absolute; top: 8px; right: 88px; z-index: 12; display: flex; flex-direction: column; align-items: center; gap: 2px; }
    .orderbook-pie-ring { width: 46px; height: 46px; border-radius: 50%; box-shadow: 0 0 0 1px rgba(0, 0, 0, 0.45); }
    .orderbook-pie-label { padding: 0 0.25rem; border-radius: 3px; background: rgba(19, 23, 34, 0.72); color: var(--text-secondary); font-size: 0.65rem; white-space: nowrap; }
  `],
})
export class ChartPaneComponent {
  protected readonly chartData = inject(ChartDataService);
  private readonly ui = inject(UiStore);
  private readonly alertStore = inject(PriceAlertStore);
  private readonly destroyRef = inject(DestroyRef);
  protected readonly availableTimeframes = AVAILABLE_TIMEFRAMES;
  protected readonly chartStyles = CHART_STYLES;

  readonly chartId = input.required<string>();
  readonly symbol = input.required<string>();
  readonly timeframe = input.required<Timeframe>();
  readonly watchlist = input.required<readonly string[]>();
  readonly strategies = input.required<readonly StrategySummary[]>();
  readonly attachments = input<readonly StrategyAttachment[]>([]);
  readonly indicators = input<readonly BuiltinIndicatorInstance[]>([]);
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
  readonly indicatorsChange = output<readonly BuiltinIndicatorInstance[]>();

  protected readonly enlarged = signal<boolean>(false);
  protected readonly styleMenuOpen = signal<boolean>(false);
  private readonly localChartStyle = signal<ChartStyle | null>(null);
  protected readonly activeChartStyle = computed<ChartStyle>(
    () => this.localChartStyle() ?? this.chartStyle(),
  );
  protected readonly settingsTargetId = signal<string | null>(null);
  protected readonly indicatorPickerOpen = signal<boolean>(false);
  protected readonly settingsIndicatorId = signal<string | null>(null);
  protected readonly alertModalOpen = signal<boolean>(false);
  protected readonly compareModalOpen = signal<boolean>(false);
  protected readonly chartSettingsOpen = signal<boolean>(false);
  protected readonly compareSymbol = signal<string>('');
  protected readonly compareOverlay = signal<OverlaySeriesConfig | null>(null);
  protected readonly displayOptions = signal<ChartDisplayOptions>({
    ...DEFAULT_CHART_DISPLAY_OPTIONS,
  });
  protected readonly alerts = this.alertStore.alerts;
  protected readonly debugTarget = signal<{ versionId: string; label: string } | null>(null);
  protected readonly replayActive = signal<boolean>(false);
  protected readonly replaySnapshot = signal<readonly ChartBar[]>([]);
  protected readonly replayIndex = signal<number>(0);
  protected readonly replayPlaying = signal<boolean>(false);
  protected readonly replaySpeed = signal<number>(1);
  private indicatorSeq = 0;
  private replayTimer: ReturnType<typeof setInterval> | null = null;
  private prevAlertPrice: number | null = null;
  private lastAlertSymbol = '';
  private lastReplayKey = '';
  private displayOptionsKey = '';
  private compareKey = '';
  private compareRequestSeq = 0;

  protected readonly chartMode = computed<ChartMode>(() =>
    this.runId().trim() ? 'backtest' : 'live',
  );

  protected readonly orderBookPie = computed(() => {
    const split = this.chartData.orderBook();
    if (!split) {
      return null;
    }
    const total = split.buyQty + split.sellQty;
    if (total <= 0) {
      return null;
    }
    const buyPct = Math.round((split.buyQty / total) * 100);
    const sellPct = 100 - buyPct;
    const buy = split.buyQty.toLocaleString('en-IN');
    const sell = split.sellQty.toLocaleString('en-IN');
    return {
      buyPct,
      sellPct,
      background: `conic-gradient(#26a69a 0 ${buyPct}%, #ef5350 ${buyPct}% 100%)`,
      label: `Buy quantity ${buy} (${buyPct}%) vs sell quantity ${sell} (${sellPct}%)`,
    };
  });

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

  protected readonly drawingStorageKey = computed<string>(
    () =>
      `ss_chart_drawings_v1::${this.chartId()}::${this.symbol().trim().toUpperCase()}::${this.timeframe()}`,
  );

  protected readonly replayMax = computed<number>(() => {
    if (this.replayActive()) {
      return Math.max(0, this.replaySnapshot().length - 1);
    }
    return Math.max(0, this.chartData.bars().length - 1);
  });

  protected readonly displayedBars = computed<readonly ChartBar[]>(() => {
    if (!this.replayActive()) {
      return this.chartData.bars();
    }
    const snapshot = this.replaySnapshot();
    const idx = Math.min(
      Math.max(0, this.replayIndex()),
      Math.max(0, snapshot.length - 1),
    );
    return snapshot.slice(0, idx + 1);
  });

  protected readonly displayedLiveUpdate = computed(() =>
    this.replayActive() ? null : this.chartData.liveUpdate(),
  );

  protected readonly latestBar = computed<ChartBar | null>(() => {
    const bars = this.displayedBars();
    return bars[bars.length - 1] ?? null;
  });

  protected readonly latestChangePct = computed<number | null>(() => {
    const bars = this.displayedBars();
    if (bars.length < 2) {
      return null;
    }
    const last = bars[bars.length - 1]!;
    const prev = bars[bars.length - 2]!;
    if (prev.close === 0) {
      return null;
    }
    return ((last.close - prev.close) / prev.close) * 100;
  });

  private readonly hasPrimaryBars = computed<boolean>(
    () => this.chartData.bars().length > 0,
  );

  protected readonly currentPrice = computed<number | null>(() => {
    const bars = this.chartData.bars();
    const last = bars[bars.length - 1];
    return last ? last.close : null;
  });

  protected readonly symbolAlerts = computed<readonly PriceAlert[]>(() => {
    const normalized = this.symbol().trim().toUpperCase();
    return this.alerts().filter((a) => a.symbol === normalized);
  });

  protected readonly alertButtonLabel = computed<string>(() => {
    const count = this.symbolAlerts().filter(
      (a) => a.triggeredAt === undefined,
    ).length;
    return count > 0 ? `Alerts (${count})` : 'Alert';
  });

  private readonly indicatorResult = computed(() =>
    computeBuiltinIndicators(this.displayedBars(), this.indicators()),
  );

  protected readonly renderedOverlays = computed<readonly OverlaySeriesConfig[]>(() => {
    const strategyOverlays = this.replayActive()
      ? []
      : this.applyAttachmentStyles(this.chartData.overlays());
    const compare =
      !this.replayActive() && this.compareOverlay()
        ? [this.compareOverlay()!]
        : [];
    return [
      ...strategyOverlays,
      ...compare,
      ...this.indicatorResult().overlays,
    ];
  });

  protected readonly renderedSubcharts = computed<readonly SubchartConfig[]>(() => {
    const strategySubcharts = this.replayActive()
      ? []
      : this.applyAttachmentStyles(this.chartData.subcharts());
    return [...strategySubcharts, ...this.indicatorResult().subcharts];
  });

  protected readonly indicatorButtonLabel = computed<string>(() => {
    const count = this.indicators().length;
    return count > 0 ? `Indicators (${count})` : 'Indicators';
  });

  protected readonly settingsIndicator = computed<BuiltinIndicatorInstance | null>(() => {
    const id = this.settingsIndicatorId();
    return id ? (this.indicators().find((ind) => ind.id === id) ?? null) : null;
  });

  protected indicatorInfo(id: string): ReturnType<
    typeof computeBuiltinIndicators
  >['byInstance'][string] | null {
    return this.indicatorResult().byInstance[id] ?? null;
  }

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
        const id = this.chartId();
        if (id !== this.displayOptionsKey) {
          this.displayOptionsKey = id;
          this.displayOptions.set(this.loadDisplayOptions(id));
        }
        if (id !== this.compareKey) {
          this.compareKey = id;
          this.compareSymbol.set(this.loadCompareSymbol(id));
        }
      },
      { allowSignalWrites: true },
    );

    effect(
      () => {
        const compare = this.compareSymbol().trim().toUpperCase();
        const symbol = this.symbol().trim().toUpperCase();
        const tf = this.timeframe();
        const ready = this.hasPrimaryBars();
        const seq = ++this.compareRequestSeq;
        if (!compare || compare === symbol || !ready) {
          this.compareOverlay.set(null);
          return;
        }
        this.chartData
          .loadCompareSeries(compare, tf)
          .pipe(takeUntilDestroyed(this.destroyRef))
          .subscribe((overlay) => {
            if (seq === this.compareRequestSeq) {
              this.compareOverlay.set(overlay);
            }
          });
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
        const key = `${this.symbol().trim().toUpperCase()}::${this.timeframe()}`;
        if (key !== this.lastReplayKey) {
          this.lastReplayKey = key;
          if (this.replayActive()) {
            this.exitReplay();
          }
        }
      },
      { allowSignalWrites: true },
    );

    effect(
      () => {
        if (!this.replayActive()) {
          return;
        }
        const live = this.chartData.bars();
        const snapshot = this.replaySnapshot();
        const firstSnap = snapshot[0];
        if (!firstSnap || live.length <= snapshot.length) {
          return;
        }
        // Older history loaded while replaying stays scrollable: prepend it
        // to the snapshot and keep the replay cursor on the same bar.
        const prefixLen = live.findIndex((bar) => bar.time === firstSnap.time);
        if (prefixLen <= 0) {
          return;
        }
        this.replaySnapshot.set([...live.slice(0, prefixLen), ...snapshot]);
        this.replayIndex.update((idx) => idx + prefixLen);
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

    effect(
      () => {
        const symbol = this.symbol().trim().toUpperCase();
        const price = this.currentPrice();
        const allAlerts = this.alerts();
        if (price === null) {
          this.prevAlertPrice = null;
          this.lastAlertSymbol = symbol;
          return;
        }
        if (this.lastAlertSymbol !== symbol || this.prevAlertPrice === null) {
          this.lastAlertSymbol = symbol;
          this.prevAlertPrice = price;
          return;
        }
        const previous = this.prevAlertPrice;
        this.prevAlertPrice = price;
        if (previous === price) {
          return;
        }
        if (allAlerts.length === 0) {
          return;
        }
        const triggered = this.alertStore.evaluate(symbol, previous, price);
        for (const alert of triggered) {
          this.ui.showToast({
            severity: 'success',
            code: 'price_alert',
            message: `${alert.symbol} alert: crossed ${alert.condition} ₹${alert.price.toFixed(2)}`,
          });
        }
      },
      { allowSignalWrites: true },
    );

    this.destroyRef.onDestroy(() => this.stopReplayTimer());
  }

  @HostListener('document:keydown.escape')
  protected onEscape(): void {
    this.debugTarget.set(null);
    this.settingsTargetId.set(null);
    this.indicatorPickerOpen.set(false);
    this.settingsIndicatorId.set(null);
    this.alertModalOpen.set(false);
    this.compareModalOpen.set(false);
    this.chartSettingsOpen.set(false);
    this.styleMenuOpen.set(false);
    this.enlarged.set(false);
  }

  protected onIndicatorAdded(typeId: string): void {
    const def = getIndicatorDefinition(typeId);
    if (!def) {
      return;
    }
    this.indicatorSeq += 1;
    const instance: BuiltinIndicatorInstance = {
      id: `ind-${def.id}-${Date.now().toString(36)}-${this.indicatorSeq}`,
      type: def.id,
      params: defaultIndicatorParams(def),
      visible: true,
    };
    this.indicatorsChange.emit([...this.indicators(), instance]);
    this.indicatorPickerOpen.set(false);
  }

  protected toggleIndicatorVisible(id: string): void {
    this.indicatorsChange.emit(
      this.indicators().map((ind) =>
        ind.id === id ? { ...ind, visible: ind.visible === false } : ind,
      ),
    );
  }

  protected toggleIndicatorSeries(id: string, key: string): void {
    this.indicatorsChange.emit(
      this.indicators().map((ind) => {
        if (ind.id !== id) {
          return ind;
        }
        const visible = ind.seriesStyles?.[key]?.visible !== false;
        return {
          ...ind,
          seriesStyles: {
            ...(ind.seriesStyles ?? {}),
            [key]: { ...(ind.seriesStyles?.[key] ?? {}), visible: !visible },
          },
        };
      }),
    );
  }

  protected openIndicatorSettings(id: string): void {
    this.settingsIndicatorId.set(id);
  }

  protected removeIndicator(id: string): void {
    this.indicatorsChange.emit(this.indicators().filter((ind) => ind.id !== id));
    if (this.settingsIndicatorId() === id) {
      this.settingsIndicatorId.set(null);
    }
  }

  protected onIndicatorSaved(updated: BuiltinIndicatorInstance): void {
    this.indicatorsChange.emit(
      this.indicators().map((ind) => (ind.id === updated.id ? updated : ind)),
    );
    this.settingsIndicatorId.set(null);
  }

  protected toggleEnlarge(): void {
    this.enlarged.update((v) => !v);
  }

  protected toggleReplay(): void {
    if (this.replayActive()) {
      this.exitReplay();
    } else {
      this.startReplay();
    }
  }

  private startReplay(): void {
    const bars = this.chartData.bars();
    if (bars.length === 0) {
      return;
    }
    this.stopReplayTimer();
    this.replayPlaying.set(false);
    this.replaySnapshot.set(bars.slice());
    this.replayIndex.set(Math.max(0, bars.length - 61));
    this.replayActive.set(true);
  }

  protected exitReplay(): void {
    this.stopReplayTimer();
    this.replayPlaying.set(false);
    this.replayActive.set(false);
  }

  protected toggleReplayPlay(): void {
    if (this.replayPlaying()) {
      this.pauseReplay();
      return;
    }
    if (this.replayIndex() >= this.replayMax()) {
      return;
    }
    this.replayPlaying.set(true);
    this.scheduleReplayTimer();
  }

  private pauseReplay(): void {
    this.replayPlaying.set(false);
    this.stopReplayTimer();
  }

  protected stepReplay(delta: number): void {
    const next = Math.min(
      this.replayMax(),
      Math.max(0, this.replayIndex() + delta),
    );
    this.replayIndex.set(next);
    if (next >= this.replayMax()) {
      this.pauseReplay();
    }
  }

  protected onReplaySlider(ev: Event): void {
    const value = Number((ev.target as HTMLInputElement).value);
    if (!Number.isFinite(value)) {
      return;
    }
    this.pauseReplay();
    this.replayIndex.set(
      Math.min(this.replayMax(), Math.max(0, Math.round(value))),
    );
  }

  protected setReplaySpeed(ev: number | string): void {
    const speed = Number(ev);
    if (!Number.isFinite(speed) || speed <= 0) {
      return;
    }
    this.replaySpeed.set(speed);
    if (this.replayPlaying()) {
      this.scheduleReplayTimer();
    }
  }

  private scheduleReplayTimer(): void {
    this.stopReplayTimer();
    const interval = Math.max(50, Math.round(600 / Math.max(1, this.replaySpeed())));
    this.replayTimer = setInterval(() => {
      const next = Math.min(this.replayMax(), this.replayIndex() + 1);
      this.replayIndex.set(next);
      if (next >= this.replayMax()) {
        this.pauseReplay();
      }
    }, interval);
  }

  private stopReplayTimer(): void {
    if (this.replayTimer !== null) {
      clearInterval(this.replayTimer);
      this.replayTimer = null;
    }
  }

  protected onCreateAlert(event: { condition: PriceAlertCondition; price: number }): void {
    this.alertStore.add(this.symbol(), event.condition, event.price);
    this.prevAlertPrice = this.currentPrice();
  }

  protected onRemoveAlert(id: string): void {
    this.alertStore.remove(id);
  }

  protected onCompareSelected(symbol: string): void {
    const cleaned = symbol.trim().toUpperCase();
    this.compareSymbol.set(cleaned);
    this.compareOverlay.set(null);
    try {
      const key = `ss_chart_compare_v1::${this.chartId()}`;
      if (cleaned) {
        localStorage.setItem(key, cleaned);
      } else {
        localStorage.removeItem(key);
      }
    } catch {
      // Ignore restricted storage.
    }
    this.compareModalOpen.set(false);
  }

  protected clearCompare(): void {
    this.onCompareSelected('');
  }

  protected onChartSettingsSaved(options: ChartDisplayOptions): void {
    this.displayOptions.set(options);
    try {
      localStorage.setItem(
        `ss_chart_display_v1::${this.chartId()}`,
        JSON.stringify(options),
      );
    } catch {
      // Ignore restricted storage.
    }
    this.chartSettingsOpen.set(false);
  }

  private loadDisplayOptions(chartIdValue: string): ChartDisplayOptions {
    try {
      const raw = localStorage.getItem(`ss_chart_display_v1::${chartIdValue}`);
      if (!raw) {
        return { ...DEFAULT_CHART_DISPLAY_OPTIONS };
      }
      const parsed = JSON.parse(raw) as Partial<ChartDisplayOptions>;
      return {
        gridVisible:
          typeof parsed.gridVisible === 'boolean'
            ? parsed.gridVisible
            : DEFAULT_CHART_DISPLAY_OPTIONS.gridVisible,
        volumeVisible:
          typeof parsed.volumeVisible === 'boolean'
            ? parsed.volumeVisible
            : DEFAULT_CHART_DISPLAY_OPTIONS.volumeVisible,
        upColor:
          typeof parsed.upColor === 'string'
            ? parsed.upColor
            : DEFAULT_CHART_DISPLAY_OPTIONS.upColor,
        downColor:
          typeof parsed.downColor === 'string'
            ? parsed.downColor
            : DEFAULT_CHART_DISPLAY_OPTIONS.downColor,
      };
    } catch {
      return { ...DEFAULT_CHART_DISPLAY_OPTIONS };
    }
  }

  private loadCompareSymbol(chartIdValue: string): string {
    try {
      return (
        localStorage
          .getItem(`ss_chart_compare_v1::${chartIdValue}`)
          ?.trim()
          .toUpperCase() ?? ''
      );
    } catch {
      return '';
    }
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

  protected chipsFor(att: StrategyAttachment): ReadonlyArray<{
    name: string;
    color: string;
    visible: boolean;
  }> {
    const raw = [...this.overlaysFor(att), ...this.subchartsFor(att)];
    return raw.map((s) => ({
      name: s.name,
      color: att.seriesStyles[s.name]?.color ?? s.color,
      visible: att.seriesStyles[s.name]?.visible !== false,
    }));
  }

  protected toggleStrategySeries(att: StrategyAttachment, name: string): void {
    const visible = att.seriesStyles[name]?.visible !== false;
    this.updateStrategySettings.emit({
      attachmentId: att.id,
      patch: {
        seriesStyles: {
          ...att.seriesStyles,
          [name]: { ...att.seriesStyles[name], visible: !visible },
        },
        visibleTimeframes: att.visibleTimeframes,
        paramOverrides: att.paramOverrides,
      },
    });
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
