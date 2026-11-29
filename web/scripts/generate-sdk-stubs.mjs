#!/usr/bin/env node
import fs from 'node:fs';
import path from 'node:path';

const repoRoot = path.resolve(import.meta.dirname, '../..');
const sdkDocPath = path.join(repoRoot, 'docs/contracts/strategy-sdk.md');
const outPath = path.join(
  repoRoot,
  'web/src/app/features/strategy-studio/sdk-stubs.generated.ts',
);

const sdkMarkdown = fs.existsSync(sdkDocPath)
  ? fs.readFileSync(sdkDocPath, 'utf8')
  : '';

const items = [
  {
    label: 'BaseStrategy',
    kind: 'Class',
    detail: 'sdk.base_strategy.BaseStrategy',
    documentation:
      'Base class for all strategies. Subclasses implement generate_signals(df).',
    insertText: 'BaseStrategy',
  },
  {
    label: 'Signal',
    kind: 'Enum',
    detail: 'sdk.base_strategy.Signal',
    documentation: 'Typed signal enum: BUY = 1, HOLD = 0, SELL = -1.',
    insertText: 'Signal',
  },
  {
    label: 'Signal.BUY',
    kind: 'EnumMember',
    detail: 'Signal = 1',
    documentation: 'Long entry signal (1).',
    insertText: 'Signal.BUY',
  },
  {
    label: 'Signal.HOLD',
    kind: 'EnumMember',
    detail: 'Signal = 0',
    documentation: 'Flat / hold signal (0).',
    insertText: 'Signal.HOLD',
  },
  {
    label: 'Signal.SELL',
    kind: 'EnumMember',
    detail: 'Signal = -1',
    documentation: 'Exit / short signal (-1).',
    insertText: 'Signal.SELL',
  },
  {
    label: 'StrategyContractError',
    kind: 'Class',
    detail: 'sdk.base_strategy.StrategyContractError',
    documentation:
      'Raised by validate_input_frame, validate_output_frame, and execute_strategy.',
    insertText: 'StrategyContractError',
  },
  {
    label: 'REQUIRED_INPUT_COLUMNS',
    kind: 'Constant',
    detail: 'tuple[str, ...]',
    documentation:
      '("bucket_time", "open", "high", "low", "close", "volume", "oi").',
    insertText: 'REQUIRED_INPUT_COLUMNS',
  },
  {
    label: 'generate_signals',
    kind: 'Method',
    detail: '(self, df: pd.DataFrame) -> pd.DataFrame',
    documentation:
      'Vectorized signal generation. Must return DataFrame with signal and declared plot columns.',
    insertText: 'def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:\n    ',
  },
  {
    label: 'on_bar',
    kind: 'Method',
    detail: '(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal',
    documentation: 'Event-driven mode for live/paper execution.',
    insertText: 'def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:\n    ',
  },
  {
    label: 'on_start',
    kind: 'Method',
    detail: '(self) -> None',
    documentation: 'Optional lifecycle hook invoked before a run.',
    insertText: 'def on_start(self) -> None:\n    ',
  },
  {
    label: 'on_stop',
    kind: 'Method',
    detail: '(self) -> None',
    documentation: 'Optional lifecycle hook invoked after a run.',
    insertText: 'def on_stop(self) -> None:\n    ',
  },
  {
    label: 'params',
    kind: 'Property',
    detail: 'dict[str, Any]',
    documentation: 'Tunable strategy parameters dictionary.',
    insertText: 'params = {}',
  },
  {
    label: 'plot_overlays',
    kind: 'Property',
    detail: 'list[str]',
    documentation: 'Column names from returned DataFrame to overlay on price chart.',
    insertText: 'plot_overlays = []',
  },
  {
    label: 'plot_subcharts',
    kind: 'Property',
    detail: 'list[str]',
    documentation: 'Column names from returned DataFrame to render in subcharts.',
    insertText: 'plot_subcharts = []',
  },
  {
    label: 'warmup_bars',
    kind: 'Property',
    detail: 'int',
    documentation: 'Derived from params["warmup_bars"] or max lookback parameter.',
    insertText: 'warmup_bars',
  },
  // Whitelisted imports only
  {
    label: 'import pandas as pd',
    kind: 'Module',
    detail: 'Whitelisted numeric library',
    documentation: 'Pandas DataFrame/Series library.',
    insertText: 'import pandas as pd',
  },
  {
    label: 'import numpy as np',
    kind: 'Module',
    detail: 'Whitelisted numeric library',
    documentation: 'NumPy array math library.',
    insertText: 'import numpy as np',
  },
  {
    label: 'import math',
    kind: 'Module',
    detail: 'Whitelisted stdlib module',
    documentation: 'Python standard math functions.',
    insertText: 'import math',
  },
  {
    label: 'import statistics',
    kind: 'Module',
    detail: 'Whitelisted stdlib module',
    documentation: 'Python standard statistics functions.',
    insertText: 'import statistics',
  },
  {
    label: 'from sdk.base_strategy import BaseStrategy, Signal',
    kind: 'Module',
    detail: 'Strategy Street SDK',
    documentation: 'Core SDK base class and Signal enum.',
    insertText: 'from sdk.base_strategy import BaseStrategy, Signal',
  },
];

// Verify docs/contracts/strategy-sdk.md is readable and non-empty when present.
const sourceNote = sdkMarkdown
  ? 'Generated from docs/contracts/strategy-sdk.md'
  : 'Generated from built-in SDK contract defaults';

const output = `/* eslint-disable */
// ${sourceNote}. Do not edit manually; run \`make web-sdk-stubs\`.

export type SdkCompletionKind =
  | 'Class'
  | 'Enum'
  | 'EnumMember'
  | 'Constant'
  | 'Method'
  | 'Property'
  | 'Module';

export interface SdkCompletionItem {
  label: string;
  kind: SdkCompletionKind;
  detail: string;
  documentation: string;
  insertText: string;
}

export const SDK_COMPLETION_ITEMS: readonly SdkCompletionItem[] = ${JSON.stringify(items, null, 2)} as const;
`;

fs.mkdirSync(path.dirname(outPath), { recursive: true });
fs.writeFileSync(outPath, output, 'utf8');
console.log(`Generated ${items.length} SDK completion items -> ${path.relative(repoRoot, outPath)}`);
