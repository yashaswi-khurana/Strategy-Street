import { Component, signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';

import {
  ChartDrawOverlayComponent,
  ChartDrawPoint,
  ScreenDrawPoint,
} from './chart-draw-overlay.component';

@Component({
  standalone: true,
  imports: [ChartDrawOverlayComponent],
  template: `
    <div style="position: relative; width: 400px; height: 300px;">
      <app-chart-draw-overlay
        [pointToChart]="pointToChart"
        [chartToPoint]="chartToPoint"
        [viewVersion]="viewVersion()"
        [storageKey]="storageKey"
      />
    </div>
  `,
})
class DrawHostComponent {
  readonly viewVersion = signal(0);
  storageKey = 'test-drawings-key';

  readonly pointToChart = (x: number, y: number): ChartDrawPoint => ({
    logical: x / 10,
    price: 300 - y,
  });

  readonly chartToPoint = (logical: number, price: number): ScreenDrawPoint => ({
    x: logical * 10,
    y: 300 - price,
  });
}

describe('ChartDrawOverlayComponent advanced tools', () => {
  let fixture: ComponentFixture<DrawHostComponent>;
  let el: HTMLElement;
  let svg: SVGSVGElement;

  function point(x: number, y: number): { clientX: number; clientY: number } {
    const bounds = svg.getBoundingClientRect();
    return { clientX: bounds.left + x, clientY: bounds.top + y };
  }

  function drag(
    tool: string,
    from: { x: number; y: number },
    to: { x: number; y: number },
  ): void {
    (el.querySelector(`[data-testid="draw-tool-${tool}"]`) as HTMLButtonElement).click();
    fixture.detectChanges();
    const a = point(from.x, from.y);
    const b = point(to.x, to.y);
    svg.dispatchEvent(new PointerEvent('pointerdown', { ...a, pointerId: 1 }));
    svg.dispatchEvent(new PointerEvent('pointermove', { ...b, pointerId: 1 }));
    svg.dispatchEvent(new PointerEvent('pointerup', { ...b, pointerId: 1 }));
    fixture.detectChanges();
  }

  beforeEach(async () => {
    localStorage.clear();
    await TestBed.configureTestingModule({
      imports: [DrawHostComponent],
    }).compileComponents();
    fixture = TestBed.createComponent(DrawHostComponent);
    el = fixture.nativeElement as HTMLElement;
    fixture.detectChanges();
    svg = el.querySelector('[data-testid="draw-svg"]') as SVGSVGElement;
  });

  afterEach(() => {
    localStorage.clear();
  });

  it('draws horizontal price lines with price labels and selected stroke width', () => {
    const widthSelect = el.querySelector('[data-testid="draw-width-select"]') as HTMLSelectElement;
    widthSelect.value = '3';
    widthSelect.dispatchEvent(new Event('change'));
    fixture.detectChanges();

    drag('hline', { x: 50, y: 60 }, { x: 50, y: 60 });

    const line = svg.querySelector('line');
    expect(line).toBeTruthy();
    expect(line?.getAttribute('x2')).toBe('100%');
    expect(line?.getAttribute('stroke-width')).toBe('3');
    expect(svg.querySelector('text')?.textContent?.trim()).toBe('240.00');
  });

  it('draws fibonacci retracement levels and a price/bars measure tool', () => {
    drag('fib', { x: 20, y: 60 }, { x: 120, y: 160 });
    const fibTexts = Array.from(svg.querySelectorAll('text')).map((t) =>
      t.textContent?.trim(),
    );
    expect(fibTexts.length).toBe(7);
    expect(fibTexts.some((t) => t?.startsWith('0.618'))).toBeTrue();
    expect(fibTexts.some((t) => t?.startsWith('0.5 ('))).toBeTrue();

    (el.querySelector('[data-testid="draw-reset-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    drag('measure', { x: 20, y: 60 }, { x: 120, y: 40 });
    const measureText = svg.querySelector('text')?.textContent?.trim() ?? '';
    expect(measureText).toContain('+20.00');
    expect(measureText).toContain('+8.33%');
    expect(measureText).toContain('10 bars');
  });

  it('supports redo after undo', () => {
    drag('line', { x: 20, y: 40 }, { x: 100, y: 80 });
    expect(svg.querySelector('line')).toBeTruthy();
    (el.querySelector('[data-testid="draw-undo-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(svg.querySelector('line')).toBeNull();
    (el.querySelector('[data-testid="draw-redo-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(svg.querySelector('line')).toBeTruthy();
  });

  it('persists drawings per chart storage key and restores them on remount', () => {
    drag('line', { x: 20, y: 40 }, { x: 100, y: 80 });
    expect(svg.querySelector('line')).toBeTruthy();
    const raw = localStorage.getItem('test-drawings-key');
    expect(raw).toBeTruthy();
    expect(JSON.parse(raw ?? '[]').length).toBe(1);

    fixture.destroy();
    const restored = TestBed.createComponent(DrawHostComponent);
    restored.detectChanges();
    const restoredSvg = restored.nativeElement.querySelector(
      '[data-testid="draw-svg"]',
    ) as SVGSVGElement;
    expect(restoredSvg.querySelector('line')).toBeTruthy();
    restored.destroy();
  });
});
