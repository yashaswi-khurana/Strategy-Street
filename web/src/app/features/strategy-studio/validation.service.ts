import { HttpClient, HttpContext } from '@angular/common/http';
import { DestroyRef, Injectable, inject, signal } from '@angular/core';
import {
  Subject,
  Subscription,
  catchError,
  debounceTime,
  of,
  switchMap,
} from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { Diagnostic } from '../../core/api/generated/models/diagnostic';
import { ValidationResult } from '../../core/api/generated/models/validation-result';

export interface MonacoMarkerData {
  severity: 'error' | 'warning';
  message: string;
  startLineNumber: number;
  startColumn: number;
  endLineNumber: number;
  endColumn: number;
  code: string;
  source: string;
}

export function toMonacoMarkers(
  diagnostics: readonly Diagnostic[],
): MonacoMarkerData[] {
  return diagnostics.map((d) => {
    const line = Math.max(1, d.line || 1);
    const col = Math.max(1, d.col || 1);
    const suffix = d.suggestion ? `\nSuggestion: ${d.suggestion}` : '';
    return {
      severity: d.severity === 'warning' ? 'warning' : 'error',
      message: `[${d.rule_id}] ${d.message}${suffix}`,
      startLineNumber: line,
      startColumn: col,
      endLineNumber: line,
      endColumn: col + 12,
      code: d.rule_id,
      source: 'strategy-sdk',
    };
  });
}

@Injectable({ providedIn: 'root' })
export class ValidationService {
  private readonly http = inject(HttpClient);
  private readonly destroyRef = inject(DestroyRef);

  private readonly _diagnostics = signal<readonly Diagnostic[]>([]);
  private readonly _valid = signal<boolean>(true);
  private readonly _validating = signal<boolean>(false);
  private readonly _astHash = signal<string>('');
  private readonly _rulesVersion = signal<string>('');

  readonly diagnostics = this._diagnostics.asReadonly();
  readonly valid = this._valid.asReadonly();
  readonly validating = this._validating.asReadonly();
  readonly astHash = this._astHash.asReadonly();
  readonly rulesVersion = this._rulesVersion.asReadonly();

  private readonly debouncedCode$ = new Subject<string>();
  private debounceSub: Subscription | null = null;
  private immediateSub: Subscription | null = null;

  constructor() {
    this.debounceSub = this.debouncedCode$
      .pipe(
        debounceTime(700),
        switchMap((code) => this.executeValidate(code)),
      )
      .subscribe((res) => this.applyResult(res));

    this.destroyRef.onDestroy(() => {
      this.cancel();
      this.debounceSub?.unsubscribe();
    });
  }

  scheduleValidation(code: string): void {
    this.debouncedCode$.next(code);
  }

  validateNow(code: string): void {
    this.immediateSub?.unsubscribe();
    this._validating.set(true);
    this.immediateSub = this.executeValidate(code).subscribe((res) =>
      this.applyResult(res),
    );
  }

  cancel(): void {
    this.immediateSub?.unsubscribe();
    this.immediateSub = null;
    this._validating.set(false);
  }

  reset(): void {
    this.cancel();
    this._diagnostics.set([]);
    this._valid.set(true);
    this._astHash.set('');
  }

  private executeValidate(code: string) {
    if (!code.trim()) {
      return of<ValidationResult>({
        ast_hash: '',
        diagnostics: [],
        rules_version: '',
        valid: true,
      });
    }
    this._validating.set(true);
    return this.http
      .post<ValidationResult>(
        '/api/v1/strategies/validate',
        { python_code: code },
        { context: new HttpContext().set(SKIP_ERROR_TOAST, true) },
      )
      .pipe(
        catchError(() =>
          of<ValidationResult>({
            ast_hash: '',
            diagnostics: [],
            rules_version: '',
            valid: true,
          }),
        ),
      );
  }

  private applyResult(res: ValidationResult): void {
    this._validating.set(false);
    this._diagnostics.set(res.diagnostics ?? []);
    this._valid.set(
      res.valid && !(res.diagnostics ?? []).some((d) => d.severity === 'error'),
    );
    this._astHash.set(res.ast_hash ?? '');
    this._rulesVersion.set(res.rules_version ?? '');
  }
}
