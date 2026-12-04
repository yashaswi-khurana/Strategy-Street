# Full Decision RL — Buy/Sell + Size + Stop
**Date:** 2026-12-04 | **Status:** Done | **Footprint:** Large

## Goal & Done Criteria
Extend the shadow RL stop policy into a policy that chooses **direction**
(hold/buy/sell), **size** and **stop management** together, while deterministic
safety logic still caps cash/exposure/loss and never allows a stop to widen.
Training is offline; promotion requires OOS improvement over the deterministic +
probabilistic baseline.

## Non-Goals (YAGNI Fence)
- No online/continual learning.
- No live execution; shadow/paper validation remains mandatory.
- The deterministic shield is not learned or negotiated by the agent.

## Data / Type Design
- `DecisionEnvConfig`: capital, max position %, max loss, tighten/trail, max
  bars, costs, slippage, participation cap, seed.
- `DecisionEpisodeData`: bars, SS-045 features, baseline signals, confidence,
  SS-056 stop distance.
- Action encoding: `direction (3) × size (3) × stop (3) = 27`.
- `DecisionReport`, `DecisionGate`, `DecisionTrainResult`.
- `DecisionConfig` with registry model id/version.

## Approach & Trade-offs
At each bar the agent picks an action; the shield converts invalid actions to
hold/no-op, caps buy size by remaining exposure/cash, caps sells by position,
and moves stops only upward. Reward is equity delta minus drawdown/turnover
penalties, after statutory costs and slippage. Training is a deterministic
tabular Q-learning fallback; SB3 remains an optional upgrade. Promotion
compares the RL report with the deterministic-signal + full-size + SS-056-stop
baseline on purged OOS folds.

## Edge Cases & Failure Modes
| # | Scenario | Expected Behaviour | Test |
|---|----------|--------------------|------|
| 1 | action encoding | decode/encode round trip | `test_action_encoding...` |
| 2 | buy then sell | position opens/closes, cash >= 0 | `test_buy_sell...` |
| 3 | tighten/trail | stop never decreases | `test_stop_never_widens` |
| 4 | sell when flat | action masked | `test_action_masks...` |
| 5 | random actions | cash/equity never negative | `test_cash_never_negative...` |
| 6 | repeat run | identical trajectory | `test_determinism...` |
| 7 | gate rejection | no artifact | `test_train...` |
| 8 | registry | only promoted on pass | `test_registry_integration...` |

## Principles Check
| Principle | Applies? | Decision |
|-----------|----------|----------|
| DRY | yes | Reuses TabularPolicy, costs, purged splits, registry, artifact hash |
| Worst case | yes | Cash/exposure/stop shield; gate blocks bad policies |
| Scalability | yes | 27 actions, discretized Q; O(episode length) |
| Performance | yes | No torch on default path; vectorised evaluation |
| Async | no | Offline training CLI |
| Fault tolerance | yes | Invalid action → no-op; reject → no artifact |
| Degradation | yes | Deterministic baseline remains the default policy |
| CAP | no | Offline single-process training |
| Checks | yes | pytest, ruff, mypy |

## Task Breakdown
- [x] T1: Full decision env with direction/size/stop actions + shield.
- [x] T2: Offline tabular trainer + config.
- [x] T3: OOS baseline comparison and promotion gate.
- [x] T4: Registry integration + CLI.
- [x] T5: Tests + docs.

## Requirement Traceability
| Requirement | Verification |
|-------------|--------------|
| Buy/sell decision | action encoding + buy/sell test |
| Size decision | 25/50/100% buckets + cash test |
| Stop decision | tighten/trail no-widen test |
| Probabilistic input | SS-056 stop distance + confidence in state |
| Offline learning | `train_decision_policy` / CLI |
| Promotion gate | artifact only when OOS beats baseline |

## Blast Radius, Risks & Rollback
- **Risk:** RL overfits the simulator -> **Mitigation:** purged OOS gate, shadow
  mode, no live path, deterministic baseline fallback.
- **Risk:** unsafe sizing -> **Mitigation:** shield caps; stop cannot widen.
- **Rollback:** existing SS-050 stop-only env and deterministic engines are
  unchanged; this is an additive module.

## Council Outcome
Mini-council: the breaker's core objection is that RL direction/size can
overfit and blow up; the answer is a non-negotiable shield, purged OOS gate,
paper/shadow-only promotion, and a deterministic baseline that wins by default.
The pragmatist preferred keeping RL stop-only, but the requirement explicitly
asks for direction+size, so the additive module keeps the old path intact.
