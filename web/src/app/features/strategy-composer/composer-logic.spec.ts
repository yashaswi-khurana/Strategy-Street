import {
  COMPOSITE_PLACEHOLDER_CODE,
  MAX_COMPOSER_COMPONENTS,
  allPermutations,
  buildCompositeSpec,
  buildRuleMap,
  detectPreset,
  editableVersionParams,
  parseCompositeSpec,
  presetRuleOutput,
  ruleKey,
  rulesFromMap,
  signalLabel,
} from './composer-logic';

describe('strategy composer logic', () => {
  it('enumerates every permutation of three-state signals', () => {
    const pairs = allPermutations(2);
    expect(pairs.length).toBe(9);
    expect(pairs.some((pair) => pair[0] === 1 && pair[1] === 1)).toBeTrue();
    expect(pairs.some((pair) => pair[0] === 0 && pair[1] === -1)).toBeTrue();
    expect(allPermutations(3).length).toBe(27);
  });

  it('maps the AND preset so only unanimous signals pass through', () => {
    expect(presetRuleOutput([1, 1], 'and')).toBe(1);
    expect(presetRuleOutput([-1, -1], 'and')).toBe(-1);
    expect(presetRuleOutput([1, 0], 'and')).toBe(0);
    expect(presetRuleOutput([1, -1], 'and')).toBe(0);
  });

  it('maps OR and majority presets', () => {
    expect(presetRuleOutput([1, 0], 'or')).toBe(1);
    expect(presetRuleOutput([-1, 0], 'or')).toBe(-1);
    expect(presetRuleOutput([0, 0], 'or')).toBe(0);
    expect(presetRuleOutput([1, 1, -1], 'majority')).toBe(1);
    expect(presetRuleOutput([1, 0, 0], 'majority')).toBe(0);
    expect(presetRuleOutput([-1, -1, 1], 'majority')).toBe(-1);
  });

  it('preserves existing row edits when tables are rebuilt', () => {
    const existing = { [ruleKey([1, 1])]: -1 as const };
    const rebuilt = buildRuleMap(2, 'and', existing);
    expect(rebuilt[ruleKey([1, 1])]).toBe(-1);
    expect(rebuilt[ruleKey([-1, -1])]).toBe(-1);
    expect(rebuilt[ruleKey([1, 0])]).toBe(0);
  });

  it('round-trips per-component params and rejects invalid param shapes', () => {
    const spec = buildCompositeSpec(
      [
        {
          version_id: 'v1',
          name: 'Alpha',
          params: { ema_fast: 12, use_filter: true, mode: 'intraday' },
        },
        { version_id: 'v2', name: 'Beta' },
      ],
      buildRuleMap(2, 'and'),
    );
    expect(spec.components[0]?.params).toEqual({
      ema_fast: 12,
      use_filter: true,
      mode: 'intraday',
    });
    expect(spec.components[1]?.params).toBeUndefined();

    const parsed = parseCompositeSpec(JSON.stringify(spec));
    expect(parsed?.components[0]?.params).toEqual({
      ema_fast: 12,
      use_filter: true,
      mode: 'intraday',
    });
    expect(
      parseCompositeSpec({
        version: 1,
        components: [{ version_id: 'v1', params: [] }],
        rules: [],
      }),
    ).toBeNull();
    expect(
      parseCompositeSpec({
        version: 1,
        components: [{ version_id: 'v1', params: { bad: [1] } }],
        rules: [],
      }),
    ).toBeNull();
    expect(editableVersionParams({ composite_spec: '{}', ema: 9 })).toEqual({
      ema: 9,
    });
  });

  it('builds a complete spec and round-trips it through JSON', () => {
    const rules = buildRuleMap(2, 'and');
    rules[ruleKey([1, 1])] = -1;
    const spec = buildCompositeSpec(
      [
        { version_id: 'v1', name: 'Alpha' },
        { version_id: 'v2', name: 'Beta' },
      ],
      rules,
    );
    expect(spec.rules.length).toBe(9);
    expect(spec.rules.find((r) => ruleKey(r.inputs) === '1,1')?.output).toBe(-1);
    const parsed = parseCompositeSpec(JSON.stringify(spec));
    expect(parsed?.components.map((c) => c.version_id)).toEqual(['v1', 'v2']);
    expect(parseCompositeSpec('not json')).toBeNull();
  });

  it('rejects combinations outside the component bounds', () => {
    expect(() =>
      buildCompositeSpec([{ version_id: 'v1', name: 'Only' }], buildRuleMap(1, 'and')),
    ).toThrowError(/at least two/);
    const tooMany = Array.from({ length: MAX_COMPOSER_COMPONENTS + 1 }, (_, i) => ({
      version_id: `v${i}`,
      name: `S${i}`,
    }));
    expect(() =>
      buildCompositeSpec(tooMany, buildRuleMap(tooMany.length, 'and')),
    ).toThrowError(/at most/);
  });

  it('serializes every permutation in rulesFromMap and labels states', () => {
    const rows = rulesFromMap(2, buildRuleMap(2, 'or'));
    expect(rows.length).toBe(9);
    expect(signalLabel(1)).toBe('BUY');
    expect(signalLabel(0)).toBe('HOLD');
    expect(signalLabel(-1)).toBe('SELL');
  });

  it('detects matching presets and flags edited tables as custom', () => {
    expect(detectPreset(2, buildRuleMap(2, 'and'))).toBe('and');
    expect(detectPreset(2, buildRuleMap(2, 'or'))).toBe('or');
    const edited = buildRuleMap(2, 'and');
    edited[ruleKey([1, 0])] = 1;
    expect(detectPreset(2, edited)).toBe('custom');
  });

  it('provides a valid placeholder Python strategy class', () => {
    expect(COMPOSITE_PLACEHOLDER_CODE).toContain('class CompositeStrategy(BaseStrategy)');
    expect(COMPOSITE_PLACEHOLDER_CODE).toContain('def generate_signals');
  });
});
