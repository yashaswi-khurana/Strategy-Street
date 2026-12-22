import { provideHttpClient } from '@angular/common/http';
import {
  HttpTestingController,
  provideHttpClientTesting,
} from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import {
  ActivatedRoute,
  convertToParamMap,
  provideRouter,
} from '@angular/router';
import { of } from 'rxjs';

import { StockStore } from '../../core/state/stock.store';
import { buildRuleMap, ruleKey } from './composer-logic';
import { StrategyComposerComponent } from './strategy-composer.component';

const STRATEGIES = [
  {
    id: 's1',
    name: 'EMA Cross',
    current_version: 2,
    latest_version_id: 'v1',
  },
  {
    id: 's2',
    name: 'RSI Reversion',
    current_version: 1,
    latest_version_id: 'v2',
  },
];

describe('StrategyComposerComponent', () => {
  let httpMock: HttpTestingController;

  async function setup(paramMap: Record<string, string> = {}) {
    await TestBed.configureTestingModule({
      imports: [StrategyComposerComponent],
      providers: [
        provideRouter([]),
        provideHttpClient(),
        provideHttpClientTesting(),
        {
          provide: ActivatedRoute,
          useValue: { paramMap: of(convertToParamMap(paramMap)) },
        },
        { provide: StockStore, useValue: { symbol: signal('TCS') } },
      ],
    }).compileComponents();
    httpMock = TestBed.inject(HttpTestingController);
    const fixture = TestBed.createComponent(StrategyComposerComponent);
    fixture.detectChanges();
    return fixture;
  }

  afterEach(() => httpMock.verify());

  it('wires two strategies, edits a permutation dropdown, and saves a new strategy', async () => {
    const fixture = await setup();
    httpMock.expectOne('/api/v1/strategies').flush({ strategies: STRATEGIES });
    fixture.detectChanges();

    const el = fixture.nativeElement as HTMLElement;
    (el.querySelector('[data-testid="add-strategy-s1"]') as HTMLButtonElement).click();
    (el.querySelector('[data-testid="add-strategy-s2"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(el.querySelectorAll('.strategy-node').length).toBe(2);

    const saveBtn = el.querySelector('[data-testid="composer-save-btn"]') as HTMLButtonElement;
    expect(saveBtn.disabled).toBeTrue();

    (el.querySelector('[data-testid="connect-node-1"]') as HTMLButtonElement).click();
    (el.querySelector('[data-testid="connect-node-2"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(el.querySelectorAll('.rule-row').length).toBe(9);

    const select = el.querySelector(
      `[data-testid="rule-select-${ruleKey([1, 1])}"]`,
    ) as HTMLSelectElement;
    select.value = '-1';
    select.dispatchEvent(new Event('change'));
    fixture.detectChanges();
    expect(
      (el.querySelector('[data-testid="rule-preset-select"]') as HTMLSelectElement).value,
    ).toBe('custom');

    const nameInput = el.querySelector(
      '[data-testid="composer-name-input"]',
    ) as HTMLInputElement;
    nameInput.value = 'EMA + RSI Agreement';
    nameInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();
    expect(saveBtn.disabled).toBeFalse();

    saveBtn.click();
    const req = httpMock.expectOne('/api/v1/strategies');
    expect(req.request.method).toBe('POST');
    const body = req.request.body as {
      name: string;
      python_code: string;
      parameters: { composite_spec: string };
    };
    expect(body.name).toBe('EMA + RSI Agreement');
    expect(body.python_code).toContain('class CompositeStrategy');
    const spec = JSON.parse(body.parameters.composite_spec);
    expect(spec.components.map((c: { version_id: string }) => c.version_id)).toEqual([
      'v1',
      'v2',
    ]);
    const edited = spec.rules.find(
      (r: { inputs: number[] }) => ruleKey(r.inputs) === '1,1',
    );
    expect(edited.output).toBe(-1);
    expect(spec.rules.length).toBe(9);
    req.flush({
      strategy_id: 'new-strategy',
      version_id: 'new-version',
      version_number: 1,
      ast_hash: 'hash',
      diagnostics: [],
    });
    fixture.detectChanges();
    expect(
      el.querySelector('[data-testid="composer-status-banner"]')?.textContent,
    ).toContain('Saved composite strategy v1');

    for (const r of httpMock.match('/api/v1/strategies')) {
      r.flush({ strategies: STRATEGIES });
    }
    for (const r of httpMock.match('/api/v1/portfolio/holdings')) {
      r.flush({ holdings: [] });
    }
    fixture.detectChanges();
    expect(el.querySelector('app-run-backtest-panel')).not.toBeNull();
  });

  it('applies preset tables to all permutations', async () => {
    const fixture = await setup();
    httpMock.expectOne('/api/v1/strategies').flush({ strategies: STRATEGIES });
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    (el.querySelector('[data-testid="add-strategy-s1"]') as HTMLButtonElement).click();
    (el.querySelector('[data-testid="add-strategy-s2"]') as HTMLButtonElement).click();
    fixture.detectChanges();
    (el.querySelector('[data-testid="connect-node-1"]') as HTMLButtonElement).click();
    (el.querySelector('[data-testid="connect-node-2"]') as HTMLButtonElement).click();
    fixture.detectChanges();

    const preset = el.querySelector('[data-testid="rule-preset-select"]') as HTMLSelectElement;
    preset.value = 'or';
    preset.dispatchEvent(new Event('change'));
    fixture.detectChanges();
    const select = el.querySelector(
      `[data-testid="rule-select-${ruleKey([1, 0])}"]`,
    ) as HTMLSelectElement;
    expect(select.value).toBe('1');
  });

  it('accepts a strategy dropped from the palette onto the canvas', async () => {
    const fixture = await setup();
    httpMock.expectOne('/api/v1/strategies').flush({ strategies: STRATEGIES });
    fixture.detectChanges();
    const component = fixture.componentInstance as unknown as {
      onPaletteDragStart: (event: unknown, strategy: unknown) => void;
      onCanvasDrop: (event: unknown) => void;
    };
    component.onPaletteDragStart({ dataTransfer: null }, STRATEGIES[0]);
    component.onCanvasDrop({
      preventDefault: () => undefined,
      dataTransfer: { getData: () => 's1' },
      clientX: 120,
      clientY: 80,
    });
    fixture.detectChanges();
    expect(
      (fixture.nativeElement as HTMLElement).querySelectorAll('.strategy-node').length,
    ).toBe(1);
  });

  it('loads an existing composite graph from its saved spec', async () => {
    const rules = buildRuleMap(2, 'and');
    const spec = {
      version: 1,
      components: [
        { version_id: 'v1', name: 'EMA Cross' },
        { version_id: 'v2', name: 'RSI Reversion' },
      ],
      rules: Object.entries(rules).map(([key, output]) => ({
        inputs: key.split(',').map(Number),
        output,
      })),
    };
    const fixture = await setup({ id: 'comp-1' });
    httpMock.expectOne('/api/v1/strategies').flush({ strategies: STRATEGIES });
    const loadReq = httpMock.expectOne(
      '/api/v1/strategies/comp-1?include_versions=true',
    );
    loadReq.flush({
      id: 'comp-1',
      user_id: 'dev-user',
      name: 'Loaded Combo',
      description: 'from spec',
      current_version: 1,
      created_at: '',
      updated_at: '',
      versions: [
        {
          id: 'version-1',
          strategy_id: 'comp-1',
          version_number: 1,
          python_code: '',
          parameters: { composite_spec: JSON.stringify(spec) },
          ast_hash: 'h',
          rules_version: '1.0.0',
          created_at: '',
        },
      ],
    });
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelectorAll('.strategy-node').length).toBe(2);
    expect(el.querySelectorAll('.rule-row').length).toBe(9);
    expect(
      (el.querySelector('[data-testid="composer-name-input"]') as HTMLInputElement).value,
    ).toBe('Loaded Combo');
    for (const r of httpMock.match('/api/v1/strategies')) {
      r.flush({ strategies: STRATEGIES });
    }
    for (const r of httpMock.match('/api/v1/portfolio/holdings')) {
      r.flush({ holdings: [] });
    }
  });
});
