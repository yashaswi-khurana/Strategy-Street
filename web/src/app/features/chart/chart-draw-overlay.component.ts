import {
  ChangeDetectionStrategy,
  Component,
  ElementRef,
  HostListener,
  ViewChild,
  computed,
  input,
  signal,
} from '@angular/core';
import { FormsModule } from '@angular/forms';

export type DrawTool =
  | 'pan'
  | 'line'
  | 'arrow'
  | 'rect'
  | 'ellipse'
  | 'pen'
  | 'text'
  | 'eraser';

export interface ChartDrawPoint {
  logical: number;
  price: number;
}

export interface ScreenDrawPoint {
  x: number;
  y: number;
}

export interface ChartDrawing {
  id: string;
  tool: Exclude<DrawTool, 'pan' | 'eraser'>;
  color: string;
  points: readonly ChartDrawPoint[];
  text?: string;
}

interface RenderedDrawing {
  id: string;
  tool: ChartDrawing['tool'];
  color: string;
  text?: string;
  x1: number;
  y1: number;
  x2: number;
  y2: number;
  pointsAttr: string;
  rectX: number;
  rectY: number;
  rectW: number;
  rectH: number;
  cx: number;
  cy: number;
  rx: number;
  ry: number;
}

const TOOLS: ReadonlyArray<{ id: DrawTool; label: string; title: string }> = [
  { id: 'pan', label: 'Pan', title: 'Move / zoom chart (Esc)' },
  { id: 'line', label: 'Line', title: 'Draw line' },
  { id: 'arrow', label: 'Arrow', title: 'Draw arrow' },
  { id: 'rect', label: 'Box', title: 'Draw rectangle' },
  { id: 'ellipse', label: 'Circle', title: 'Draw ellipse' },
  { id: 'pen', label: 'Pen', title: 'Freehand draw' },
  { id: 'text', label: 'Text', title: 'Write text' },
  { id: 'eraser', label: 'Erase', title: 'Click drawing to erase' },
];

