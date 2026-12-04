# SS-047 — Confidence-Gated Position Sizing & Risk Budget
**Date:** 2026-12-04 | **Status:** Done | **Footprint:** Medium

## Goal & Done Criteria
Scale position size with a calibrated confidence while hard-capping exposure and
per-trade risk, and skip low-conviction entries. Done when sizing is monotonic,
caps are enforced, `confidence < min_confidence` produces no trade, confidence
1.0 matches legacy sizing, and a missing provider degrades safely with a warning.

## Non-Goals (YAGNI Fence)
- No multi-stock portfolio (SS-048), add-down ladder (SS-049), RL (SS-050), UI.
- No new sizing curve beyond `linear` and `step`.
- Strategies never emit confidence; the `{-1,0,1}` contract is unchanged.

## Data / Type Design
- `SizingRule.CONFIDENCE_SCALED`.
- `BacktestConfig` additions: `min_confidence`, `max_position_pct`,
  `risk_per_trade_pct`, `stop_distance_pct`, `confidence_curve`.
- `ConfidenceContext(bar_index, timestamp, bar, history)`.
- `ConfidenceProvider` protocol with `confidence(context) -> float | None`
  implementations: static, callable, series, model-backed.

## Approach & Trade-offs
Base budget is `min(sizing_value, equity)` (FIXED_CAPITAL semantics), then:
`min(confidence * base, max_position_pct * equity, equity,
risk_per_trade_pct * equity / (price * stop_distance_pct))`.
Confidence is computed on the **signal bar** and queued with the signal, so the
existing `signal_lag_bars` guarantees no future data reaches the provider.

## Edge Cases & Failure Modes
| # | Scenario | Expected Behaviour | Test |
|---|----------|--------------------|------|
| 1 | confidence < min | no entry + limitation flag | `test_confidence_below_min_skips_trade` |
| 2 | max_position_pct small | notional <= pct * equity | `test_max_position_pct_is_a_hard_cap` |
| 3 | risk cap binds | qty <= risk budget / stop distance | `test_risk_per_trade_pct_is_a_hard_cap` |
| 4 | provider missing | legacy sizing + warning + limitation | `test_missing_provider_degrades_to_base_sizing` |
| 5 | provider returns >1 | fallback to unscaled + warning | `test_out_of_range_confidence_degrades` |
| 6 | confidence 1.0 | exact legacy trade parity | `test_full_confidence_matches_legacy_fixed_capital` |
| 7 | event-driven path | same qty as vectorized | `test_event_driven_matches_vectorized_sizing` |
| 8 | confidence 0 | no trade, no crash | property test |

## Principles Check
| Principle | Applies? | Decision |
|-----------|----------|----------|
| DRY | yes | One sizing path in `ExecutionSimulator`; both engines delegate |
| Worst case | yes | Hard caps + invalid/missing provider fallback |
| Scalability | yes | O(1) sizing per entry; no extra data copies |
| Performance | yes | Provider called only on non-zero signals at the signal bar |
| Async | no | Backtest execution is synchronous |
| Fault tolerance | yes | Missing/invalid confidence degrades with an explicit limitation |
| Degradation | yes | `confidence_provider_missing` / `confidence_invalid` recorded |
| CAP | no | Single-process backtest |
| Checks | yes | pytest + ruff + mypy |

## Task Breakdown
- [x] T1: Config + `SizingRule.CONFIDENCE_SCALED` + validation.
- [x] T2: Provider interface and implementations.
- [x] T3: Risk-budget sizing in the shared simulator.
- [x] T4: Inject providers into vectorized and event-driven engines.
- [x] T5: Tests, engine README, task docs.

## Requirement Traceability
| Requirement | Verification |
|-------------|--------------|
| Monotonic, capped sizing | `test_size_is_non_decreasing_with_confidence`, cap tests |
| Skip low confidence | `test_confidence_below_min_skips_trade` |
| Baseline parity | `test_full_confidence_matches_legacy_fixed_capital` |
| Safe degradation | `test_missing_provider_degrades_to_base_sizing` |
| Both engines | `test_event_driven_matches_vectorized_sizing` |

## Blast Radius, Risks & Rollback
- **Risk:** breaking legacy sizing -> **Mitigation:** legacy branches untouched;
  parity test.
- **Risk:** confidence lookahead -> **Mitigation:** confidence is queued with the
  signal, not read at the execution bar.
- **Rollback:** config defaults keep every existing run on its old rule.

## Council Outcome
Mini-council: simplest alternative (fixed sizing) loses because the issue
requires conviction scaling. Risk of an unbounded size is the worst case, so
the risk and position caps are hard `min()` operations, not clamps after the
fact.
