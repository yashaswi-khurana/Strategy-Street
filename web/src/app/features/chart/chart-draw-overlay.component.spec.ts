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
        [panByPixels]="panByPixels"
      />
    </div>
  `,
})
class DrawHostComponent {
  offsetX = 0;
  readonly viewVersion = signal(0);
  readonly panDeltas: number[] = [];
  readonly panByPixels = (dx: number): void => {
    this.panDeltas.push(dx);
  };

  readonly pointToChart = (x: number, y: number): ChartDrawPoint => ({
    logical: (x - this.offsetX) / 10,
    price: 300 - y,
  });

  readonly chartToPoint = (logical: number, price: number): ScreenDrawPoint => ({
    x: logical * 10 + this.offsetX,
    y: 300 - price,
  });
}

describe('ChartDrawOverlayComponent', () => {
  let fixture: ComponentFixture<DrawHostComponent>;
  let host: DrawHostComponent;
  let el: HTMLElement;

  beforeEach(async () => {
    await TestBed.configureTestingModule({
      imports: [DrawHostComponent],
    }).compileComponents();

    fixture = TestBed.createComponent(DrawHostComponent);
    host = fixture.componentInstance;
    el = fixture.nativeElement as HTMLElement;
    fixture.detectChanges();
  });

  it('starts in pan mode so chart remains movable and draws shapes anchored to chart coordinates', () => {
    const svg = el.querySelector('[data-testid="draw-svg"]') as SVGSVGElement;
    expect(svg.classList.contains('interactive')).toBeFalse();

    // Draw a rectangle
    (el.querySelector('[data-testid="draw-tool-rect"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(svg.classList.contains('interactive')).toBeTrue();

    const rectBounds = svg.getBoundingClientRect();
    svg.dispatchEvent(
      new PointerEvent('pointerdown', {
        clientX: rectBounds.left + 20,
        clientY: rectBounds.top + 30,
        pointerId: 1,
      }),
    );
    svg.dispatchEvent(
      new PointerEvent('pointermove', {
        clientX: rectBounds.left + 120,
        clientY: rectBounds.top + 90,
        pointerId: 1,
      }),
    );
    svg.dispatchEvent(
      new PointerEvent('pointerup', {
        clientX: rectBounds.left + 120,
        clientY: rectBounds.top + 90,
        pointerId: 1,
      }),
    );
    fixture.detectChanges();

    const rectEl = svg.querySelector('rect') as SVGRectElement;
    expect(rectEl).toBeTruthy();
    expect(rectEl.getAttribute('x')).toBe('20');
    expect(rectEl.getAttribute('width')).toBe('100');

    // Simulate panning the chart forward by 50px
    host.offsetX = 50;
    host.viewVersion.update((v) => v + 1);
    fixture.detectChanges();

    expect(svg.querySelector('rect')?.getAttribute('x')).toBe('70');
  });

  it('supports writing text, erasing a shape, undoing, and resetting', () => {
    const svg = el.querySelector('[data-testid="draw-svg"]') as SVGSVGElement;
    const rectBounds = svg.getBoundingClientRect();

    // Write text
    (el.querySelector('[data-testid="draw-tool-text"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    svg.dispatchEvent(
      new PointerEvent('pointerdown', {
        clientX: rectBounds.left + 40,
        clientY: rectBounds.top + 50,
      }),
    );
    fixture.detectChanges();

    const input = el.querySelector('[data-testid="draw-text-input"]') as HTMLInputElement;
    expect(input).toBeTruthy();
    input.value = 'Support';
    input.dispatchEvent(new Event('input'));
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter' }));
    fixture.detectChanges();

    expect(svg.querySelector('text')?.textContent?.trim()).toBe('Support');

    // Draw a line too
    (el.querySelector('[data-testid="draw-tool-line"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    svg.dispatchEvent(
      new PointerEvent('pointerdown', {
        clientX: rectBounds.left + 10,
        clientY: rectBounds.top + 10,
        pointerId: 2,
      }),
    );
    svg.dispatchEvent(
      new PointerEvent('pointerup', {
        clientX: rectBounds.left + 80,
        clientY: rectBounds.top + 40,
        pointerId: 2,
      }),
    );
    fixture.detectChanges();
    expect(svg.querySelector('line')).toBeTruthy();

    // Undo removes the line, keeps text
    (el.querySelector('[data-testid="draw-undo-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(svg.querySelector('line')).toBeNull();
    expect(svg.querySelector('text')).toBeTruthy();

    // Erase the text shape
    (el.querySelector('[data-testid="draw-tool-eraser"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    svg.querySelector('.draw-shape')?.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }));
    fixture.detectChanges();
    expect(svg.querySelector('text')).toBeNull();

    // Reset clears everything
    (el.querySelector('[data-testid="draw-tool-line"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    svg.dispatchEvent(new PointerEvent('pointerdown', { clientX: rectBounds.left + 10, clientY: rectBounds.top + 10, pointerId: 3 }));
    svg.dispatchEvent(new PointerEvent('pointerup', { clientX: rectBounds.left + 30, clientY: rectBounds.top + 30, pointerId: 3 }));
    fixture.detectChanges();
    expect(svg.querySelector('line')).toBeTruthy();

    (el.querySelector('[data-testid="draw-reset-btn"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(svg.querySelector('line')).toBeNull();
  });

  it('pans with the right mouse button while a drawing tool is active', () => {
    const svg = el.querySelector('[data-testid="draw-svg"]') as SVGSVGElement;
    (el.querySelector('[data-testid="draw-tool-line"]') as HTMLButtonElement).click();
    fixture.detectChanges();

    const rectBounds = svg.getBoundingClientRect();
    svg.dispatchEvent(
      new PointerEvent('pointerdown', {
        button: 2,
        buttons: 2,
        clientX: rectBounds.left + 80,
        clientY: rectBounds.top + 40,
        pointerId: 4,
      }),
    );
    svg.dispatchEvent(
      new PointerEvent('pointermove', {
        button: 2,
        buttons: 2,
        clientX: rectBounds.left + 120,
        clientY: rectBounds.top + 60,
        pointerId: 4,
      }),
    );
    svg.dispatchEvent(
      new PointerEvent('pointerup', {
        button: 2,
        clientX: rectBounds.left + 120,
        clientY: rectBounds.top + 60,
        pointerId: 4,
      }),
    );
    fixture.detectChanges();

    expect(host.panDeltas).toEqual([40]);
    expect(svg.querySelector('line')).toBeNull();
  });
});
