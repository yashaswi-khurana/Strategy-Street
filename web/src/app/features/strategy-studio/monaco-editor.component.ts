import {
  AfterViewInit,
  ChangeDetectionStrategy,
  Component,
  ElementRef,
  InjectionToken,
  OnDestroy,
  ViewChild,
  effect,
  inject,
  input,
  output,
  signal,
  untracked,
} from '@angular/core';
import type * as MonacoNS from 'monaco-editor';

import { SDK_COMPLETION_ITEMS, SdkCompletionKind } from './sdk-stubs.generated';
import { MonacoMarkerData } from './validation.service';

export type MonacoModule = typeof MonacoNS;

export const MONACO_LOADER = new InjectionToken<() => Promise<MonacoModule>>(
  'MONACO_LOADER',
  {
    providedIn: 'root',
    factory: () => () => loadMonacoFromAssets(),
  },
);

let monacoLoadPromise: Promise<MonacoModule> | null = null;

function loadMonacoFromAssets(): Promise<MonacoModule> {
  if (monacoLoadPromise) {
    return monacoLoadPromise;
  }

  monacoLoadPromise = new Promise<MonacoModule>((resolve, reject) => {
    const win = window as unknown as {
      monaco?: MonacoModule;
      require?: {
        (deps: string[], cb: () => void, errCb?: (err: unknown) => void): void;
        config?: (cfg: { paths: Record<string, string> }) => void;
      };
    };

    if (win.monaco) {
      resolve(win.monaco);
      return;
    }

    const onGotAmdLoader = () => {
      const amdRequire = win.require;
      if (!amdRequire?.config) {
        reject(new Error('Monaco AMD loader failed to initialize.'));
        return;
      }
      amdRequire.config({ paths: { vs: '/assets/monaco/vs' } });
      amdRequire(
        ['vs/editor/editor.main'],
        () => {
          if (win.monaco) {
            resolve(win.monaco);
          } else {
            reject(new Error('window.monaco not found after loading editor.main.'));
          }
        },
        (err) => reject(err),
      );
    };

    if (win.require?.config) {
      onGotAmdLoader();
      return;
    }

    const script = document.createElement('script');
    script.src = '/assets/monaco/vs/loader.js';
    script.async = true;
    script.onload = onGotAmdLoader;
    script.onerror = () => reject(new Error('Failed to load Monaco loader.js'));
    document.body.appendChild(script);
  });

  return monacoLoadPromise;
}

function mapCompletionKind(
  monaco: MonacoModule,
  kind: SdkCompletionKind,
): MonacoNS.languages.CompletionItemKind {
  switch (kind) {
    case 'Class':
      return monaco.languages.CompletionItemKind.Class;
    case 'Enum':
      return monaco.languages.CompletionItemKind.Enum;
    case 'EnumMember':
      return monaco.languages.CompletionItemKind.EnumMember;
    case 'Constant':
      return monaco.languages.CompletionItemKind.Constant;
    case 'Method':
      return monaco.languages.CompletionItemKind.Method;
    case 'Property':
      return monaco.languages.CompletionItemKind.Property;
    case 'Module':
      return monaco.languages.CompletionItemKind.Module;
  }
}

