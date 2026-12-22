import { provideHttpClient } from '@angular/common/http';
import {
  HttpTestingController,
  provideHttpClientTesting,
} from '@angular/common/http/testing';
import { ComponentFixture, TestBed, fakeAsync, tick } from '@angular/core/testing';
import { ActivatedRoute, convertToParamMap, provideRouter } from '@angular/router';
import { of } from 'rxjs';

import { MONACO_LOADER, MonacoModule } from './monaco-editor.component';
import { SDK_COMPLETION_ITEMS } from './sdk-stubs.generated';
import {
  extractParamsFromCode,
  mergeScannedParams,
  syncCodeFromParams,
  syncParamsFromCode,
} from './params-editor.component';
import { StrategySaveService } from './strategy-save.service';
import { StrategyStudioComponent } from './strategy-studio.component';
import { ValidationService, toMonacoMarkers } from './validation.service';

function createFakeMonaco(): {
  module: MonacoModule;
  markersSet: unknown[][];
} {
  const markersSet: unknown[][] = [];
  let content = '';
  let changeCb: (() => void) | null = null;

  const fakeModel = {
    getValue: () => content,
    setValue: (v: string) => {
      content = v;
    },
    getWordUntilPosition: () => ({ startColumn: 1, endColumn: 1 }),
    onDidChangeContent: (cb: () => void) => {
      changeCb = cb;
      return { dispose: () => undefined };
    },
    dispose: () => undefined,
  };

  const module = {
    MarkerSeverity: { Error: 8, Warning: 4 },
    Uri: { parse: (s: string) => s },
    languages: {
      CompletionItemKind: {
        Class: 5,
        Enum: 15,
        EnumMember: 16,
        Constant: 14,
        Method: 0,
        Property: 9,
        Module: 8,
      },
      registerCompletionItemProvider: () => ({ dispose: () => undefined }),
    },
    editor: {
      defineTheme: () => undefined,
      create: () => ({
        setModel: () => undefined,
        dispose: () => undefined,
      }),
      getModel: () => null,
      createModel: (val: string) => {
        content = val;
        return fakeModel;
      },
      setModelMarkers: (_m: unknown, _owner: string, markers: unknown[]) => {
        markersSet.push(markers);
      },
    },
  } as unknown as MonacoModule;

  // Expose helper on window-free object if needed
  void changeCb;
  return { module, markersSet };
}

