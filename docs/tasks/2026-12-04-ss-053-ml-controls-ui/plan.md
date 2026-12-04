# SS-053 — Strategy Studio ML Controls & Calibration Dashboard
**Date:** 2026-12-04 | **Status:** Done | **Footprint:** Medium

## Goal & Done Criteria
Let a user configure the ML layer in Strategy Studio, validate/persist the config,
show baseline-vs-ML, calibration, stop and risk-of-ruin, and explain chart
markers by confidence.

## Non-Goals (YAGNI Fence)
- No model training, execution, or F&O UI.
- No new chart library or design system.
- The component consumes typed `MlResults` from the parent/API rather than
  inventing a new backend endpoint.

## Data / Type Design
- `MlConfig`: mode, capital, max positions, confidence threshold, sizing, stop,
  add-on enable/steps/exposure, model version.
- `MlResults`: baseline/ML metrics, confidence buckets, reliability points,
  stop explanation, stop calibration, risk-of-ruin map, worst-case loss.
- `TradeMarker` extended with confidence, calibrated probability, expected
  value, stop price/distance, P(stop), max loss.
- `validateMlConfig`, `confidenceColor`, `markerTooltip`.

## Approach & Trade-offs
A standalone `app-ml-controls` component is added to the studio sidebar. Signals
hold form state; `computed` validates and blocks save; saved configs are
versioned in localStorage. Results are rendered from a typed input so the same
component works with the API or tests. Chart markers use a red→green confidence
gradient and an explainability tooltip.

## Edge Cases & Failure Modes
| # | Scenario | Expected Behaviour | Test |
|---|----------|--------------------|------|
| 1 | empty model version | save disabled + error | `requires a model version...` |
| 2 | invalid capital/confidence | validation errors | `validateMlConfig` tests |
| 3 | add-on steps > 5 / exposure > 1 | validation errors | add-on test |
| 4 | no results | empty state | `shows an empty state...` |
| 5 | low vs high confidence marker | distinct colors | `chart-confidence.spec` |
| 6 | marker tooltip | includes P(win), stop, P(stop), max loss | chart test |

## Principles Check
| Principle | Applies? | Decision |
|-----------|----------|----------|
| DRY | yes | Shared `TradeMarker` model; one validation function |
| Worst case | yes | Validation blocks invalid submits; empty/error states |
| Scalability | yes | Pure client-side rendering; no new network loops |
| Performance | yes | OnPush, computed signals |
| Async | no | Form/UI only |
| Fault tolerance | yes | localStorage guarded; empty results safe |
| Degradation | yes | New optional marker fields; legacy markers unchanged |
| CAP | no | Client UI |
| Checks | yes | tsc app/spec, Karma, production build |

## Task Breakdown
- [x] T1: Config form + validation + persistence.
- [x] T2: Results panels (comparison, buckets, reliability, stop, risk).
- [x] T3: Chart confidence styling + tooltip.
- [x] T4: Studio integration + tests + build.

## Requirement Traceability
| Requirement | Verification |
|-------------|--------------|
| Configurable + saved version | save test |
| Baseline vs ML | results render test |
| Reliability/buckets | results render test |
| Risk-of-ruin + stop | results render test |
| Chart confidence/tooltip | `chart-confidence.spec` |
| Invalid configs blocked | validation tests |

## Blast Radius, Risks & Rollback
- **Risk:** breaking existing chart tooltip -> **Mitigation:** legacy marker format
  preserved; full chart spec suite passes.
- **Risk:** invalid config submitted -> **Mitigation:** save disabled.
- **Rollback:** component is additive; chart fields are optional.

## Council Outcome
Mini-council: the simplest approach is a standalone controls component fed by a
typed results input, instead of a new page/route. The breaker required keeping
legacy marker behavior; the chart suite regression test guards it.
