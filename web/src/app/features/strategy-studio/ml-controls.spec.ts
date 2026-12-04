import { provideHttpClient } from '@angular/common/http';
import {
  HttpTestingController,
  provideHttpClientTesting,
} from '@angular/common/http/testing';
import { ComponentFixture, TestBed } from '@angular/core/testing';

import { MlControlsComponent, MlResults, validateMlConfig } from './ml-controls.component';

const RESULTS: MlResults = {
  baseline: { netPnl: 1200, sharpe: 1.1, maxDrawdownPct: 8.2 },
  ml: { netPnl: 1850, sharpe: 1.6, maxDrawdownPct: 5.4 },
  buckets: [
    { label: '0-20%', count: 10, meanConfidence: 0.15, winRate: 0.2, expectancy: -0.004 },
    { label: '80-100%', count: 8, meanConfidence: 0.86, winRate: 0.75, expectancy: 0.012 },
  ],
  reliability: [
    { lower: 0.0, upper: 0.2, confidence: 0.12, winRate: 0.15, count: 10 },
    { lower: 0.8, upper: 1.0, confidence: 0.9, winRate: 0.86, count: 8 },
  ],
  stopCalibration: { predicted: 0.2, realized: 0.18 },
  riskOfRuin: { '1000': 0.12, '10000': 0.02, '100000': 0.0 },
  worstCaseLossPct: 0.05,
  stop: {
    price: 95.2,
    distancePct: 0.048,
    probabilityStopHit: 0.18,
    maxLossAmount: 480,
  },
};

describe('MlControlsComponent', () => {
  let fixture: ComponentFixture<MlControlsComponent>;
  let component: MlControlsComponent;

  beforeEach(async () => {
    await TestBed.configureTestingModule({
      imports: [MlControlsComponent],
      providers: [provideHttpClient(), provideHttpClientTesting()],
    }).compileComponents();
    fixture = TestBed.createComponent(MlControlsComponent);
    component = fixture.componentInstance;
    fixture.detectChanges();
  });

  it('requires a model version before saving', () => {
    const save = fixture.nativeElement.querySelector(
      '[data-testid="ml-save-config"]',
    ) as HTMLButtonElement;
    expect(save.disabled).toBeTrue();
    expect(
      fixture.nativeElement.querySelector('[data-testid="ml-validation-errors"]'),
    ).toBeTruthy();

    component.modelVersion.set('confidence@3');
    fixture.detectChanges();
    expect(save.disabled).toBeFalse();
  });

  it('saves a validated config version', () => {
    component.modelVersion.set('confidence@3');
    fixture.detectChanges();
    const save = fixture.nativeElement.querySelector(
      '[data-testid="ml-save-config"]',
    ) as HTMLButtonElement;
    save.click();
    fixture.detectChanges();
    expect(component.savedConfigs().length).toBe(1);
    expect(
      fixture.nativeElement.querySelector('[data-testid="ml-saved-count"]')
        .textContent,
    ).toContain('1 saved');
  });

  it('renders baseline vs ML, buckets, reliability, stop and risk', () => {
    fixture.componentRef.setInput('results', RESULTS);
    fixture.detectChanges();
    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('Baseline vs ML');
    expect(text).toContain('1850.00');
    expect(text).toContain('80-100%');
    expect(fixture.nativeElement.querySelector('[data-testid="ml-reliability"]')).toBeTruthy();
    expect(text).toContain('P(stop hit)');
    expect(text).toContain('Risk of ruin');
    expect(text).toContain('₹480.00');
  });

  it('starts training with the selected sources', () => {
    const httpMock = TestBed.inject(HttpTestingController);
    component.modelVersion.set('rl_decision@1');
    fixture.detectChanges();
    const train = fixture.nativeElement.querySelector(
      '[data-testid="ml-train"]',
    ) as HTMLButtonElement;
    train.click();
    const req = httpMock.expectOne('/api/v1/ml/train');
    expect(req.request.method).toBe('POST');
    expect(req.request.body.sources).toEqual(['backtest', 'paper']);
    expect(req.request.body.model_id).toBe('rl_decision');
    req.flush({
      job_id: 'job-1',
      status: 'running',
      sources: ['backtest', 'paper'],
      started_at: '2026-12-04T00:00:00Z',
    });
    fixture.detectChanges();
    expect(
      fixture.nativeElement.querySelector('[data-testid="ml-train-status"]')
        .textContent,
    ).toContain('job-1');
    httpMock.verify();
  });

  it('shows an empty state when there are no results', () => {
    expect(
      fixture.nativeElement.querySelector('[data-testid="ml-empty-state"]'),
    ).toBeTruthy();
  });
});

describe('validateMlConfig', () => {
  const base = {
    mode: 'intraday' as const,
    capital: 10000,
    maxPositions: 5,
    confidenceThreshold: 0.55,
    sizingPolicy: 'confidence_scaled' as const,
    stopPolicy: 'probabilistic' as const,
    addOnEnabled: false,
    addOnMaxSteps: 2,
    addOnMaxExposurePct: 0.25,
    modelVersion: 'm1',
  };

  it('accepts a valid config', () => {
    expect(validateMlConfig(base)).toEqual([]);
  });

  it('rejects non-positive capital and bad confidence', () => {
    const errors = validateMlConfig({
      ...base,
      capital: 0,
      confidenceThreshold: 1.5,
    });
    expect(errors.length).toBe(2);
  });

  it('rejects unbounded add-on steps and exposure', () => {
    const errors = validateMlConfig({
      ...base,
      addOnEnabled: true,
      addOnMaxSteps: 10,
      addOnMaxExposurePct: 2,
    });
    expect(errors.length).toBe(2);
  });
});
