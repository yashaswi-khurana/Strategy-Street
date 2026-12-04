# SS-056 — Probabilistic Stop Policy (MAE/MFE + Calibrated Quantiles)
**Date:** 2026-12-04 | **Status:** Done | **Footprint:** Large

## Goal & Done Criteria
Derive the stop distance from a calibrated MAE distribution instead of a raw
model price, hard-cap it by the user's max loss, make gaps explicit, and compare
against fixed/ATR OOS. Done when calibrated, explainable, gap-aware,
reproducible, and accepted only if it beats the baselines.

## Non-Goals (YAGNI Fence)
- No RL stop management (SS-050), add-down ladder (SS-049), UI (SS-053).
- No neural network: LightGBM quantile is the baseline.
- No live execution.

## Data / Type Design
- `StopModelConfig`: risk quantile, max loss, quantile set, stop grid,
  calibration fraction, risk aversion, seed.
- `StopRiskModel`: per-quantile LightGBM model strings, conformal residuals,
  coverage, P(stop), expected shortfall, utility grid, top features.
- `StopRecommendation`: price, distance, P(stop), ES, max loss, top features.
- `StopPolicy`: `FixedPctStop`, `ATRStop`, `ProbabilisticStop`.
- `StopComparison`: OOS rows + promotion decision.

## Approach & Trade-offs
Quantile LightGBM predicts MAE magnitude; conformal residuals calibrate the
chosen quantile. A candidate grid is scored with a synthetic stop return and
risk-aversion penalty under P(stop) and max-loss constraints. The execution
simulator checks the stop intrabar and fills a gap through the stop at the open.
Alternative (raw NN stop price) rejected: not auditable/calibrated.

## Edge Cases & Failure Modes
| # | Scenario | Expected Behaviour | Test |
|---|----------|--------------------|------|
| 1 | model wants wider stop | clipped to max loss | `test_stop_model_calibration_and_cap` |
| 2 | fixed/ATR beyond cap | clipped | `test_fixed_and_atr_stops_are_hard_capped` |
| 3 | gap through stop | fill at open | `test_gap_through_stop_fills_at_open` |
| 4 | future bars mutated | ATR at/before cut unchanged | `test_atr_series_is_causal` |
| 5 | probabilistic loses OOS | rejected by report | `test_stop_comparison_reports_and_gates` |
| 6 | repeat train | same artifact hash/bytes | `test_stop_artifact_is_reproducible` |
| 7 | no context at inference | fallback to max-loss cap | policy code |

## Principles Check
| Principle | Applies? | Decision |
|-----------|----------|----------|
| DRY | yes | Reuses SS-045 features, SS-046 artifact hashing, cost/fill helpers |
| Worst case | yes | Hard max-loss cap; gap fill at open; no guaranteed fills |
| Scalability | yes | Grid evaluation O(grid × rows); 20-point grid |
| Performance | yes | LightGBM single-thread deterministic; batch fits |
| Async | no | Offline training/eval |
| Fault tolerance | yes | Missing context returns the hard cap; no widening |
| Degradation | yes | ATR/fixed fallbacks remain valid stop policies |
| CAP | no | Single-process backtest |
| Checks | yes | pytest, ruff, mypy |

## Task Breakdown
- [x] T1: Quantile/conformal stop model with calibration.
- [x] T2: Stop policy interface + fixed/ATR/probabilistic.
- [x] T3: Execution integration (hard cap, gap fill, stop-out rate).
- [x] T4: Fixed vs ATR vs probabilistic OOS comparison gate.
- [x] T5: Explainability + artifact + tests + docs.

## Requirement Traceability
| Requirement | Verification |
|-------------|--------------|
| Calibrated MAE quantile | coverage metric + calibration test |
| P(stop) | recommendation field + test |
| Hard max loss | cap tests |
| Gap/slippage | `test_gap_through_stop_fills_at_open` |
| Beats OOS or rejected | `test_stop_comparison_reports_and_gates` |
| Explainability | recommendation fields + top features test |
| Reproducibility | artifact hash test |

## Blast Radius, Risks & Rollback
- **Risk:** stop model widens risk -> **Mitigation:** engine enforces
  `policy.max_loss_pct` after every recommendation.
- **Risk:** a stop is assumed to fill -> **Mitigation:** gap fills at the open,
  slippage via `fill_price`, stop-out rate reported.
- **Rollback:** stop policy defaults to `None`; fixed/ATR remain available.

## Council Outcome
Mini-council: the breaker's main concern is risk widening; the cap is applied in
the policy *and* the engine. The operator's concern is overfitting the stop to
the sample; the comparison gate rejects the model when it does not beat fixed/ATR.