@Component({
  selector: 'app-chart-draw-overlay',
  standalone: true,
  imports: [FormsModule],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="draw-toolbar" data-testid="draw-toolbar" (pointerdown)="$event.stopPropagation()">
      @for (t of tools; track t.id) {
        <button
          type="button"
          class="draw-btn"
          [class.active]="activeTool() === t.id"
          [title]="t.title"
          (click)="selectTool(t.id)"
          [attr.data-testid]="'draw-tool-' + t.id"
        >
          {{ t.label }}
        </button>
      }

      <input
        type="color"
        class="draw-color"
        aria-label="Stroke color"
        title="Stroke color"
        [ngModel]="strokeColor()"
        (ngModelChange)="strokeColor.set($event)"
        data-testid="draw-color-input"
      />

      <button
        type="button"
        class="draw-btn"
        title="Undo last drawing"
        [disabled]="drawings().length === 0"
        (click)="undo()"
        data-testid="draw-undo-btn"
      >
        Undo
      </button>

      <button
        type="button"
        class="draw-btn danger"
        title="Reset all drawings"
        [disabled]="drawings().length === 0"
        (click)="reset()"
        data-testid="draw-reset-btn"
      >
        Reset
      </button>
    </div>

    <svg
      #svgEl
      class="draw-svg"
      [class.interactive]="activeTool() !== 'pan'"
      [class.eraser]="activeTool() === 'eraser'"
      [class.text-mode]="activeTool() === 'text'"
      (pointerdown)="onPointerDown($event)"
      (pointermove)="onPointerMove($event)"
      (pointerup)="onPointerUp($event)"
      data-testid="draw-svg"
    >
      <defs>
        @for (d of renderedDrawings(); track d.id) {
          @if (d.tool === 'arrow') {
            <marker
              [id]="'arrow-' + d.id"
              viewBox="0 0 10 10"
              refX="8"
              refY="5"
              markerWidth="6"
              markerHeight="6"
              orient="auto-start-reverse"
            >
              <path d="M 0 1 L 10 5 L 0 9 z" [attr.fill]="d.color" />
            </marker>
          }
        }
      </defs>

      @for (d of renderedDrawings(); track d.id) {
        <g
          class="draw-shape"
          [attr.data-drawing-id]="d.id"
          (pointerdown)="onShapePointerDown($event, d.id)"
        >
          @switch (d.tool) {
            @case ('line') {
              <line
                [attr.x1]="d.x1"
                [attr.y1]="d.y1"
                [attr.x2]="d.x2"
                [attr.y2]="d.y2"
                [attr.stroke]="d.color"
                stroke-width="2"
                stroke-linecap="round"
              />
            }
            @case ('arrow') {
              <line
                [attr.x1]="d.x1"
                [attr.y1]="d.y1"
                [attr.x2]="d.x2"
                [attr.y2]="d.y2"
                [attr.stroke]="d.color"
                stroke-width="2"
                stroke-linecap="round"
                [attr.marker-end]="'url(#arrow-' + d.id + ')'"
              />
            }
            @case ('rect') {
              <rect
                [attr.x]="d.rectX"
                [attr.y]="d.rectY"
                [attr.width]="d.rectW"
                [attr.height]="d.rectH"
                [attr.stroke]="d.color"
                stroke-width="2"
                fill="rgba(56, 189, 248, 0.06)"
              />
            }
            @case ('ellipse') {
              <ellipse
                [attr.cx]="d.cx"
                [attr.cy]="d.cy"
                [attr.rx]="d.rx"
                [attr.ry]="d.ry"
                [attr.stroke]="d.color"
                stroke-width="2"
                fill="rgba(56, 189, 248, 0.06)"
              />
            }
            @case ('pen') {
              <polyline
                [attr.points]="d.pointsAttr"
                [attr.stroke]="d.color"
                stroke-width="2"
                fill="none"
                stroke-linecap="round"
                stroke-linejoin="round"
              />
            }
            @case ('text') {
              <text
                [attr.x]="d.x1"
                [attr.y]="d.y1"
                [attr.fill]="d.color"
                font-size="13"
                font-weight="600"
                dominant-baseline="hanging"
              >
                {{ d.text }}
              </text>
            }
          }
        </g>
      }
    </svg>

    @if (textPrompt(); as prompt) {
      <input
        #textInput
        type="text"
        class="draw-text-input"
        [style.left.px]="prompt.screen.x"
        [style.top.px]="prompt.screen.y"
        [style.color]="strokeColor()"
        [(ngModel)]="pendingText"
        placeholder="Type note..."
        (keydown.enter)="commitText()"
        (keydown.escape)="cancelText()"
        (blur)="commitText()"
        data-testid="draw-text-input"
      />
    }
  `,
  styles: [`
    :host {
      position: absolute;
      inset: 0;
      pointer-events: none;
      z-index: 15;
    }
    .draw-toolbar {
      position: absolute;
      top: 0.45rem;
      left: 50%;
      transform: translateX(-50%);
      z-index: 20;
      pointer-events: auto;
      display: inline-flex;
      align-items: center;
      flex-wrap: wrap;
      gap: 2px;
      padding: 3px 5px;
      border-radius: 8px;
      background: rgba(15, 23, 42, 0.88);
      border: 1px solid var(--border-subtle);
      backdrop-filter: blur(6px);
    }
    .draw-btn {
      background: transparent;
      border: none;
      color: var(--text-secondary);
      padding: 0.2rem 0.45rem;
      border-radius: 5px;
      font-size: 0.72rem;
      cursor: pointer;
    }
    .draw-btn:hover:not(:disabled) {
      background: rgba(148, 163, 184, 0.16);
      color: var(--text-primary);
    }
    .draw-btn.active {
      background: var(--accent-primary);
      color: #090d16;
      font-weight: 600;
    }
    .draw-btn.danger:hover:not(:disabled) {
      color: #fca5a5;
    }
    .draw-btn:disabled {
      opacity: 0.4;
      cursor: default;
    }
    .draw-color {
      width: 22px;
      height: 22px;
      padding: 0;
      border: 1px solid var(--border-subtle);
      border-radius: 4px;
      background: transparent;
      cursor: pointer;
    }
    .draw-svg {
      position: absolute;
      inset: 0;
      width: 100%;
      height: 100%;
      pointer-events: none;
      touch-action: none;
    }
    .draw-svg.interactive {
      pointer-events: all;
      cursor: crosshair;
    }
    .draw-svg.eraser {
      cursor: cell;
    }
    .draw-svg.eraser .draw-shape {
      pointer-events: all;
      cursor: pointer;
    }
    .draw-svg.text-mode {
      cursor: text;
    }
    .draw-text-input {
      position: absolute;
      z-index: 25;
      pointer-events: auto;
      min-width: 120px;
      padding: 0.2rem 0.4rem;
      border-radius: 4px;
      border: 1px solid var(--accent-primary);
      background: rgba(15, 23, 42, 0.92);
      font-size: 13px;
      font-weight: 600;
      outline: none;
    }
  `],
})
export class ChartDrawOverlayComponent {
  readonly pointToChart = input.required<(x: number, y: number) => ChartDrawPoint | null>();
  readonly chartToPoint = input.required<(logical: number, price: number) => ScreenDrawPoint | null>();
  readonly viewVersion = input<number>(0);

  @ViewChild('svgEl', { static: true })
  private svgEl!: ElementRef<SVGSVGElement>;

  @ViewChild('textInput')
  private set textInputRef(ref: ElementRef<HTMLInputElement> | undefined) {
    if (ref) {
      queueMicrotask(() => ref.nativeElement.focus());
    }
  }

  protected readonly tools = TOOLS;
  protected readonly activeTool = signal<DrawTool>('pan');
  protected readonly strokeColor = signal<string>('#38bdf8');
  protected readonly drawings = signal<readonly ChartDrawing[]>([]);
  protected readonly draft = signal<ChartDrawing | null>(null);
  protected readonly textPrompt = signal<{
    anchor: ChartDrawPoint;
    screen: ScreenDrawPoint;
  } | null>(null);

  protected pendingText = '';
  private nextId = 1;

  protected readonly renderedDrawings = computed<readonly RenderedDrawing[]>(() => {
    this.viewVersion();
    const project = this.chartToPoint();
    const all = this.draft() ? [...this.drawings(), this.draft()!] : this.drawings();
    const out: RenderedDrawing[] = [];

    for (const d of all) {
      const pts: ScreenDrawPoint[] = [];
      let valid = true;
      for (const p of d.points) {
        const sp = project(p.logical, p.price);
        if (!sp) {
          valid = false;
          break;
        }
        pts.push(sp);
      }
      if (!valid || pts.length === 0) {
        continue;
      }
      const p0 = pts[0]!;
      const p1 = pts[1] ?? p0;
      out.push({
        id: d.id,
        tool: d.tool,
        color: d.color,
        text: d.text,
        x1: p0.x,
        y1: p0.y,
        x2: p1.x,
        y2: p1.y,
        pointsAttr: pts.map((p) => `${p.x},${p.y}`).join(' '),
        rectX: Math.min(p0.x, p1.x),
        rectY: Math.min(p0.y, p1.y),
        rectW: Math.abs(p1.x - p0.x),
        rectH: Math.abs(p1.y - p0.y),
        cx: (p0.x + p1.x) / 2,
        cy: (p0.y + p1.y) / 2,
        rx: Math.abs(p1.x - p0.x) / 2,
        ry: Math.abs(p1.y - p0.y) / 2,
      });
    }
    return out;
  });

  @HostListener('document:keydown.escape')
  protected onEscape(): void {
    this.draft.set(null);
    this.cancelText();
    this.activeTool.set('pan');
  }

  protected selectTool(tool: DrawTool): void {
    this.draft.set(null);
    this.cancelText();
    this.activeTool.set(tool);
  }

  protected undo(): void {
    this.drawings.update((list) => list.slice(0, -1));
  }

  protected reset(): void {
    this.draft.set(null);
    this.cancelText();
    this.drawings.set([]);
  }

  protected onShapePointerDown(ev: PointerEvent, id: string): void {
    if (this.activeTool() !== 'eraser') {
      return;
    }
    ev.stopPropagation();
    this.drawings.update((list) => list.filter((d) => d.id !== id));
  }

  protected onPointerDown(ev: PointerEvent): void {
    const tool = this.activeTool();
    if (tool === 'pan' || tool === 'eraser') {
      return;
    }

    const screen = this.localPoint(ev);
    // shortcut: anchors drawings by (logical, price); prepending older bars shifts logical indices
    const chartPt = this.pointToChart()(screen.x, screen.y);
    if (!chartPt) {
      return;
    }

    if (tool === 'text') {
      this.pendingText = '';
      this.textPrompt.set({ anchor: chartPt, screen });
      return;
    }

    try {
      this.svgEl.nativeElement.setPointerCapture?.(ev.pointerId);
    } catch {
      // Ignore when pointerId is synthetic or not active.
    }
    this.draft.set({
      id: `draw-${this.nextId++}`,
      tool,
      color: this.strokeColor(),
      points: [chartPt, chartPt],
    });
  }

  protected onPointerMove(ev: PointerEvent): void {
    const current = this.draft();
    if (!current) {
      return;
    }
    const screen = this.localPoint(ev);
    const chartPt = this.pointToChart()(screen.x, screen.y);
    if (!chartPt) {
      return;
    }

    if (current.tool === 'pen') {
      this.draft.set({ ...current, points: [...current.points, chartPt] });
    } else {
      const start = current.points[0] ?? chartPt;
      this.draft.set({ ...current, points: [start, chartPt] });
    }
  }

  protected onPointerUp(ev: PointerEvent): void {
    const current = this.draft();
    if (!current) {
      return;
    }
    try {
      if (this.svgEl.nativeElement.hasPointerCapture?.(ev.pointerId)) {
        this.svgEl.nativeElement.releasePointerCapture(ev.pointerId);
      }
    } catch {
      // Ignore synthetic pointer capture release errors.
    }
    this.draft.set(null);
    this.drawings.update((list) => [...list, current]);
  }

  protected commitText(): void {
    const prompt = this.textPrompt();
    const text = this.pendingText.trim();
    this.textPrompt.set(null);
    this.pendingText = '';
    if (!prompt || !text) {
      return;
    }
    this.drawings.update((list) => [
      ...list,
      {
        id: `draw-${this.nextId++}`,
        tool: 'text',
        color: this.strokeColor(),
        points: [prompt.anchor],
        text,
      },
    ]);
  }

  protected cancelText(): void {
    this.textPrompt.set(null);
    this.pendingText = '';
  }

  private localPoint(ev: PointerEvent): ScreenDrawPoint {
    const rect = this.svgEl.nativeElement.getBoundingClientRect();
    return { x: ev.clientX - rect.left, y: ev.clientY - rect.top };
  }
}
