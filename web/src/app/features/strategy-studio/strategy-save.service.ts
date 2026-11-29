import { HttpClient, HttpContext, HttpErrorResponse } from '@angular/common/http';
import { Injectable, inject } from '@angular/core';
import { Observable, catchError, map, of, throwError } from 'rxjs';

import { SKIP_ERROR_TOAST } from '../../core/api/api.tokens';
import { CreateStrategyResponse } from '../../core/api/generated/models/create-strategy-response';
import { CreateVersionResponse } from '../../core/api/generated/models/create-version-response';
import { Strategy } from '../../core/api/generated/models/strategy';
import { TemplateResponse } from '../../core/api/generated/models/template-response';
import { StrategyParams } from './params-editor.component';

export interface SaveStrategyInput {
  strategyId: string | null;
  expectedCurrentVersion: number | null;
  name: string;
  description: string;
  code: string;
  params: StrategyParams;
}

export interface SaveStrategyOutcome {
  kind: 'created' | 'version_created' | 'idempotent' | 'conflict';
  strategyId: string;
  versionId: string;
  versionNumber: number;
  message: string;
}

@Injectable({ providedIn: 'root' })
export class StrategySaveService {
  private readonly http = inject(HttpClient);

  loadTemplate(): Observable<string> {
    return this.http
      .get<TemplateResponse>('/api/v1/strategies/template', {
        context: new HttpContext().set(SKIP_ERROR_TOAST, true),
      })
      .pipe(
        map((res) => res.python_code),
        catchError(() =>
          of(
            `from sdk.base_strategy import BaseStrategy, Signal\nimport pandas as pd\n\nclass UserStrategy(BaseStrategy):\n    params = {"ema_fast": 9, "ema_slow": 21}\n    plot_overlays = ["ema_fast", "ema_slow"]\n    plot_subcharts = []\n\n    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:\n        out = df.copy()\n        out["ema_fast"] = out["close"].ewm(span=self.params["ema_fast"]).mean()\n        out["ema_slow"] = out["close"].ewm(span=self.params["ema_slow"]).mean()\n        out["signal"] = Signal.HOLD\n        out.loc[out["ema_fast"] > out["ema_slow"], "signal"] = Signal.BUY\n        out.loc[out["ema_fast"] < out["ema_slow"], "signal"] = Signal.SELL\n        return out\n`,
          ),
        ),
      );
  }

  loadStrategy(id: string): Observable<Strategy> {
    return this.http.get<Strategy>(
      `/api/v1/strategies/${encodeURIComponent(id)}?include_versions=true`,
    );
  }

  save(input: SaveStrategyInput): Observable<SaveStrategyOutcome> {
    if (!input.strategyId) {
      return this.http
        .post<CreateStrategyResponse>('/api/v1/strategies', {
          name: input.name.trim(),
          description: input.description.trim(),
          python_code: input.code,
          parameters: input.params,
        })
        .pipe(
          map((res) => ({
            kind: 'created' as const,
            strategyId: res.strategy_id,
            versionId: res.version_id,
            versionNumber: res.version_number,
            message: `Saved strategy (v${res.version_number}).`,
          })),
        );
    }

    const headers: Record<string, string> = {};
    if (input.expectedCurrentVersion !== null) {
      headers['X-Expected-Version'] = String(input.expectedCurrentVersion);
    }

    return this.http
      .post<CreateVersionResponse>(
        `/api/v1/strategies/${encodeURIComponent(input.strategyId)}/versions`,
        {
          python_code: input.code,
          parameters: input.params,
          ...(input.expectedCurrentVersion !== null
            ? { expected_current_version: input.expectedCurrentVersion }
            : {}),
        },
        { headers },
      )
      .pipe(
        map((res) => {
          if (res.idempotent) {
            return {
              kind: 'idempotent' as const,
              strategyId: res.strategy_id,
              versionId: res.version_id,
              versionNumber: res.version_number,
              message: `No changes to code — identical code (v${res.version_number}).`,
            };
          }
          return {
            kind: 'version_created' as const,
            strategyId: res.strategy_id,
            versionId: res.version_id,
            versionNumber: res.version_number,
            message: `Saved new immutable version v${res.version_number}.`,
          };
        }),
        catchError((err: unknown) => {
          if (err instanceof HttpErrorResponse && err.status === 409) {
            const body = err.error as Record<string, unknown> | null;
            const errorObj = body?.['error'] as Record<string, unknown> | undefined;
            const details = errorObj?.['details'] as Record<string, unknown> | undefined;
            const serverVer = Number(details?.['current_version'] ?? 0);
            return of<SaveStrategyOutcome>({
              kind: 'conflict',
              strategyId: input.strategyId ?? '',
              versionId: '',
              versionNumber: serverVer,
              message:
                serverVer > 0
                  ? `Someone else saved a newer version (server is at v${serverVer}). Reload before overwriting.`
                  : 'Someone else saved a newer version. Reload before overwriting.',
            });
          }
          return throwError(() => err);
        }),
      );
  }
}