@Component({
  selector: 'app-monaco-editor',
  standalone: true,
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div
      #editorHost
      class="monaco-host"
      role="region"
      aria-label="Python strategy code editor"
      data-testid="monaco-editor-host"
    ></div>
  `,
  styles: [`
    .monaco-host {
      width: 100%;
      height: clamp(560px, calc(100vh - 250px), 900px);
      border-radius: 8px;
      overflow: hidden;
      border: 1px solid var(--border-subtle);
      background: #0b101b;
    }
  `],
})
export class MonacoEditorComponent implements AfterViewInit, OnDestroy {
  private readonly loadMonaco = inject(MONACO_LOADER);

  readonly code = input<string>('');
  readonly modelKey = input<string>('new-strategy');
  readonly markers = input<readonly MonacoMarkerData[]>([]);
  readonly codeChange = output<string>();

  @ViewChild('editorHost', { static: true })
  private hostRef!: ElementRef<HTMLElement>;

  private monaco: MonacoModule | null = null;
  private editor: MonacoNS.editor.IStandaloneCodeEditor | null = null;
  private model: MonacoNS.editor.ITextModel | null = null;
  private completionDisposable: MonacoNS.IDisposable | null = null;
  private changeSub: MonacoNS.IDisposable | null = null;

  private readonly ready = signal<boolean>(false);
  private suppressingChange = false;
  private lastMarkerSig = '';
  private lastModelKey: string | null = null;

  constructor() {
    effect(() => {
      const nextCode = this.code();
      if (!this.ready() || !this.model) {
        return;
      }
      if (this.model.getValue() !== nextCode) {
        this.suppressingChange = true;
        this.model.setValue(nextCode);
        this.suppressingChange = false;
      }
    });

    effect(() => {
      const key = this.modelKey();
      if (this.ready() && this.monaco && this.editor && key !== this.lastModelKey) {
        this.lastModelKey = key;
        this.recreateModel(key, untracked(() => this.code()));
      }
    });

    effect(() => {
      const nextMarkers = this.markers();
      if (this.ready() && this.monaco && this.model) {
        this.applyMarkers(nextMarkers);
      }
    });
  }

  async ngAfterViewInit(): Promise<void> {
    if (typeof window !== 'undefined') {
      const win = window as unknown as Record<string, unknown>;
      if (!win['MonacoEnvironment']) {
        win['MonacoEnvironment'] = {
          getWorker: () =>
            new Worker(
              URL.createObjectURL(
                new Blob(['self.onmessage = function() {}'], {
                  type: 'application/javascript',
                }),
              ),
            ),
        };
      }
    }

    const monaco = await this.loadMonaco();
    this.monaco = monaco;

    monaco.editor.defineTheme('strategy-street-dark', {
      base: 'vs-dark',
      inherit: true,
      rules: [],
      colors: {
        'editor.background': '#0b101b',
        'editorLineNumber.foreground': '#64748b',
        'editor.lineHighlightBackground': '#111827',
      },
    });

    this.completionDisposable = monaco.languages.registerCompletionItemProvider(
      'python',
      {
        provideCompletionItems: (model, position) => {
          const word = model.getWordUntilPosition(position);
          const range: MonacoNS.IRange = {
            startLineNumber: position.lineNumber,
            endLineNumber: position.lineNumber,
            startColumn: word.startColumn,
            endColumn: word.endColumn,
          };
          return {
            suggestions: SDK_COMPLETION_ITEMS.map((item) => ({
              label: item.label,
              kind: mapCompletionKind(monaco, item.kind),
              detail: item.detail,
              documentation: item.documentation,
              insertText: item.insertText,
              range,
            })),
          };
        },
      },
    );

    this.editor = monaco.editor.create(this.hostRef.nativeElement, {
      theme: 'strategy-street-dark',
      language: 'python',
      minimap: { enabled: false },
      tabSize: 4,
      insertSpaces: true,
      wordBasedSuggestions: 'off',
      automaticLayout: true,
      fontSize: 13,
      scrollBeyondLastLine: false,
    });

    const initialKey = this.modelKey();
    this.lastModelKey = initialKey;
    this.recreateModel(initialKey, this.code());
    this.ready.set(true);
    this.applyMarkers(this.markers());
  }

  ngOnDestroy(): void {
    this.ready.set(false);
    this.changeSub?.dispose();
    this.changeSub = null;
    this.completionDisposable?.dispose();
    this.completionDisposable = null;
    this.model?.dispose();
    this.model = null;
    this.editor?.dispose();
    this.editor = null;
  }

  private recreateModel(key: string, initialCode: string): void {
    if (!this.monaco || !this.editor) {
      return;
    }
    this.changeSub?.dispose();
    this.model?.dispose();
    this.lastMarkerSig = '';

    const uri = this.monaco.Uri.parse(`inmemory://strategy/${encodeURIComponent(key)}.py`);
    const existing = this.monaco.editor.getModel(uri);
    existing?.dispose();

    const model = this.monaco.editor.createModel(initialCode, 'python', uri);
    this.model = model;
    this.editor.setModel(model);

    this.changeSub = model.onDidChangeContent(() => {
      if (!this.suppressingChange) {
        this.codeChange.emit(model.getValue());
      }
    });
  }

  private applyMarkers(markers: readonly MonacoMarkerData[]): void {
    if (!this.monaco || !this.model) {
      return;
    }
    const sig = JSON.stringify(markers);
    if (sig === this.lastMarkerSig) {
      return;
    }
    this.lastMarkerSig = sig;

    const monacoMarkers: MonacoNS.editor.IMarkerData[] = markers.map((m) => ({
      severity:
        m.severity === 'warning'
          ? this.monaco!.MarkerSeverity.Warning
          : this.monaco!.MarkerSeverity.Error,
      message: m.message,
      startLineNumber: m.startLineNumber,
      startColumn: m.startColumn,
      endLineNumber: m.endLineNumber,
      endColumn: m.endColumn,
      code: m.code,
      source: m.source,
    }));

    this.monaco.editor.setModelMarkers(this.model, 'strategy-sdk', monacoMarkers);
  }
}
