# SS-054 — F&O Derivatives Data Foundation
**Date:** 2026-12-04 | **Status:** Done (data foundation) | **Footprint:** Medium

## Goal & Done Criteria
Resolve futures/options contracts by underlying/expiry/strike/type, expose the
expiry calendar, use lot/tick size for sizing, and enforce an indicative margin
in backtests without changing equity behavior.

## Non-Goals (YAGNI Fence)
- No live vendor fetch or live execution.
- No expired-contract ingestion; it is plan-gated and documented.
- No equity behavior change; existing segments/tests untouched.

## Data / Type Design
- `DerivativeContract`: key, underlying, expiry, kind (FUT/CE/PE), strike,
  option type, lot, tick, segment.
- `ContractMaster`: `expiries`, `futures`, `options`, `resolve`.
- `MarginModel`: futures %, options %, minimum; `required_margin`, `enforce`,
  `leverage`.
- `round_to_lot`, `round_to_tick`, `affordable_lots`, `floor_quantity`.
- SQL: `derivative_contracts`, `expiry_calendar`, `option_chain_snapshots`,
  `margin_rules`.

## Approach & Trade-offs
Parse Upstox-style records defensively (string/epoch expiry, numeric strings),
ignore equity rows, and resolve deterministically (sorted instrument key).
Margin is an explicit indicative model, not exchange SPAN, with the limitation
documented. Alternative (waiting for live vendor integration) rejected because
the data foundation and sizing/margin contracts are independently testable.

## Edge Cases & Failure Modes
| # | Scenario | Expected Behaviour | Test |
|---|----------|--------------------|------|
| 1 | equity row in master | ignored | `test_parse_ignores_equity...` |
| 2 | missing option strike/type | validation error | `test_contract_validation...` |
| 3 | unresolved strike | `DerivativeError` | `test_unresolved_contract_raises` |
| 4 | quantity not a lot | floor to whole lots | `test_lot_and_tick_rounding` |
| 5 | margin exceeds capital | `InsufficientMargin` | `test_margin_enforcement...` |
| 6 | options margin only premium | uses underlying risk | `test_options_margin...` |
| 7 | F&O cost segment | configured | `test_fno_cost_segments...` |

## Principles Check
| Principle | Applies? | Decision |
|-----------|----------|----------|
| DRY | yes | Reuses Segment/money and one contract model per language |
| Worst case | yes | Defensive parsing, margin enforcement, lot rounding |
| Scalability | yes | O(contracts) resolution; DB lookup index |
| Performance | yes | Pure parsing/resolution; no per-tick work |
| Async | no | Metadata foundation |
| Fault tolerance | yes | Unresolved contract/margin fail closed |
| Degradation | yes | Equity paths untouched |
| CAP | no | Single metadata store |
| Checks | yes | pytest, ruff, mypy, go test/build, migration DDL |

## Task Breakdown
- [x] T1: Instrument parser + schema.
- [x] T2: Expiry/strike/type resolution.
- [x] T3: Margin + lot/tick sizing.
- [x] T4: F&O cost segments.
- [x] T5: Tests + docs.

## Requirement Traceability
| Requirement | Verification |
|-------------|--------------|
| Resolve futures/options | Python/Go resolution tests |
| Lot/tick sizing | rounding tests |
| Margin enforced | enforcement test |
| Expired-contract gating | documented limitation |
| Equity unchanged | existing cost/backtest suites |

## Blast Radius, Risks & Rollback
- **Risk:** indicative margin mistaken for exchange SPAN -> **Mitigation:** name
  and docs state "indicative"; margin rules table has a note.
- **Risk:** equity cost config affected -> **Mitigation:** additive segments;
  existing tests pass.
- **Rollback:** additive tables/module/enum values; equity default unchanged.

## Council Outcome
Mini-council: the breaker's red line is pretending an indicative margin is
broker SPAN; the model is explicitly named/documented and the SQL note says
replace before live. The pragmatist wanted to defer the 10-day vendor work; the
foundation is implemented without vendor calls.
