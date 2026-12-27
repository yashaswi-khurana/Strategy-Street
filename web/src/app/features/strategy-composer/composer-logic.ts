export type SignalValue = 1 | 0 | -1;
export type RulePreset = 'and' | 'or' | 'majority' | 'custom';

export const SIGNAL_VALUES: readonly SignalValue[] = [1, 0, -1];
export const MAX_COMPOSER_COMPONENTS = 3;

export type ComposerParamValue = number | string | boolean;

export interface ComposerComponent {
  version_id: string;
  name: string;
  version_number?: number;
  params?: Record<string, ComposerParamValue>;
}

export interface ComposerRule {
  inputs: SignalValue[];
  output: SignalValue;
}

export interface ComposerLayout {
  strategy_nodes?: Array<{ index: number; x: number; y: number }>;
  combine?: { x: number; y: number };
}

export interface ComposerSpec {
  version: 1;
  components: ComposerComponent[];
  rules: ComposerRule[];
  layout?: ComposerLayout;
}

export type RuleMap = Record<string, SignalValue>;

export const COMPOSITE_PLACEHOLDER_CODE = `from sdk.base_strategy import BaseStrategy
import pandas as pd


class CompositeStrategy(BaseStrategy):
    """Composite strategy built in the visual strategy builder."""

    params = {}

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        raise NotImplementedError(
            "Composite strategies are assembled by the engine from composite_spec."
        )
`;

export function isComposerParamValue(
  value: unknown,
): value is ComposerParamValue {
  return (
    typeof value === 'string' ||
    typeof value === 'boolean' ||
    (typeof value === 'number' && Number.isFinite(value))
  );
}

/** Keep only scalar strategy parameter values accepted by the editor. */
export function sanitizeComponentParams(
  raw: unknown,
): Record<string, ComposerParamValue> {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {};
  const out: Record<string, ComposerParamValue> = {};
  for (const [key, value] of Object.entries(raw as Record<string, unknown>)) {
    if (isComposerParamValue(value)) out[key] = value;
  }
  return out;
}

export function editableVersionParams(
  raw: unknown,
): Record<string, ComposerParamValue> {
  const params = sanitizeComponentParams(raw);
  delete params['composite_spec'];
  return params;
}

export function signalLabel(value: number): 'BUY' | 'HOLD' | 'SELL' {
  if (value > 0) return 'BUY';
  if (value < 0) return 'SELL';
  return 'HOLD';
}

export function isSignalValue(value: unknown): value is SignalValue {
  return value === 1 || value === 0 || value === -1;
}

export function ruleKey(inputs: readonly number[]): string {
  return inputs.join(',');
}

export function allPermutations(count: number): SignalValue[][] {
  if (count <= 0) return [[]];
  let rows: SignalValue[][] = [[]];
  for (let i = 0; i < count; i++) {
    const next: SignalValue[][] = [];
    for (const row of rows) {
      for (const value of SIGNAL_VALUES) {
        next.push([...row, value]);
      }
    }
    rows = next;
  }
  return rows;
}

export function presetRuleOutput(
  inputs: readonly SignalValue[],
  preset: Exclude<RulePreset, 'custom'>,
): SignalValue {
  if (preset === 'and') {
    if (inputs.every((v) => v === 1)) return 1;
    if (inputs.every((v) => v === -1)) return -1;
    return 0;
  }
  if (preset === 'or') {
    if (inputs.some((v) => v === 1)) return 1;
    if (inputs.some((v) => v === -1)) return -1;
    return 0;
  }
  const buys = inputs.filter((v) => v === 1).length;
  const sells = inputs.filter((v) => v === -1).length;
  if (buys * 2 > inputs.length) return 1;
  if (sells * 2 > inputs.length) return -1;
  return 0;
}

/**
 * Rebuild the full permutation table for a component count. Existing row outputs
 * are preserved when they still exist, otherwise the preset decides the default.
 */
export function buildRuleMap(
  count: number,
  preset: RulePreset,
  existing: RuleMap = {},
): RuleMap {
  if (count <= 0) return {};
  const effectivePreset = preset === 'custom' ? 'and' : preset;
  const next: RuleMap = {};
  for (const inputs of allPermutations(count)) {
    const key = ruleKey(inputs);
    next[key] = key in existing ? existing[key]! : presetRuleOutput(inputs, effectivePreset);
  }
  return next;
}

