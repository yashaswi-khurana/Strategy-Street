import {
  ChangeDetectionStrategy,
  Component,
  DestroyRef,
  computed,
  inject,
  signal,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { FormsModule } from '@angular/forms';
import { ActivatedRoute } from '@angular/router';

import { UiStore } from '../../core/state/ui.store';
import { MonacoEditorComponent } from './monaco-editor.component';
import {
  ParamsEditorComponent,
  StrategyParams,
  syncCodeFromParams,
  syncParamsFromCode,
} from './params-editor.component';
import { RobustnessPanelComponent } from './robustness-panel.component';
import { RunBacktestPanelComponent } from './run-backtest-panel.component';
import { StrategySaveService } from './strategy-save.service';
import { HasUnsavedChanges } from './unsaved-changes.guard';
import { ValidationService, toMonacoMarkers } from './validation.service';

interface StudioDraft {
  name: string;
  description: string;
  code: string;
  params: StrategyParams;
}

const DRAFT_PREFIX = 'ss_strategy_draft_';

@Component({
  selector: 'app-strategy-studio',
  standalone: true,
  imports: [
    FormsModule,
    MonacoEditorComponent,
    ParamsEditorComponent,
    RobustnessPanelComponent,
    RunBacktestPanelComponent,
  ],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="studio-layout">
      <header class="page-card studio-header">
        <div class="meta-inputs">
          <label class="field">
            <span class="field-label">Strategy Name</span>
            <input
              id="strategy-name-input"
              type="text"
              class="text-input"
              [ngModel]="name()"
              (ngModelChange)="onNameChange($event)"
              placeholder="e.g. EMA Cross NIFTY50"
            />
          </label>

          <label class="field">
            <span class="field-label">Description</span>
            <input
              id="strategy-desc-input"
              type="text"
              class="text-input"
              [ngModel]="description()"
              (ngModelChange)="onDescriptionChange($event)"
              placeholder="Short description"
            />
          </label>
        </div>

        <div class="studio-actions">
          @if (currentVersion() !== null) {
            <span class="pill" data-testid="version-badge">v{{ currentVersion() }}</span>
          }
          @if (isDirty()) {
            <span class="pill" data-testid="unsaved-badge">Unsaved</span>
          }
          <button
            type="button"
            class="btn-secondary"
            (click)="insertTemplate()"
            data-testid="insert-template-btn"
          >
            Insert Template
          </button>
          <button
            type="button"
            class="btn-secondary"
            (click)="validateNow()"
            data-testid="validate-btn"
          >
            {{ validation.validating() ? 'Validating...' : 'Validate' }}
          </button>
          <button
            type="button"
            class="btn-secondary"
            [disabled]="!isDirty()"
            (click)="discardDraft()"
            data-testid="discard-draft-btn"
          >
            Discard
          </button>
          <button
            type="button"
            class="btn-primary"
            [disabled]="!canSave()"
            (click)="save()"
            data-testid="save-strategy-btn"
          >
            {{ saving() ? 'Saving...' : 'Save Version' }}
          </button>
        </div>
      </header>

      @if (statusBanner(); as banner) {
        <div
          class="status-banner"
          [attr.data-kind]="banner.kind"
          role="status"
          data-testid="studio-status-banner"
        >
          {{ banner.message }}
        </div>
      }

      <div class="studio-body">
        <div class="editor-column">
          <app-monaco-editor
            [code]="code()"
            [modelKey]="strategyId() ?? 'new'"
            [markers]="markers()"
            (codeChange)="onCodeChange($event)"
          />

          <section
            class="page-card diagnostics-panel"
            aria-label="Validation diagnostics"
            data-testid="diagnostics-panel"
          >
            <div class="diag-header">
              <h3>Diagnostics ({{ validation.diagnostics().length }})</h3>
              @if (validation.valid()) {
                <span class="diag-ok">Valid</span>
              } @else {
                <span class="diag-err">Errors present</span>
              }
            </div>

            @if (validation.diagnostics().length === 0) {
              <p class="muted">No lint diagnostics.</p>
            } @else {
              <ul class="diag-list">
                @for (d of validation.diagnostics(); track $index) {
                  <li class="diag-item" [attr.data-severity]="d.severity">
                    <span class="diag-loc">L{{ d.line }}:{{ d.col }}</span>
                    <code class="diag-rule">{{ d.rule_id }}</code>
                    <span class="diag-msg">{{ d.message }}</span>
                    @if (d.docs_url) {
                      <a
                        class="diag-link"
                        [href]="d.docs_url"
                        target="_blank"
                        rel="noopener noreferrer"
                      >
                        Docs
                      </a>
                    }
                  </li>
                }
              </ul>
            }
          </section>
        </div>

        <aside class="sidebar-column">
          <app-params-editor
            [params]="params()"
            (paramsChange)="onParamsChange($event)"
          />

          <app-run-backtest-panel
            [strategyVersionId]="currentVersionId()"
            [params]="params()"
          />

          <app-robustness-panel
            [versionId]="currentVersionId()"
            [params]="params()"
            [code]="code()"
          />
        </aside>
      </div>
    </section>
  `,
  styles: [`
    .studio-layout {
      display: flex;
      flex-direction: column;
      gap: 0.85rem;
    }
    .studio-header {
      display: flex;
      align-items: flex-end;
      justify-content: space-between;
      flex-wrap: wrap;
      gap: 0.75rem;
    }
    .meta-inputs {
      display: flex;
      gap: 0.75rem;
      flex: 1;
      min-width: 320px;
    }
    .field {
      display: flex;
      flex-direction: column;
      gap: 0.25rem;
      flex: 1;
    }
    .studio-actions {
      display: flex;
      align-items: center;
      gap: 0.5rem;
      flex-wrap: wrap;
    }
    .status-banner {
      padding: 0.55rem 0.9rem;
      border-radius: 8px;
      font-size: 0.85rem;
      background: rgba(56, 189, 248, 0.14);
      border: 1px solid var(--accent-primary);
    }
    .status-banner[data-kind='conflict'] {
      background: rgba(239, 68, 68, 0.14);
      border-color: var(--status-offline);
    }
    .studio-body {
      display: grid;
      grid-template-columns: minmax(0, 1fr) 340px;
      gap: 0.85rem;
      align-items: start;
    }
    .editor-column,
    .sidebar-column {
      display: flex;
      flex-direction: column;
      gap: 0.85rem;
    }
    .diag-header {
      display: flex;
      align-items: center;
      justify-content: space-between;
      margin-bottom: 0.5rem;
    }
    .diag-header h3 {
      margin: 0;
      font-size: 0.95rem;
    }
    .diag-ok {
      color: var(--status-live);
      font-size: 0.8rem;
      font-weight: 600;
    }
    .diag-err {
      color: var(--status-offline);
      font-size: 0.8rem;
      font-weight: 600;
    }
    .diag-list {
      list-style: none;
      margin: 0;
      padding: 0;
      display: flex;
      flex-direction: column;
      gap: 0.4rem;
    }
    .diag-item {
      display: flex;
      align-items: center;
      gap: 0.6rem;
      font-size: 0.82rem;
      padding: 0.35rem 0.5rem;
      border-radius: 6px;
      background: var(--bg-elevated);
    }
    .diag-loc {
      font-family: monospace;
      color: var(--text-secondary);
    }
    .diag-rule {
      color: var(--status-offline);
    }
    .diag-link {
      margin-left: auto;
      color: var(--accent-primary);
    }
    @media (max-width: 1280px) {
      .studio-body {
        grid-template-columns: minmax(0, 1fr) 300px;
      }
    }
  `],
})
export class StrategyStudioComponent implements HasUnsavedChanges {
  private readonly route = inject(ActivatedRoute);
  private readonly destroyRef = inject(DestroyRef);
  private readonly saveService = inject(StrategySaveService);
  private readonly uiStore = inject(UiStore);
  protected readonly validation = inject(ValidationService);

  protected readonly strategyId = signal<string | null>(null);
  protected readonly currentVersion = signal<number | null>(null);
  protected readonly currentVersionId = signal<string | null>(null);

  protected readonly name = signal<string>('');
  protected readonly description = signal<string>('');
  protected readonly code = signal<string>('');
  protected readonly params = signal<StrategyParams>({ ema_fast: 9, ema_slow: 21 });

  protected readonly isDirty = signal<boolean>(false);
  protected readonly saving = signal<boolean>(false);
  protected readonly statusBanner = signal<{ kind: string; message: string } | null>(
    null,
  );

  protected readonly markers = computed(() =>
    toMonacoMarkers(this.validation.diagnostics()),
  );
  protected readonly canSave = computed(
    () =>
      !this.saving() &&
      this.name().trim().length > 0 &&
      this.code().trim().length > 0 &&
      this.validation.valid(),
  );

  private savedSnapshot = '';
  private draftTimer: ReturnType<typeof setTimeout> | null = null;

  constructor() {
    this.route.paramMap
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe((params) => {
        this.validation.reset();
        const id = params.get('id');
        if (!id || id === 'new') {
          this.strategyId.set(null);
          this.currentVersion.set(null);
          this.currentVersionId.set(null);
          this.initNewStrategy();
        } else {
          this.strategyId.set(id);
          this.loadExistingStrategy(id);
        }
      });

    this.destroyRef.onDestroy(() => {
      this.validation.cancel();
      if (this.draftTimer !== null) {
        clearTimeout(this.draftTimer);
      }
    });
  }

  hasUnsavedChanges(): boolean {
    return this.isDirty();
  }

  protected onNameChange(val: string): void {
    this.name.set(val);
    this.markDirtyAndPersist();
  }

  protected onDescriptionChange(val: string): void {
    this.description.set(val);
    this.markDirtyAndPersist();
  }

  protected onCodeChange(val: string): void {
    this.code.set(val);
    const synced = syncParamsFromCode(this.params(), val);
    if (synced !== this.params()) {
      this.params.set(synced);
    }
    this.markDirtyAndPersist();
    this.validation.scheduleValidation(val);
  }

  protected onParamsChange(val: StrategyParams): void {
    this.params.set(val);
    const nextCode = syncCodeFromParams(this.code(), val);
    if (nextCode !== this.code()) {
      this.code.set(nextCode);
    }
    this.markDirtyAndPersist();
  }

  protected validateNow(): void {
    this.validation.validateNow(this.code());
  }

  protected insertTemplate(): void {
    this.saveService.loadTemplate().subscribe((tpl) => {
      this.code.set(tpl);
      this.markDirtyAndPersist();
      this.validation.validateNow(tpl);
    });
  }

  protected discardDraft(): void {
    this.removeDraft(this.strategyId());
    if (this.savedSnapshot) {
      const snap = JSON.parse(this.savedSnapshot) as StudioDraft;
      this.applyDraft(snap);
      this.isDirty.set(false);
    } else {
      this.initNewStrategy(true);
    }
    this.statusBanner.set({ kind: 'info', message: 'Local draft discarded.' });
  }

  protected save(): void {
    if (!this.canSave()) {
      return;
    }
    this.validation.cancel();
    this.saving.set(true);

    this.saveService
      .save({
        strategyId: this.strategyId(),
        expectedCurrentVersion: this.currentVersion(),
        name: this.name(),
        description: this.description(),
        code: this.code(),
        params: this.params(),
      })
      .subscribe({
        next: (outcome) => {
          this.saving.set(false);
          this.statusBanner.set({ kind: outcome.kind, message: outcome.message });

          if (outcome.kind === 'conflict') {
            this.uiStore.showToast({
              severity: 'error',
              code: 'VERSION_CONFLICT',
              message: outcome.message,
            });
            return;
          }

          this.strategyId.set(outcome.strategyId);
          this.currentVersion.set(outcome.versionNumber);
          this.currentVersionId.set(outcome.versionId);
          this.captureSavedSnapshot();
          this.removeDraft(outcome.strategyId);
          this.removeDraft(null);
          this.isDirty.set(false);
        },
        error: () => {
          this.saving.set(false);
        },
      });
  }

  private initNewStrategy(skipDraft = false): void {
    const draft = skipDraft ? null : this.readDraft(null);
    if (draft) {
      this.applyDraft(draft);
      this.isDirty.set(true);
      this.validation.validateNow(draft.code);
      return;
    }
    this.saveService.loadTemplate().subscribe((tpl) => {
      this.name.set('New Strategy');
      this.description.set('');
      this.code.set(tpl);
      this.params.set({ ema_fast: 9, ema_slow: 21 });
      this.captureSavedSnapshot();
      this.isDirty.set(false);
    });
  }

  private loadExistingStrategy(id: string): void {
    this.saveService.loadStrategy(id).subscribe({
      next: (strat) => {
        this.name.set(strat.name);
        this.description.set(strat.description);
        this.currentVersion.set(strat.current_version);
        const versions = strat.versions ?? [];
        const latest =
          versions.find((v) => v.version_number === strat.current_version) ??
          versions.reduce<(typeof versions)[number] | undefined>(
            (best, v) => (!best || v.version_number > best.version_number ? v : best),
            undefined,
          );
        this.currentVersionId.set(latest?.id ?? null);
        const loadedCode = latest?.python_code ?? '';
        this.code.set(loadedCode);
        this.params.set(
          syncParamsFromCode(
            (latest?.parameters as StrategyParams | undefined) ?? {},
            loadedCode,
          ),
        );
        this.captureSavedSnapshot();

        const draft = this.readDraft(id);
        if (draft) {
          this.applyDraft(draft);
          this.isDirty.set(true);
          this.validation.validateNow(draft.code);
        } else {
          this.isDirty.set(false);
        }
      },
      error: () => {
        const draft = this.readDraft(id);
        if (draft) {
          this.applyDraft(draft);
          this.isDirty.set(true);
        }
      },
    });
  }

  private applyDraft(draft: StudioDraft): void {
    this.name.set(draft.name);
    this.description.set(draft.description);
    this.code.set(draft.code);
    this.params.set(draft.params);
  }

  private captureSavedSnapshot(): void {
    this.savedSnapshot = JSON.stringify({
      name: this.name(),
      description: this.description(),
      code: this.code(),
      params: this.params(),
    });
  }

  private markDirtyAndPersist(): void {
    this.isDirty.set(true);
    if (this.draftTimer !== null) {
      clearTimeout(this.draftTimer);
    }
    this.draftTimer = setTimeout(() => {
      this.writeDraft(this.strategyId(), {
        name: this.name(),
        description: this.description(),
        code: this.code(),
        params: this.params(),
      });
    }, 300);
  }

  private draftKey(id: string | null): string {
    return `${DRAFT_PREFIX}${id ?? 'new'}`;
  }

  private readDraft(id: string | null): StudioDraft | null {
    try {
      if (typeof localStorage === 'undefined') {
        return null;
      }
      const raw = localStorage.getItem(this.draftKey(id));
      return raw ? (JSON.parse(raw) as StudioDraft) : null;
    } catch {
      return null;
    }
  }

  private writeDraft(id: string | null, draft: StudioDraft): void {
    try {
      if (typeof localStorage !== 'undefined') {
        localStorage.setItem(this.draftKey(id), JSON.stringify(draft));
      }
    } catch {
      // Ignore storage quota errors
    }
  }

  private removeDraft(id: string | null): void {
    try {
      if (typeof localStorage !== 'undefined') {
        localStorage.removeItem(this.draftKey(id));
      }
    } catch {
      // Ignore
    }
  }
}
