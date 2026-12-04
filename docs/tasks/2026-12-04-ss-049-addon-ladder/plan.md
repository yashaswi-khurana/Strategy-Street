# SS-049 — Optional Bounded Add-On Ladder + Risk-of-Ruin
**Date:** 2026-12-04 | **Status:** Done | **Footprint:** Medium

## Goal & Done Criteria
Offer a disabled-by-default averaging-down fallback that can never become an
unbounded martingale. Done when steps/exposure are capped, hard/time stops close
the ladder, worst-case loss is reported, Monte Carlo P(ruin) is deterministic,
and unbounded doubling configs are rejected.

## Non-Goals (YAGNI Fence)
- Not the primary exit policy (SS-056); add-ons require an external validity
  callback and are denied when it is absent.
- No RL (SS-050), UI (SS-053).
- No unbounded step count or multiplier.

## Data / Type Design
- `AddOnPolicy`: enabled, trigger (`drop_pct`/`atr_multiple`), max steps,
  capped multiplier, total-exposure cap, time stop, hard stop, validity callback.
- `AddOnContext` / `AddOnDecision`.
- `WorstCaseLoss` and `RiskOfRuinReport`.
- `simulate_risk_of_ruin` / `risk_of_ruin_from_trades`.

## Approach & Trade-offs
The ladder adds only when the drop/ATR trigger fires, the SS-056 callback says
the thesis is valid, the step count is below `max_steps`, and adding stays under
`max_total_exposure_pct`. The portfolio integrates the policy; the first
remaining exposure and cash cap are reused. A hard stop or time stop closes the
entire position. Doubling (`size_multiplier >= 2`) and more than 5 steps are
rejected outright.

## Edge Cases & Failure Modes
| # | Scenario | Expected Behaviour | Test |
|---|----------|--------------------|------|
| 1 | doubles without cap | validation error | `test_uncapped_martingale_is_rejected` |
| 2 | max steps reached | no further add | `test_add_on_stops_at_max_steps_in_portfolio` |
| 3 | exposure cap reached | add denied | `test_evaluate_respects_steps_trigger_and_exposure` |
| 4 | hard stop hit | whole ladder closes | `test_hard_stop_closes_whole_ladder` |
| 5 | time stop | whole ladder closes | `test_time_stop_closes_whole_ladder` |
| 6 | no stop policy | add denied | `test_no_stop_policy_denies_add_on` |
| 7 | default config | no add-ons at all | `test_ladder_disabled_by_default` |
| 8 | Monte Carlo repeat | identical report | `test_risk_of_ruin_is_deterministic` |
| 9 | property | exposure never exceeds cap | `test_exposure_property_never_exceeds_cap` |

## Principles Check
| Principle | Applies? | Decision |
|-----------|----------|----------|
| DRY | yes | Reuses portfolio cash/exposure caps and charge/fill helpers |
| Worst case | yes | Bounded steps/multiplier/exposure; hard stop + risk-of-ruin preview |
| Scalability | yes | Per-position O(1) add check; Monte Carlo vectorised |
| Performance | yes | NumPy paths for simulations; fixed 5k default |
| Async | no | Offline tooling |
| Fault tolerance | yes | Missing validity callback denies the add |
| Degradation | yes | Disabled by default; safe no-op |
| CAP | no | Single-process simulation |
| Checks | yes | pytest, ruff, mypy |

## Task Breakdown
- [x] T1: Policy + validation, reject martingale configs.
- [x] T2: Portfolio integration (steps, exposure, hard/time stops).
- [x] T3: Risk-of-ruin Monte Carlo + worst-case loss.
- [x] T4: Tests and docs.

## Requirement Traceability
| Requirement | Verification |
|-------------|--------------|
| Steps/exposure bounded | max-step and property tests |
| Hard/time stop | portfolio tests |
| Worst-case loss | `test_worst_case_loss_is_bounded` |
| P(ruin) per capital | `test_risk_of_ruin_is_deterministic` |
| Martingale rejected | `test_uncapped_martingale_is_rejected` |
| Determinism | same-seed report equality |
| Disabled by default | default + no-add test |

## Blast Radius, Risks & Rollback
- **Risk:** averaging down changes the loss distribution and can still ruin an
  account -> **Mitigation:** disabled by default, bounded steps/exposure, hard
  stop, pre-run worst-case report, P(ruin) report.
- **Risk:** add-on accounting bugs -> **Mitigation:** margin is accumulated on
  each add and final cash/equity are re-snapshotted after end-of-test close.
- **Rollback:** default policy is disabled; existing runs unaffected.

## Council Outcome
Mini-council: the breaker argued the only safe version is reporting risk without
executing add-ons. We kept execution but made it opt-in, bounded, stop-validated
and unable to run without an explicit validity callback; the risk-of-ruin report
is always available. If the bounds cannot be honored, the policy refuses to add.