export function detectPreset(count: number, rules: RuleMap): RulePreset {
  for (const preset of ['and', 'or', 'majority'] as const) {
    const defaults = buildRuleMap(count, preset);
    if (
      allPermutations(count).every(
        (inputs) =>
          (rules[ruleKey(inputs)] ?? 0) === defaults[ruleKey(inputs)],
      )
    ) {
      return preset;
    }
  }
  return 'custom';
}

export function rulesFromMap(count: number, rules: RuleMap): ComposerRule[] {
  return allPermutations(count).map((inputs) => ({
    inputs,
    output: rules[ruleKey(inputs)] ?? 0,
  }));
}

export function ruleMapFromRules(rules: readonly ComposerRule[]): RuleMap {
  const out: RuleMap = {};
  for (const rule of rules) {
    if (rule.inputs.length === 0) continue;
    out[ruleKey(rule.inputs)] = rule.output;
  }
  return out;
}

export function buildCompositeSpec(
  components: readonly ComposerComponent[],
  rules: RuleMap,
  layout?: ComposerLayout,
): ComposerSpec {
  if (components.length < 2) {
    throw new Error('Connect at least two strategies to build a composite strategy.');
  }
  if (components.length > MAX_COMPOSER_COMPONENTS) {
    throw new Error(
      `A combiner accepts at most ${MAX_COMPOSER_COMPONENTS} strategies. Save this one and drag it in as a component to chain more.`,
    );
  }
  return {
    version: 1,
    components: components.map((c) => ({
      version_id: c.version_id,
      name: c.name,
      ...(c.version_number !== undefined ? { version_number: c.version_number } : {}),
      ...(c.params && Object.keys(c.params).length > 0
        ? { params: { ...c.params } }
        : {}),
    })),
    rules: rulesFromMap(components.length, rules),
    ...(layout ? { layout } : {}),
  };
}

export function parseCompositeSpec(raw: unknown): ComposerSpec | null {
  let payload: unknown = raw;
  if (typeof raw === 'string') {
    try {
      payload = JSON.parse(raw);
    } catch {
      return null;
    }
  }
  if (!payload || typeof payload !== 'object') return null;
  const obj = payload as Record<string, unknown>;
  if (!Array.isArray(obj['components'])) return null;
  const components: ComposerComponent[] = [];
  for (const item of obj['components']) {
    if (!item || typeof item !== 'object') return null;
    const comp = item as Record<string, unknown>;
    if (typeof comp['version_id'] !== 'string' || !comp['version_id']) return null;
    const versionNumber = comp['version_number'];
    let params: Record<string, ComposerParamValue> = {};
    if (comp['params'] !== undefined) {
      const rawParams = comp['params'];
      if (
        !rawParams ||
        typeof rawParams !== 'object' ||
        Array.isArray(rawParams)
      ) {
        return null;
      }
      params = {};
      const entries = Object.entries(rawParams as Record<string, unknown>);
      if (entries.length > 32) return null;
      for (const [key, value] of entries) {
        if (!key.trim() || !isComposerParamValue(value)) return null;
        params[key] = value;
      }
    }
    components.push({
      version_id: comp['version_id'],
      name: typeof comp['name'] === 'string' ? comp['name'] : '',
      ...(typeof versionNumber === 'number' && Number.isFinite(versionNumber)
        ? { version_number: versionNumber }
        : {}),
      ...(Object.keys(params).length > 0 ? { params } : {}),
    });
  }
  if (components.length === 0) return null;
  const rawRules = Array.isArray(obj['rules']) ? obj['rules'] : [];
  const rules: ComposerRule[] = [];
  for (const item of rawRules) {
    if (!item || typeof item !== 'object') continue;
    const rule = item as Record<string, unknown>;
    if (!Array.isArray(rule['inputs'])) continue;
    if (!rule['inputs'].every((v) => isSignalValue(v))) continue;
    if (!isSignalValue(rule['output'])) continue;
    rules.push({
      inputs: rule['inputs'] as SignalValue[],
      output: rule['output'] as SignalValue,
    });
  }
  const layout =
    obj['layout'] && typeof obj['layout'] === 'object'
      ? (obj['layout'] as ComposerLayout)
      : undefined;
  return { version: 1, components, rules, ...(layout ? { layout } : {}) };
}
