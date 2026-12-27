import { HttpClient, HttpErrorResponse, HttpContext } from '@angular/common/http';
import {
  ChangeDetectionStrategy,
  Component,
  DestroyRef,
  ElementRef,
  ViewChild,
  computed,
  inject,
  signal,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { FormsModule } from '@angular/forms';
import { ActivatedRoute, RouterLink } from '@angular/router';
import { catchError, of } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { CreateStrategyResponse } from '../../core/api/generated/models/create-strategy-response';
import { CreateVersionResponse } from '../../core/api/generated/models/create-version-response';
import { Strategy } from '../../core/api/generated/models/strategy';
import { StockStore } from '../../core/state/stock.store';
import { RunBacktestPanelComponent } from '../strategy-studio/run-backtest-panel.component';
import { StrategyVersion } from '../../core/api/generated/models/strategy-version';
import {
  COMPOSITE_PLACEHOLDER_CODE,
  ComposerComponent,
  ComposerParamValue,
  ComposerLayout,
  ComposerSpec,
  MAX_COMPOSER_COMPONENTS,
  RuleMap,
  RulePreset,
  SignalValue,
  allPermutations,
  buildCompositeSpec,
  buildRuleMap,
  detectPreset,
  isSignalValue,
  parseCompositeSpec,
  ruleKey,
  editableVersionParams,
  ruleMapFromRules,
  signalLabel,
} from './composer-logic';

interface SavedStrategyOption {
  id: string;
  name: string;
  description?: string;
  current_version: number;
  latest_version_id?: string;
}

interface StrategyNode {
  id: string;
  x: number;
  y: number;
  strategyId: string;
  versionId: string;
  name: string;
  versionNumber: number;
  params: Record<string, ComposerParamValue>;
  paramsLoaded: boolean;
}

interface CanvasEdge {
  id: string;
  fromNodeId: string;
}

interface NodeDragState {
  kind: 'node' | 'combine';
  nodeId?: string;
  startX: number;
  startY: number;
  origX: number;
  origY: number;
}

const NODE_W = 220;
const NODE_H = 74;
const COMBINE_PORT_TOP = 58;
const COMBINE_PORT_SPACING = 28;
const COMBINE_HIT_WIDTH = 320;
const COMBINE_HIT_HEIGHT = 260;

@Component({
  selector: 'app-strategy-composer',
  standalone: true,
  imports: [FormsModule, RouterLink, RunBacktestPanelComponent],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="composer-layout">
      <header class="page-card composer-header">
        <div>
          <h1>Strategy Builder</h1>
          <p class="muted">
            Drag saved strategies onto the canvas, wire them into the combiner, and
            choose what every combination of BUY / HOLD / SELL should emit.
          </p>
        </div>
        <div class="composer-actions">
          <a class="btn-secondary" routerLink="/strategies">Strategies</a>
          <a class="btn-secondary" routerLink="/backtests">Backtests</a>
        </div>
      </header>

      <div class="composer-body">
        <aside class="page-card palette" aria-label="Strategy palette">
          <h3>Strategy Nodes</h3>
          <p class="muted palette-hint">Drag onto the canvas or click +</p>
          @for (s of paletteStrategies(); track s.id) {
            <div
              class="palette-item"
              draggable="true"
              (dragstart)="onPaletteDragStart($event, s)"
              (dragend)="onPaletteDragEnd()"
              [attr.data-testid]="'palette-' + s.id"
            >
              <div class="palette-meta">
                <strong>{{ s.name }}</strong>
                <span class="pill">v{{ s.current_version }}</span>
              </div>
              <button
                type="button"
                class="btn-secondary palette-add"
                (click)="addStrategyNode(s)"
                [attr.data-testid]="'add-strategy-' + s.id"
                [attr.aria-label]="'Add ' + s.name + ' to canvas'"
              >
                +
              </button>
            </div>
          }
          @if (paletteStrategies().length === 0) {
            <p class="muted">
              No saved strategies yet.
              <a routerLink="/strategies/new">Create one</a> first.
            </p>
          }
        </aside>

        <div class="canvas-wrap page-card">
          <div
            #canvas
            class="canvas"
            (dragover)="onCanvasDragOver($event)"
            (drop)="onCanvasDrop($event)"
            data-testid="composer-canvas"
          >
            <svg class="wire-layer" aria-hidden="true">
              @for (edge of edges(); track edge.id; let idx = $index) {
                <path
                  [attr.d]="edgePath(edge, idx)"
                  class="wire"
                  [attr.data-testid]="'wire-' + edge.id"
                />
              }
              @if (connecting(); as p) {
                <path [attr.d]="tempPath(p)" class="wire wire-temp" />
              }
            </svg>

            @for (node of strategyNodes(); track node.id) {
              <div
                class="node strategy-node"
                [style.left.px]="node.x"
                [style.top.px]="node.y"
                [attr.data-testid]="'strategy-node-' + node.id"
              >
                <div
                  class="node-header"
                  (pointerdown)="startNodeDrag($event, node.id)"
                >
                  <span class="node-title">{{ node.name }}</span>
                  <span class="pill">v{{ node.versionNumber }}</span>
                  <button
                    type="button"
                    class="node-close"
                    (pointerdown)="$event.stopPropagation()"
                    (click)="removeNode(node.id)"
                    [attr.aria-label]="'Remove ' + node.name"
                  >
                    ×
                  </button>
                </div>
                <div class="node-body">
                  <span class="node-kind">Strategy</span>
                  <button
                    type="button"
                    class="btn-secondary connect-btn"
                    [disabled]="
                      isConnected(node.id) ||
                      connectedNodes().length >= maxComponents
                    "
                    (pointerdown)="$event.stopPropagation()"
                    (click)="connectToCombine(node.id)"
                    [attr.data-testid]="'connect-' + node.id"
                  >
                    {{ isConnected(node.id) ? 'Connected' : 'Connect' }}
                  </button>
                </div>
                <button
                  type="button"
                  class="port output-port"
                  (pointerdown)="startConnect($event, node.id)"
                  [attr.data-testid]="'output-port-' + node.id"
                  [attr.aria-label]="'Drag to connect ' + node.name"
                ></button>
              </div>
            }

            <div
              class="node combine-node"
              data-combine-node
              [style.left.px]="combinePos().x"
              [style.top.px]="combinePos().y"
              data-testid="combine-node"
            >
              <div
                class="node-header combine-header"
                (pointerdown)="startNodeDrag($event, 'combine')"
              >
                <span class="node-title">Combined Strategy</span>
                <span class="pill">{{ connectedNodes().length }}/{{ maxComponents }}</span>
              </div>
              <div class="combine-inputs">
                @for (node of connectedNodes(); track node.id; let idx = $index) {
                  <div class="combine-input-row">
                    <span class="input-port"></span>
                    <span class="combine-input-index">{{ idx + 1 }}</span>
                    <span class="combine-input-name">{{ node.name }}</span>
                    <button
                      type="button"
                      class="link-btn"
                      (click)="disconnect(node.id)"
                      [attr.aria-label]="'Disconnect ' + node.name"
                      [attr.data-testid]="'disconnect-' + node.id"
                    >
                      ×
                    </button>
                  </div>
                }
                @if (connectedNodes().length === 0) {
                  <p class="hint-text combine-hint">
                    Drag a strategy's output port onto this node, or click Connect.
                  </p>
                }
              </div>
            </div>
          </div>
        </div>

        <aside class="config-column">
          <section class="page-card rules-panel">
            <h3>Combination Rules</h3>
            @if (connectedNodes().length === 0) {
              <p class="muted">
                Connect strategies to define how their BUY / HOLD / SELL states
                combine.
              </p>
            } @else {
              <label class="field preset-row">
                <span class="field-label">Preset</span>
                <select
                  class="select-input"
                  data-testid="rule-preset-select"
                  [value]="preset()"
                  (change)="onPresetChange($event)"
                >
                  <option value="and">All agree (AND)</option>
                  <option value="or">Any signal (OR)</option>
                  <option value="majority">Majority</option>
                  <option value="custom">Custom</option>
                </select>
              </label>
              <p class="hint-text">Output state for each input permutation:</p>
              <ol class="rule-legend" data-testid="rule-legend">
                @for (node of connectedNodes(); track node.id; let i = $index) {
                  <li>{{ i + 1 }}. {{ node.name }}</li>
                }
              </ol>
              <div class="rule-table" data-testid="rule-table">
                @for (perm of permutations(); track ruleKey(perm)) {
                  <div
                    class="rule-row"
                    [attr.data-testid]="'rule-row-' + ruleKey(perm)"
                  >
                    <span class="rule-inputs">
                      @for (val of perm; track $index) {
                        <span
                          class="sig-badge"
                          [attr.data-signal]="signalLabel(val)"
                          [attr.title]="inputName($index)"
                        >
                          {{ signalLabel(val) }}
                        </span>
                      }
                    </span>
                    <span class="rule-arrow" aria-hidden="true">→</span>
                    <select
                      class="rule-select"
                      [value]="ruleValue(perm)"
                      (change)="onRuleSelectChange(perm, $event)"
                      [attr.data-testid]="'rule-select-' + ruleKey(perm)"
                    >
                      <option value="1">BUY</option>
                      <option value="0">HOLD</option>
                      <option value="-1">SELL</option>
                    </select>
                  </div>
                }
              </div>
            }
          </section>

          @if (connectedNodes().length > 0) {
            <section class="page-card component-params-panel">
              <h3>Strategy Parameters</h3>
              @for (node of connectedNodes(); track node.id; let i = $index) {
                <div
                  class="component-params"
                  [attr.data-testid]="'component-params-' + node.id"
                >
                  <div class="component-params-title">{{ i + 1 }}. {{ node.name }}</div>
                  @if (!node.paramsLoaded) {
                    <p class="muted">Loading parameters...</p>
                  } @else if (nodeParamKeys(node).length === 0) {
                    <p class="muted">No editable parameters.</p>
                  } @else {
                    @for (key of nodeParamKeys(node); track key) {
                      <label class="field param-field">
                        <span class="field-label">{{ key }}</span>
                        @if (paramKind(node.params[key]) === 'boolean') {
                          <select
                            class="select-input"
                            [ngModel]="node.params[key]"
                            (ngModelChange)="updateNodeParam(node.id, key, $event === true || $event === 'true')"
                            [attr.data-testid]="'component-param-' + node.id + '-' + key"
                          >
                            <option [ngValue]="true">true</option>
                            <option [ngValue]="false">false</option>
                          </select>
                        } @else if (paramKind(node.params[key]) === 'number') {
                          <input
                            type="number"
                            class="text-input"
                            [ngModel]="node.params[key]"
                            (ngModelChange)="updateNodeParam(node.id, key, +$event)"
                            [attr.data-testid]="'component-param-' + node.id + '-' + key"
                          />
                        } @else {
                          <input
                            type="text"
                            class="text-input"
                            [ngModel]="node.params[key]"
                            (ngModelChange)="updateNodeParam(node.id, key, $event)"
                            [attr.data-testid]="'component-param-' + node.id + '-' + key"
                          />
                        }
                      </label>
                    }
                  }
                </div>
              }
            </section>
          }

          <section class="page-card save-panel">
            <h3>Save as Strategy</h3>
            <label class="field">
              <span class="field-label">Strategy Name</span>
              <input
                class="text-input"
                type="text"
                [ngModel]="name()"
                (ngModelChange)="name.set($event)"
                placeholder="e.g. EMA + RSI Agreement"
                data-testid="composer-name-input"
              />
            </label>
            <label class="field">
              <span class="field-label">Description</span>
              <input
                class="text-input"
                type="text"
                [ngModel]="description()"
                (ngModelChange)="description.set($event)"
                placeholder="Short description"
                data-testid="composer-description-input"
              />
            </label>
            <p class="hint-text">
              {{ connectedNodes().length }} of {{ maxComponents }} inputs connected —
              at least 2 required.
            </p>
            <button
              type="button"
              class="btn-primary"
              [disabled]="!canSave()"
              (click)="save()"
              data-testid="composer-save-btn"
            >
              {{
                saving()
                  ? 'Saving...'
                  : savedStrategyId()
                    ? 'Save New Version'
                    : 'Save as New Strategy'
              }}
            </button>
            @if (statusBanner(); as banner) {
              <div
                class="status-banner"
                [attr.data-kind]="banner.kind"
                role="status"
                data-testid="composer-status-banner"
              >
                {{ banner.message }}
              </div>
            }
          </section>

          @if (savedVersionId()) {
            <app-run-backtest-panel
              [strategyVersionId]="savedVersionId()"
              [params]="{}"
            />
            <div class="composer-links">
              <a
                class="btn-secondary"
                [routerLink]="['/strategies', savedStrategyId()]"
                data-testid="composer-open-studio-link"
              >
                Open in Strategy Studio
              </a>
              <a
                class="btn-secondary"
                routerLink="/chart"
                [queryParams]="{ strategy: savedStrategyId(), symbol: stockStore.symbol() }"
              >
                View on Chart
              </a>
            </div>
          }
        </aside>
      </div>
    </section>
  `,
})
export class StrategyComposerComponent {
  private readonly http = inject(HttpClient);
  private readonly route = inject(ActivatedRoute);
  private readonly destroyRef = inject(DestroyRef);
  protected readonly stockStore = inject(StockStore);

  @ViewChild('canvas') private canvasRef?: ElementRef<HTMLDivElement>;

  protected readonly maxComponents = MAX_COMPOSER_COMPONENTS;
  protected readonly signalLabel = signalLabel;
  protected readonly ruleKey = ruleKey;

  protected readonly strategies = signal<readonly SavedStrategyOption[]>([]);
  protected readonly strategyNodes = signal<readonly StrategyNode[]>([]);
  protected readonly combinePos = signal({ x: 660, y: 150 });
  protected readonly edges = signal<readonly CanvasEdge[]>([]);
  protected readonly rules = signal<RuleMap>({});
  protected readonly preset = signal<RulePreset>('and');
  protected readonly connecting = signal<{
    fromNodeId: string;
    x: number;
    y: number;
  } | null>(null);

  protected readonly name = signal('');
  protected readonly description = signal('');
  protected readonly saving = signal(false);
  protected readonly statusBanner = signal<{ kind: string; message: string } | null>(
    null,
  );
  protected readonly savedStrategyId = signal<string | null>(null);
  protected readonly savedVersionId = signal<string | null>(null);
  protected readonly currentVersion = signal<number | null>(null);

  protected readonly paletteStrategies = computed(() =>
    this.strategies().filter((s) => !!s.latest_version_id),
  );

  protected readonly connectedNodes = computed(() => {
    const byId = new Map(this.strategyNodes().map((node) => [node.id, node]));
    return this.edges()
      .map((edge) => byId.get(edge.fromNodeId))
      .filter((node): node is StrategyNode => node !== undefined);
  });

  protected readonly permutations = computed(() =>
    allPermutations(this.connectedNodes().length),
  );

  protected readonly canSave = computed(
    () =>
      !this.saving() &&
      this.name().trim().length > 0 &&
      this.connectedNodes().length >= 2 &&
      this.connectedNodes().length <= MAX_COMPOSER_COMPONENTS,
  );

  private nodeCounter = 0;
  private edgeCounter = 0;
  private draggingStrategyId: string | null = null;
  private dragState: NodeDragState | null = null;
  private connectNodeId: string | null = null;
  private readonly onWindowMove = (event: PointerEvent) =>
    this.handlePointerMove(event);
  private readonly onWindowUp = (event: PointerEvent) =>
    this.handlePointerUp(event);

  constructor() {
    this.loadStrategies();
    this.route.paramMap
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe((params) => {
        const id = params.get('id');
        if (id && id !== 'new') {
          this.loadExistingStrategy(id);
        }
      });
    this.destroyRef.onDestroy(() => this.removeWindowListeners());
  }

  protected addStrategyNode(
    strategy: SavedStrategyOption,
    x?: number,
    y?: number,
  ): StrategyNode | null {
    if (!strategy.latest_version_id) return null;
    this.nodeCounter += 1;
    const id = `node-${this.nodeCounter}`;
    const count = this.strategyNodes().length;
    const node: StrategyNode = {
      id,
      x: this.clampX(x ?? 50 + (count % 2) * 260),
      y: this.clampY(y ?? 50 + Math.floor(count / 2) * 110),
      strategyId: strategy.id,
      versionId: strategy.latest_version_id,
      name: strategy.name,
      versionNumber: strategy.current_version,
      params: {},
      paramsLoaded: false,
    };
    this.strategyNodes.set([...this.strategyNodes(), node]);
    return node;
  }

  protected removeNode(nodeId: string): void {
    this.edges.set(this.edges().filter((e) => e.fromNodeId !== nodeId));
    this.strategyNodes.set(
      this.strategyNodes().filter((node) => node.id !== nodeId),
    );
    this.rebuildRules();
  }

  protected isConnected(nodeId: string): boolean {
    return this.edges().some((edge) => edge.fromNodeId === nodeId);
  }

  protected connectToCombine(nodeId: string): void {
    if (this.isConnected(nodeId)) return;
    if (!this.strategyNodes().some((node) => node.id === nodeId)) return;
    if (this.edges().length >= MAX_COMPOSER_COMPONENTS) {
      this.statusBanner.set({
        kind: 'error',
        message: `A combiner accepts at most ${MAX_COMPOSER_COMPONENTS} strategies. Save this one and drag it in as a component to chain more.`,
      });
      return;
    }
    this.edgeCounter += 1;
    this.edges.set([
      ...this.edges(),
      { id: `edge-${this.edgeCounter}`, fromNodeId: nodeId },
    ]);
    this.rebuildRules();
    this.loadNodeParams(nodeId);
  }

  protected disconnect(nodeId: string): void {
    this.edges.set(this.edges().filter((edge) => edge.fromNodeId !== nodeId));
    this.rebuildRules();
  }

  protected ruleValue(perm: readonly SignalValue[]): SignalValue {
    return this.rules()[ruleKey(perm)] ?? 0;
  }

  protected onRuleSelectChange(
    perm: readonly SignalValue[],
    event: Event,
  ): void {
    const raw = Number((event.target as HTMLSelectElement).value);
    if (!isSignalValue(raw)) return;
    this.rules.set({ ...this.rules(), [ruleKey(perm)]: raw });
    this.preset.set('custom');
  }

  protected onPresetChange(event: Event): void {
    const value = (event.target as HTMLSelectElement).value as RulePreset;
    if (value === 'custom') {
      this.preset.set('custom');
      return;
    }
    if (!['and', 'or', 'majority'].includes(value)) return;
    this.preset.set(value);
    this.rules.set(buildRuleMap(this.connectedNodes().length, value, {}));
  }

  protected inputName(index: number): string {
    return this.connectedNodes()[index]?.name ?? `Strategy ${index + 1}`;
  }

  protected nodeParamKeys(node: StrategyNode): string[] {
    return Object.keys(node.params);
  }

  protected paramKind(
    value: ComposerParamValue | undefined,
  ): 'number' | 'string' | 'boolean' {
    if (typeof value === 'number') return 'number';
    if (typeof value === 'boolean') return 'boolean';
    return 'string';
  }

  protected updateNodeParam(
    nodeId: string,
    key: string,
    value: ComposerParamValue,
  ): void {
    if (typeof value === 'number' && !Number.isFinite(value)) return;
    this.strategyNodes.update((nodes) =>
      nodes.map((node) =>
        node.id === nodeId
          ? { ...node, params: { ...node.params, [key]: value } }
          : node,
      ),
    );
  }

  private loadNodeParams(nodeId: string): void {
    const node = this.strategyNodes().find((n) => n.id === nodeId);
    if (!node || node.paramsLoaded) return;
    this.http
      .get<StrategyVersion>(
        `/api/v1/strategy-versions/${encodeURIComponent(node.versionId)}`,
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .pipe(catchError(() => of(null)))
      .subscribe((version) => {
        const defaults = editableVersionParams(version?.parameters);
        this.strategyNodes.update((nodes) =>
          nodes.map((n) =>
            n.id === nodeId
              ? {
                  ...n,
                  params: { ...defaults, ...n.params },
                  paramsLoaded: true,
                }
              : n,
          ),
        );
      });
  }

  protected edgePath(edge: CanvasEdge, index: number): string {
    const node = this.strategyNodes().find((n) => n.id === edge.fromNodeId);
    if (!node) return '';
    const x1 = node.x + NODE_W;
    const y1 = node.y + NODE_H / 2;
    const x2 = this.combinePos().x;
    const y2 =
      this.combinePos().y + COMBINE_PORT_TOP + index * COMBINE_PORT_SPACING;
    const dx = Math.max(40, Math.abs(x2 - x1) / 2);
    return `M ${x1} ${y1} C ${x1 + dx} ${y1}, ${x2 - dx} ${y2}, ${x2} ${y2}`;
  }

  protected tempPath(point: {
    fromNodeId: string;
    x: number;
    y: number;
  }): string {
    const node = this.strategyNodes().find((n) => n.id === point.fromNodeId);
    const x1 = (node?.x ?? point.x) + NODE_W;
    const y1 = (node?.y ?? point.y) + NODE_H / 2;
    const dx = Math.max(40, Math.abs(point.x - x1) / 2);
    return `M ${x1} ${y1} C ${x1 + dx} ${y1}, ${point.x - dx} ${point.y}, ${point.x} ${point.y}`;
  }

  protected onPaletteDragStart(event: DragEvent, strategy: SavedStrategyOption): void {
    this.draggingStrategyId = strategy.id;
    if (event.dataTransfer) {
      event.dataTransfer.effectAllowed = 'copy';
      event.dataTransfer.setData('application/x-ss-strategy', strategy.id);
      event.dataTransfer.setData('text/plain', strategy.id);
    }
  }

  protected onPaletteDragEnd(): void {
    this.draggingStrategyId = null;
  }

  protected onCanvasDragOver(event: DragEvent): void {
    event.preventDefault();
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'copy';
  }

  protected onCanvasDrop(event: DragEvent): void {
    event.preventDefault();
    const strategyId =
      event.dataTransfer?.getData('application/x-ss-strategy') ||
      event.dataTransfer?.getData('text/plain') ||
      this.draggingStrategyId ||
      '';
    this.draggingStrategyId = null;
    if (!strategyId) return;
    const strategy = this.strategies().find((s) => s.id === strategyId);
    if (!strategy) return;
    const point = this.canvasPoint(event.clientX, event.clientY);
    this.addStrategyNode(strategy, point.x - NODE_W / 2, point.y - NODE_H / 2);
  }

  protected startNodeDrag(event: PointerEvent, nodeId: string): void {
    if ((event.target as Element | null)?.closest('button')) return;
    event.preventDefault();
    if (nodeId === 'combine') {
      this.dragState = {
        kind: 'combine',
        startX: event.clientX,
        startY: event.clientY,
        origX: this.combinePos().x,
        origY: this.combinePos().y,
      };
    } else {
      const node = this.strategyNodes().find((n) => n.id === nodeId);
      if (!node) return;
      this.dragState = {
        kind: 'node',
        nodeId,
        startX: event.clientX,
        startY: event.clientY,
        origX: node.x,
        origY: node.y,
      };
    }
    this.addWindowListeners();
  }

  protected startConnect(event: PointerEvent, nodeId: string): void {
    event.preventDefault();
    event.stopPropagation();
    this.connectNodeId = nodeId;
    const point = this.canvasPoint(event.clientX, event.clientY);
    this.connecting.set({ fromNodeId: nodeId, x: point.x, y: point.y });
    this.addWindowListeners();
  }

  protected save(): void {
    if (!this.canSave()) return;
    let spec;
    try {
      spec = this.buildSpec();
    } catch (err) {
      this.statusBanner.set({
        kind: 'error',
        message: err instanceof Error ? err.message : 'Invalid composite strategy.',
      });
      return;
    }
    const parameters = { composite_spec: JSON.stringify(spec) };
    this.saving.set(true);
    this.statusBanner.set(null);

    const strategyId = this.savedStrategyId();
    const request$ = strategyId
      ? this.http.post<CreateVersionResponse>(
          `/api/v1/strategies/${encodeURIComponent(strategyId)}/versions`,
          {
            python_code: COMPOSITE_PLACEHOLDER_CODE,
            parameters,
            ...(this.currentVersion() !== null
              ? { expected_current_version: this.currentVersion() }
              : {}),
          },
          { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
        )
      : this.http.post<CreateStrategyResponse>(
          '/api/v1/strategies',
          {
            name: this.name().trim(),
            description: this.description().trim(),
            python_code: COMPOSITE_PLACEHOLDER_CODE,
            parameters,
          },
          { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
        );

    request$.subscribe({
      next: (res) => {
        this.saving.set(false);
        this.savedStrategyId.set(res.strategy_id);
        this.savedVersionId.set(res.version_id);
        this.currentVersion.set(res.version_number);
        this.loadStrategies();
        this.statusBanner.set({
          kind: 'saved',
          message: `Saved composite strategy v${res.version_number}. Ready to backtest.`,
        });
      },
      error: (err: unknown) => {
        this.saving.set(false);
        const message = this.errorMessage(err);
        this.statusBanner.set({ kind: 'error', message });
      },
    });
  }

  private buildSpec() {
    const components: ComposerComponent[] = this.connectedNodes().map((node) => ({
      version_id: node.versionId,
      name: node.name,
      version_number: node.versionNumber,
      ...(Object.keys(node.params).length > 0 ? { params: { ...node.params } } : {}),
    }));
    const layout: ComposerLayout = {
      strategy_nodes: this.connectedNodes().map((node, index) => ({
        index,
        x: node.x,
        y: node.y,
      })),
      combine: this.combinePos(),
    };
    return buildCompositeSpec(components, this.rules(), layout);
  }

  private rebuildRules(): void {
    const count = this.connectedNodes().length;
    if (count === 0) {
      this.rules.set({});
      this.preset.set('and');
      return;
    }
    const current = this.preset();
    const base: RulePreset = current === 'custom' ? 'and' : current;
    this.preset.set(base);
    this.rules.set(buildRuleMap(count, base, {}));
  }

  private loadStrategies(): void {
    this.http
      .get<{ strategies?: SavedStrategyOption[] }>('/api/v1/strategies', {
        context: new HttpContext().set(SKIP_ERROR_TOAST, true),
      })
      .pipe(catchError(() => of({ strategies: [] })))
      .subscribe((res) => this.strategies.set(res.strategies ?? []));
  }

  private loadExistingStrategy(id: string): void {
    this.http
      .get<Strategy>(
        `/api/v1/strategies/${encodeURIComponent(id)}?include_versions=true`,
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .subscribe({
        next: (strat) => {
          const versions = strat.versions ?? [];
          const version =
            versions.find((v) => v.version_number === strat.current_version) ??
            versions.reduce<typeof versions[number] | undefined>(
              (best, v) =>
                !best || v.version_number > best.version_number ? v : best,
              undefined,
            );
          const rawSpec = version?.parameters?.['composite_spec'];
          const spec = parseCompositeSpec(rawSpec);
          if (!version || !spec) {
            this.statusBanner.set({
              kind: 'error',
              message:
                'This strategy was not built in the visual builder, so it has no composite graph to edit.',
            });
            return;
          }
          this.applyLoadedSpec(strat, version, spec);
        },
        error: () => {
          this.statusBanner.set({
            kind: 'error',
            message: 'Failed to load strategy.',
          });
        },
      });
  }

  private applyLoadedSpec(
    strat: Strategy,
    version: StrategyVersion,
    spec: ComposerSpec,
  ): void {
    this.savedStrategyId.set(strat.id);
    this.savedVersionId.set(version.id);
    this.currentVersion.set(version.version_number);
    this.name.set(strat.name);
    this.description.set(strat.description);

    const nodes: StrategyNode[] = spec.components.map((component, index) => {
      const saved = spec.layout?.strategy_nodes?.find((n) => n.index === index);
      return {
        id: `node-${index + 1}`,
        x: saved?.x ?? 50 + (index % 2) * 260,
        y: saved?.y ?? 50 + Math.floor(index / 2) * 110,
        strategyId: '',
        versionId: component.version_id,
        name: component.name || `Strategy ${index + 1}`,
        versionNumber: component.version_number ?? 1,
        params: { ...(component.params ?? {}) },
        paramsLoaded: false,
      };
    });
    this.nodeCounter = nodes.length;
    this.strategyNodes.set(nodes);
    for (const node of nodes) {
      this.loadNodeParams(node.id);
    }
    if (spec.layout?.combine) {
      this.combinePos.set({
        x: spec.layout.combine.x,
        y: spec.layout.combine.y,
      });
    }
    this.edges.set(
      nodes.map((node, index) => ({
        id: `edge-${index + 1}`,
        fromNodeId: node.id,
      })),
    );
    this.edgeCounter = nodes.length;
    const map = ruleMapFromRules(spec.rules);
    this.rules.set(map);
    this.preset.set(detectPreset(nodes.length, map));
  }

  private handlePointerMove(event: PointerEvent): void {
    if (this.dragState) {
      const dx = event.clientX - this.dragState.startX;
      const dy = event.clientY - this.dragState.startY;
      if (this.dragState.kind === 'combine') {
        this.combinePos.set({
          x: Math.max(0, this.dragState.origX + dx),
          y: Math.max(0, this.dragState.origY + dy),
        });
      } else if (this.dragState.nodeId) {
        const nodeId = this.dragState.nodeId;
        const x = Math.max(0, this.dragState.origX + dx);
        const y = Math.max(0, this.dragState.origY + dy);
        this.strategyNodes.set(
          this.strategyNodes().map((node) =>
            node.id === nodeId ? { ...node, x, y } : node,
          ),
        );
      }
      return;
    }
    if (this.connectNodeId) {
      const point = this.canvasPoint(event.clientX, event.clientY);
      this.connecting.set({
        fromNodeId: this.connectNodeId,
        x: point.x,
        y: point.y,
      });
    }
  }

  private handlePointerUp(event: PointerEvent): void {
    if (this.connectNodeId) {
      if (this.isOverCombine(event.clientX, event.clientY)) {
        this.connectToCombine(this.connectNodeId);
      }
      this.connectNodeId = null;
      this.connecting.set(null);
    }
    this.dragState = null;
    this.removeWindowListeners();
  }

  private isOverCombine(clientX: number, clientY: number): boolean {
    const canvas = this.canvasRef?.nativeElement;
    if (!canvas) return false;
    const el = canvas.querySelector<HTMLElement>('[data-combine-node]');
    if (el) {
      const rect = el.getBoundingClientRect();
      if (rect.width > 0 && rect.height > 0) {
        return (
          clientX >= rect.left &&
          clientX <= rect.right &&
          clientY >= rect.top &&
          clientY <= rect.bottom
        );
      }
    }
    const canvasRect = canvas.getBoundingClientRect();
    const x = clientX - canvasRect.left;
    const y = clientY - canvasRect.top;
    const pos = this.combinePos();
    return (
      x >= pos.x &&
      x <= pos.x + COMBINE_HIT_WIDTH &&
      y >= pos.y &&
      y <= pos.y + COMBINE_HIT_HEIGHT
    );
  }

  private canvasPoint(clientX: number, clientY: number): { x: number; y: number } {
    const canvas = this.canvasRef?.nativeElement;
    if (!canvas) return { x: 0, y: 0 };
    const rect = canvas.getBoundingClientRect();
    return { x: clientX - rect.left, y: clientY - rect.top };
  }

  private clampX(x: number): number {
    const width = this.canvasRef?.nativeElement.clientWidth ?? 700;
    return Math.max(0, Math.min(x, Math.max(0, width - NODE_W - 30)));
  }

  private clampY(y: number): number {
    return Math.max(0, Math.min(y, 560 - NODE_H - 20));
  }

  private addWindowListeners(): void {
    window.addEventListener('pointermove', this.onWindowMove);
    window.addEventListener('pointerup', this.onWindowUp);
  }

  private removeWindowListeners(): void {
    window.removeEventListener('pointermove', this.onWindowMove);
    window.removeEventListener('pointerup', this.onWindowUp);
  }

  private errorMessage(err: unknown): string {
    if (err instanceof HttpErrorResponse) {
      const body = err.error as Record<string, unknown> | null;
      const errorObj = body?.['error'] as Record<string, unknown> | undefined;
      const message = errorObj?.['message'];
      if (typeof message === 'string' && message.trim()) return message;
      if (err.status === 409) {
        return 'A newer version was saved elsewhere. Reload and try again.';
      }
    }
    return 'Failed to save composite strategy.';
  }
}
