# Backtest Capital + Trained-Model Hybrid Decisions
**Date:** 2026-12-04 | **Status:** Done | **Footprint:** Medium

## Goal & Done Criteria
Add an initial-capital input to the backtest UI and let a backtest use a
registered RL model by name. The strategy still emits buy/sell/hold; the RL
policy weights every action variant; the highest combined weight wins.

## Non-Goals (YAGNI Fence)
- No online training during a backtest.
- The stop variant is selected/logged but execution still uses the configured
  stop policy; applying per-trade RL stops is a follow-up.
- No automatic model selection: the user supplies the model version.

## Data / Type Design
- `BacktestConfig.initial_capital` already exists; wiring from UI → API →
  orchestrator params → executor.
- `StartRunRequest.ModelVersion` → `params["model_version"]`.
- `HybridPolicy` with `strategy_weight`, `rl_weight`, `model_version`.
- `HybridDecision` (signal, action, direction, size, stop_mode, weights).
- Engine executor loads `rl_decision@version` from `ModelRegistry`.

## Approach & Trade-offs
At each bar the hybrid layer builds the same observation buckets as the RL
training env, gets Q values, softmaxes valid actions, and blends with a one-hot
strategy direction. The winner's direction/size drive execution. A missing model
fails the job loudly. Alternative (let RL fully replace the strategy) rejected:
the requested behavior is an explicit weighted blend.

## Edge Cases & Failure Modes
| # | Scenario | Expected Behaviour | Test |
|---|----------|--------------------|------|
| 1 | RL weight 0 | strategy wins | `test_strategy_weight_wins...` |
| 2 | strategy weight 0 | RL wins | `test_rl_weight_wins...` |
| 3 | flat position | sell masked | `test_mask...` |
| 4 | blend variant | highest weight variant chosen | `test_blend_picks...` |
| 5 | capital 1k vs 10k | larger capital → larger qty | `test_vectorized_capital...` |
| 6 | model missing | job fails, no silent fallback | executor code |
| 7 | no model ref | pure strategy behavior | no hybrid branch |

## Principles Check
| Principle | Applies? | Decision |
|-----------|----------|----------|
| DRY | yes | Reuses decision env action space, registry, execution simulator |
| Worst case | yes | Invalid model ref fails; mask prevents invalid actions |
| Scalability | yes | O(1) per bar; Q lookup + 27 actions |
| Performance | yes | No training in backtest path |
| Async | no | Inference-time blend |
| Fault tolerance | yes | Missing model fails loudly, not silently |
| Degradation | yes | Empty model ref = legacy strategy backtest |
| CAP | no | Single run |
| Checks | yes | pytest, ruff, mypy, Go build, Karma |

## Task Breakdown
- [x] T1: Hybrid weight/action selection.
- [x] T2: Size fraction + capital wiring through execution.
- [x] T3: Registry model loading in the engine worker.
- [x] T4: API `model_version` + UI capital/model/RL-weight fields.
- [x] T5: Tests + docs.

## Requirement Traceability
| Requirement | Verification |
|-------------|--------------|
| Add money in backtest | `test_vectorized_capital...`, UI field |
| Use trained model by name | executor `_resolve_hybrid_policy` |
| Strategy buy/sell/hold | strategy one-hot in `HybridPolicy` |
| RL weights variants | softmax(Q) + argmax blend |
| Max-weight decision | `test_blend_picks...` |

## Blast Radius, Risks & Rollback
- **Risk:** RL dominates a weak strategy -> **Mitigation:** explicit weights,
  default RL 0.5, user-visible; OOS gate still governs promotion.
- **Risk:** wrong model ref silently ignored -> **Mitigation:** job fails.
- **Rollback:** blank model version restores legacy strategy-only behavior.

## Council Outcome
Mini-council: the breaker warned that blending can hide a bad RL policy; the
compromise is explicit weights, a loud missing-model failure, and no change to
the existing OOS promotion gate. The pragmatist wanted strategy-only; the
weighted blend is the requested behavior.
