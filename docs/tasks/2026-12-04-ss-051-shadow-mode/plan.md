# SS-051 — Shadow Mode & Sim-to-Real Feedback Loop
**Date:** 2026-12-04 | **Status:** Done | **Footprint:** Medium

## Goal & Done Criteria
Run the base strategy + ML/RL layer in shadow mode with no orders, record every
decision and counterfactual PnL, diff against backtest/paper, gate promotion,
export a reproducible feedback dataset and alert on calibration drift.

## Non-Goals (YAGNI Fence)
- No live execution and no UI (SS-053).
- No new order transport; shadow mode is a recorder, not an order router.
- Go paper-engine internals are reused conceptually; the shadow evaluator is
  Python so it can share the ML/RL artifacts and costs deterministically.

## Data / Type Design
- `ShadowConfig`: capital, position %, confidence floor, costs, gate thresholds.
- `ShadowDecision`: timestamp, symbol, signal, confidence, size, model version,
  counterfactual PnL, action.
- `ShadowReport`: decisions, equity, returns, net PnL, drawdown, trades, meta.
- `DiffReport`, `PromotionResult`, `DriftAlert`, `FeedbackDataset`.

## Approach & Trade-offs
A closed-bar loop records decisions and simulates counterfactual PnL with the
same statutory cost model. `orders_sent` is structurally zero and `order_sink`
is never invoked. The promotion gate is explicit and reason-bearing; drift is a
relative ECE delta. Alternative (wire directly into the Go paper engine) was
deferred because the deterministic paper engine remains the order path and
shadow must never share it.

## Edge Cases & Failure Modes
| # | Scenario | Expected Behaviour | Test |
|---|----------|--------------------|------|
| 1 | order sink passed | never called; `orders_sent=0` | `test_shadow_records_decisions_and_sends_no_orders` |
| 2 | repeat run | identical decisions/equity | `test_shadow_is_deterministic` |
| 3 | one qty divergence | report first divergence | `test_diff_reports_first_divergence` |
| 4 | identical runs | 100% match | `test_diff_matches_identical_runs` |
| 5 | no trades | gate blocks | `test_promotion_gate_blocks...` |
| 6 | bad ECE/drawdown | gate blocks with reasons | `test_promotion_gate_rejects...` |
| 7 | drift | alert + retrain | `test_calibration_drift_triggers_retrain` |
| 8 | feedback export | same hash/bytes | `test_feedback_dataset_is_reproducible` |

## Principles Check
| Principle | Applies? | Decision |
|-----------|----------|----------|
| DRY | yes | Reuses costs and DSR; shadow decisions reuse ML artifacts |
| Worst case | yes | No order sink call; gate blocks; drift alerts |
| Scalability | yes | O(bars) decision log; JSONL export |
| Performance | yes | No network/DB calls; deterministic local loop |
| Async | no | Offline evaluator |
| Fault tolerance | yes | Blocking gate with explicit reasons |
| Degradation | yes | Missing confidence defaults to 1.0; no orders |
| CAP | no | Single-process offline evaluation |
| Checks | yes | pytest, ruff, mypy; Go package build/test |

## Task Breakdown
- [x] T1: Shadow runner + decision log (no orders).
- [x] T2: Trade-by-trade diff.
- [x] T3: Promotion gate.
- [x] T4: Feedback export + drift alert.
- [x] T5: Tests + docs.

## Requirement Traceability
| Requirement | Verification |
|-------------|--------------|
| Decisions with model/confidence/counterfactual | shadow decision test |
| Diff report | divergence/match tests |
| Gate blocks | pass/fail tests |
| Drift alert | drift test |
| Never sends orders | sink assertion |
| Reproducible feedback | hash/bytes test |

## Blast Radius, Risks & Rollback
- **Risk:** shadow accidentally sends orders -> **Mitigation:** no order sink is
  invoked; `orders_sent` is always 0.
- **Risk:** counterfactual PnL diverges from backtest -> **Mitigation:** same
  statutory cost model; diff report surfaces the first divergence.
- **Rollback:** additive module, no runtime services touched.

## Council Outcome
Mini-council: the safest architecture is to keep the Go paper engine as the only
order path and make shadow a read-only evaluator. The breaker required proof of
no-order behaviour, which the sink test provides. The maintainer accepted the
Python evaluator because it shares the ML artifact and cost code.