describe('Strategy Studio', () => {
  afterEach(() => {
    localStorage.clear();
  });

  it('toMonacoMarkers maps diagnostics snapshot accurately', () => {
    const markers = toMonacoMarkers([
      {
        rule_id: 'IMPORT_FORBIDDEN',
        severity: 'error',
        line: 1,
        col: 1,
        message: 'os is not whitelisted',
        suggestion: 'Remove import os',
        docs_url: 'https://docs.example/IMPORT_FORBIDDEN',
      },
      {
        rule_id: 'LOOKAHEAD_SHIFT',
        severity: 'error',
        line: 10,
        col: 15,
        message: 'Negative shift(-1) uses future bars',
        suggestion: 'Use shift(1)',
      },
    ]);

    expect(markers).toEqual([
      {
        severity: 'error',
        message: '[IMPORT_FORBIDDEN] os is not whitelisted\nSuggestion: Remove import os',
        startLineNumber: 1,
        startColumn: 1,
        endLineNumber: 1,
        endColumn: 13,
        code: 'IMPORT_FORBIDDEN',
        source: 'strategy-sdk',
      },
      {
        severity: 'error',
        message: '[LOOKAHEAD_SHIFT] Negative shift(-1) uses future bars\nSuggestion: Use shift(1)',
        startLineNumber: 10,
        startColumn: 15,
        endLineNumber: 10,
        endColumn: 27,
        code: 'LOOKAHEAD_SHIFT',
        source: 'strategy-sdk',
      },
    ]);
  });

  it('SDK stubs include BaseStrategy, Signal, generate_signals, on_bar, params', () => {
    const labels = SDK_COMPLETION_ITEMS.map((i) => i.label);
    expect(labels).toContain('BaseStrategy');
    expect(labels).toContain('Signal');
    expect(labels).toContain('generate_signals');
    expect(labels).toContain('on_bar');
    expect(labels).toContain('params');
    expect(labels).not.toContain('import os');
  });

  it('extractParamsFromCode scans class params dict and self.params lookups', () => {
    const code = `
class MyStrat(BaseStrategy):
    params = {
        "ema_fast": 9,
        "ema_slow": 21,
        "use_filter": True,
        "mode": "trend",
    }
    def generate_signals(self, df):
        rsi = int(self.params.get("rsi_period", 14))
        thr = float(self.params["threshold"])
        return df
`;
    expect(extractParamsFromCode(code)).toEqual({
      ema_fast: 9,
      ema_slow: 21,
      use_filter: true,
      mode: 'trend',
      rsi_period: 14,
      threshold: 0,
    });
  });

  it('mergeScannedParams adds new keys without overwriting user-adjusted values', () => {
    const current = { ema_fast: 12 };
    const merged = mergeScannedParams(current, { ema_fast: 9, rsi_period: 14 });
    expect(merged).toEqual({ ema_fast: 12, rsi_period: 14 });
  });

  describe('StrategySaveService', () => {
    let saveService: StrategySaveService;
    let httpMock: HttpTestingController;

    beforeEach(() => {
      TestBed.configureTestingModule({
        providers: [
          StrategySaveService,
          provideHttpClient(),
          provideHttpClientTesting(),
        ],
      });
      saveService = TestBed.inject(StrategySaveService);
      httpMock = TestBed.inject(HttpTestingController);
    });

    afterEach(() => {
      httpMock.verify();
    });

    it('creates v1, handles idempotent save, and handles 409 conflict', () => {
      let resultKind = '';
      saveService
        .save({
          strategyId: null,
          expectedCurrentVersion: null,
          name: 'EMA Cross',
          description: 'desc',
          code: 'class UserStrategy(BaseStrategy): pass',
          params: { ema_fast: 9 },
        })
        .subscribe((res) => {
          resultKind = res.kind;
          expect(res.versionNumber).toBe(1);
        });

      const req1 = httpMock.expectOne('/api/v1/strategies');
      req1.flush({
        strategy_id: 'strat-1',
        version_id: 'ver-1',
        version_number: 1,
        ast_hash: 'abc',
        diagnostics: [],
      });
      expect(resultKind).toBe('created');

      // Idempotent save
      saveService
        .save({
          strategyId: 'strat-1',
          expectedCurrentVersion: 1,
          name: 'EMA Cross',
          description: 'desc',
          code: 'class UserStrategy(BaseStrategy): pass',
          params: { ema_fast: 9 },
        })
        .subscribe((res) => {
          resultKind = res.kind;
          expect(res.message).toContain('identical code');
        });

      const req2 = httpMock.expectOne('/api/v1/strategies/strat-1/versions');
      req2.flush({
        strategy_id: 'strat-1',
        version_id: 'ver-1',
        version_number: 1,
        ast_hash: 'abc',
        idempotent: true,
        diagnostics: [],
      });
      expect(resultKind).toBe('idempotent');

      // 409 Conflict
      saveService
        .save({
          strategyId: 'strat-1',
          expectedCurrentVersion: 1,
          name: 'EMA Cross',
          description: 'desc',
          code: 'modified',
          params: { ema_fast: 9 },
        })
        .subscribe((res) => {
          resultKind = res.kind;
          expect(res.message).toContain('newer version');
          expect(res.versionNumber).toBe(2);
        });

      const req3 = httpMock.expectOne('/api/v1/strategies/strat-1/versions');
      req3.flush(
        {
          error: {
            code: 'VERSION_CONFLICT',
            message: 'stale version',
            request_id: 'req-409',
            details: { current_version: 2 },
          },
        },
        { status: 409, statusText: 'Conflict' },
      );
      expect(resultKind).toBe('conflict');
    });
  });

  describe('StrategyStudioComponent', () => {
    let fixture: ComponentFixture<StrategyStudioComponent>;
    let httpMock: HttpTestingController;
    let fakeMonaco: ReturnType<typeof createFakeMonaco>;

    beforeEach(async () => {
      fakeMonaco = createFakeMonaco();
      await TestBed.configureTestingModule({
        imports: [StrategyStudioComponent],
        providers: [
          provideRouter([]),
          provideHttpClient(),
          provideHttpClientTesting(),
          { provide: MONACO_LOADER, useValue: () => Promise.resolve(fakeMonaco.module) },
          {
            provide: ActivatedRoute,
            useValue: {
              paramMap: of(convertToParamMap({})),
              queryParams: of({}),
            },
          },
        ],
      }).compileComponents();

      httpMock = TestBed.inject(HttpTestingController);
      fixture = TestBed.createComponent(StrategyStudioComponent);
      fixture.detectChanges();

      const tplReq = httpMock.expectOne('/api/v1/strategies/template');
      tplReq.flush({ python_code: 'class UserStrategy(BaseStrategy):\n    pass' });
      for (const req of httpMock.match('/api/v1/stocks')) {
        req.flush({ stocks: [] });
      }
      for (const req of httpMock.match('/api/v1/strategies')) {
        req.flush({ strategies: [] });
      }
      for (const req of httpMock.match('/api/v1/portfolio/holdings')) {
        req.flush({ holdings: [] });
      }
      fixture.detectChanges();
    });

    afterEach(() => {
      httpMock.verify();
    });

    it('disables save when validation returns IMPORT_FORBIDDEN error', fakeAsync(() => {
      const validation = TestBed.inject(ValidationService);
      validation.scheduleValidation('import os');
      tick(700);

      const req = httpMock.expectOne('/api/v1/strategies/validate');
      req.flush({
        valid: false,
        ast_hash: 'h1',
        rules_version: '1',
        diagnostics: [
          {
            rule_id: 'IMPORT_FORBIDDEN',
            severity: 'error',
            line: 1,
            col: 1,
            message: 'os is forbidden',
            suggestion: 'Remove import os',
          },
        ],
      });
      fixture.detectChanges();

      const saveBtn = fixture.nativeElement.querySelector(
        '[data-testid="save-strategy-btn"]',
      ) as HTMLButtonElement;
      expect(saveBtn.disabled).toBeTrue();
      expect(
        fixture.nativeElement.querySelector('[data-testid="diagnostics-panel"]')?.textContent,
      ).toContain('IMPORT_FORBIDDEN');
    }));

    it('does not recreate the Monaco model when code changes for the same modelKey', async () => {
      await fixture.whenStable();
      fixture.detectChanges();
      const createModelSpy = spyOn(fakeMonaco.module.editor, 'createModel').and.callThrough();

      (fixture.componentInstance as unknown as { onCodeChange: (v: string) => void }).onCodeChange(
        'class UserStrategy(BaseStrategy):\n    params = {"ema_slow": 12}',
      );
      fixture.detectChanges();

      expect(createModelSpy).not.toHaveBeenCalled();
    });

    it('loads the latest version matching current_version when versions are returned newest-first', () => {
      (fixture.componentInstance as unknown as { loadExistingStrategy: (id: string) => void }).loadExistingStrategy('strat-1');
      const req = httpMock.expectOne('/api/v1/strategies/strat-1?include_versions=true');
      req.flush({
        id: 'strat-1',
        user_id: 'u1',
        name: 'EMA',
        description: '',
        current_version: 2,
        versions: [
          { id: 'v2', strategy_id: 'strat-1', version_number: 2, python_code: 'params = {"ema_slow": 12}', parameters: { ema_slow: 12 }, ast_hash: 'h2', created_at: '' },
          { id: 'v1', strategy_id: 'strat-1', version_number: 1, python_code: 'params = {"ema_slow": 21}', parameters: { ema_slow: 21 }, ast_hash: 'h1', created_at: '' },
        ],
        created_at: '',
        updated_at: '',
      });
      fixture.detectChanges();
      for (const r of httpMock.match('/api/v1/strategies')) {
        r.flush({ strategies: [] });
      }

      const comp = fixture.componentInstance as unknown as {
        code: () => string;
        currentVersionId: () => string | null;
      };
      expect(comp.currentVersionId()).toBe('v2');
      expect(comp.code()).toContain('12');
    });

    it('syncs parameter numbers two-way between code dict and Parameters panel', () => {
      const synced = syncParamsFromCode(
        { ema_fast: 9, ema_slow: 21 },
        'class UserStrategy(BaseStrategy):\n    params = {"ema_fast": 9, "ema_slow": 12}',
      );
      expect(synced).toEqual({ ema_fast: 9, ema_slow: 12 });

      const updatedCode = syncCodeFromParams(
        'class UserStrategy(BaseStrategy):\n    params = {\n        "ema_fast": 9,\n        "ema_slow": 12,\n    }',
        { ema_fast: 5, ema_slow: 18 },
      );
      expect(updatedCode).toContain('"ema_fast": 5');
      expect(updatedCode).toContain('"ema_slow": 18');
    });
  });
});
