import { ComponentFixture, TestBed } from '@angular/core/testing';

import {
  formatCount,
  formatInr,
  formatPct,
  formatRatio,
} from './metric-format';
import { MetricValueComponent } from './metric-value.component';

describe('MetricValue formatting', () => {
  it('formats INR with Indian digit grouping and explicit minus sign', () => {
    expect(formatInr(100000)).toBe('₹1,00,000.00');
    expect(formatInr(-12500.5)).toBe('-₹12,500.50');
    expect(formatInr(0)).toBe('₹0.00');
    expect(formatCount(100000)).toBe('1,00,000');
  });

  it('renders n/a for null, undefined, and NaN — never 0', () => {
    expect(formatInr(null)).toBe('n/a');
    expect(formatInr(undefined)).toBe('n/a');
    expect(formatInr(Number.NaN)).toBe('n/a');
    expect(formatPct(null)).toBe('n/a');
    expect(formatRatio(undefined)).toBe('n/a');
    expect(formatCount(null)).toBe('n/a');
  });

  it('MetricValueComponent applies muted n/a and negative classes', () => {
    const fixture: ComponentFixture<MetricValueComponent> =
      TestBed.createComponent(MetricValueComponent);
    fixture.componentRef.setInput('value', null);
    fixture.componentRef.setInput('kind', 'money');
    fixture.detectChanges();

    const span = fixture.nativeElement.querySelector('.metric-val') as HTMLElement;
    expect(span.textContent?.trim()).toBe('n/a');
    expect(span.classList.contains('metric-na')).toBeTrue();

    fixture.componentRef.setInput('value', -100000);
    fixture.detectChanges();
    expect(span.textContent?.trim()).toBe('-₹1,00,000.00');
    expect(span.classList.contains('metric-neg')).toBeTrue();
  });
});
