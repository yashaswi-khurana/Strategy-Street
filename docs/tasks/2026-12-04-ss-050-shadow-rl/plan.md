# SS-050 — RL Environment & Offline Training (Shadow-Only)
**Date:** 2026-12-04 | **Status:** Done | **Footprint:** Large

## Goal & Done Criteria
Learn only stop management (hold/tighten/trail/partial/full) on top of the
SS-056 stop, offline and shadow-only. Done when the env is deterministic, the
shield prevents widening and negative cash, rewards include costs, and the
policy either beats fixed/ATR/probabilistic OOS or is rejected.

## Non-Goals (YAGNI Fence)
- No direction prediction, live orders, or UI.
- No RL-chosen risk appetite; SS-056 stop is a hard floor.
- Stable-Baselines3 is optional; the deterministic tabular trainer is the
  fallback so the feature works without a torch dependency.

## Data / Type Design
- `EpisodeData`: bars, base signals, SS-045 features, confidence, stop distance.
- `StopManagementEnv`: 5-tuple Gymnasium API, action masks, shield, reward.
- `RLEnvConfig`: capital, position %, max loss, tighten/trail, penalties,
  slippage, costs, max bars.
- `TabularPolicy`: discretized Q-table, deterministic seed.
- `RLReport`/`RLGateResult`: PnL, Sharpe, drawdown, stop-out rate, gate.

## Approach & Trade-offs
Episodes are purged walk-forward test folds. The shield turns invalid actions
into hold and clamps the stop to `max(current_stop, new_stop)` so it can only
tighten. The gate compares deterministic OOS shadow reports against fixed, ATR
and probabilistic-distance baselines and writes an artifact only on acceptance.
Alternative (PPO/SAC as a hard dependency) rejected for portability; the env is
SB3-compatible for a later upgrade.

## Edge Cases & Failure Modes
| # | Scenario | Expected Behaviour | Test |
|---|----------|--------------------|------|
| 1 | repeat reset/actions | identical trajectory | `test_environment_is_deterministic` |
| 2 | tighten/trail below current stop | stop unchanged (no widening) | `test_stop_never_widens_and_mask_is_explicit` |
| 3 | invalid action | shielded to hold | `test_shield_turns_invalid_action_into_hold` |
| 4 | future bars mutated | prefix unchanged | `test_future_sentinel_does_not_change_prefix` |
| 5 | full exit reward | equals equity delta (zero penalties) | `test_reward_matches_equity_delta_on_full_exit` |
| 6 | gate rejection | no artifact written | artifact consistency test |
| 7 | repeat training | same artifact hash/bytes | artifact consistency test |

## Principles Check
| Principle | Applies? | Decision |
|-----------|----------|----------|
| DRY | yes | Reuses costs, SS-045 features, SS-056 stop distance, purged splits |
| Worst case | yes | Shield clamps stop, masks actions, bounds cash/time |
| Scalability | yes | Tabular Q table; O(episode length) per update |
| Performance | yes | Small discrete state; no torch in the default path |
| Async | no | Offline training |
| Fault tolerance | yes | Invalid action → hold; rejected policy → no artifact |
| Degradation | yes | Fixed/ATR/probabilistic baselines remain valid |
| CAP | no | Single-process offline simulation |
| Checks | yes | pytest, ruff, mypy |

## Task Breakdown
- [x] T1: Env with action masking, shield, costs, slippage.
- [x] T2: Deterministic tabular training + config.
- [x] T3: OOS evaluation vs fixed/ATR/probabilistic.
- [x] T4: Artifact + promotion gate.
- [x] T5: Tests + docs.

## Requirement Traceability
| Requirement | Verification |
|-------------|--------------|
| Deterministic contract | determinism test |
| Costs/no lookahead | reward + sentinel tests |
| OOS vs baselines | gate/artifact test, `train_shadow_policy` |
| Shield | no-widen and invalid-action tests |
| Reproducible artifact | hash/bytes test |
| Direction unchanged | env only acts on exit management |

## Blast Radius, Risks & Rollback
- **Risk:** reward hacking -> **Mitigation:** costs, slippage, drawdown and
  turnover in reward; OOS gate can reject.
- **Risk:** sim-to-real gap -> **Mitigation:** shadow-only, no orders; SS-051
  will compare against paper.
- **Rollback:** no runtime path imports RL; it is offline tooling.

## Council Outcome
Mini-council: the breaker's biggest concern is a policy that widens risk to avoid
losses; the shield makes widening impossible. The pragmatist wanted no RL at
all; the compromise is offline-only, tabular by default, with a gate that can
reject. The architect accepted the Gymnasium-compatible contract for a later
PPO upgrade.
