# SS-048 — Capital-Aware Portfolio Backtest
**Date:** 2026-12-04 | **Status:** Done | **Footprint:** Large

## Goal & Done Criteria
Backtest a symbol basket against one shared cash account with max positions,
mode-specific rules and portfolio-level metrics. Done when cash never goes
negative, exposure and slots are hard limits, intraday squares off at session
end, long-term holds across sessions, and results are deterministic.

## Non-Goals (YAGNI Fence)
- No add-down ladder (SS-049), RL (SS-050), F&O (SS-054).
- No DCA implementation: recorded as `dca_not_modeled` (the issue marks it
  optional).
- No new DB schema; API portfolio params are merged into existing run params.

## Data / Type Design
- `PortfolioConfig`: mode, capital, max positions, allocation, exposure,
  MIS leverage, holding period, lag, costs.
- `PortfolioTrade` + `SymbolAttribution` + `PortfolioResult`.
- `PORTFOLIO_RESULT_SCHEMA` with `validate_portfolio_result_schema`.
- Aligned master timestamp union; missing bars are non-tradable but
  forward-filled for mark-to-market.

## Approach & Trade-offs
One event loop over the union of timestamps. Signals from bar `t` execute at
`t+1` open. Entries allocate `equity * max_exposure` by equal/inverse-vol/
confidence weights. Intraday margin is `notional / mis_leverage`; cash is
debited by margin and entry charges, so cash stays non-negative. Session close
closes all intraday positions at the close and discards overnight signals.
Alternative (average per-stock results) rejected: it cannot model shared cash.

## Edge Cases & Failure Modes
| # | Scenario | Expected Behaviour | Test |
|---|----------|--------------------|------|
| 1 | More signals than slots | first N enter, rest skipped + counted | `test_max_positions_limits_entries_and_records_skips` |
| 2 | Unaffordable price | no trade, `unaffordable_orders` | `test_unaffordable_orders_are_rejected` |
| 3 | Intraday session end | all positions closed at close | `test_intraday_squares_off_at_session_close` |
| 4 | Weekend gap | long-term position survives | `test_long_term_holds_across_weekend` |
| 5 | Missing bar for one symbol | non-tradable, MTM uses last close | covered by aligned loop |
| 6 | Confidence allocation | weights normalized; missing conf = 1.0 | `test_allocation_policies_differ_deterministically` |
| 7 | Cash conservation | cash >= 0 every bar | `test_cash_never_negative_and_exposure_capped` |
| 8 | Repeat run | identical JSON | `test_same_inputs_produce_identical_result` |

## Principles Check
| Principle | Applies? | Decision |
|-----------|----------|----------|
| DRY | yes | Reuses costs, metrics, market calendar, fill/charge helpers |
| Worst case | yes | Hard cash/exposure/slot caps; rejected unaffordable orders |
| Scalability | yes | O(bars × symbols) loop; allocation is O(symbols) |
| Performance | yes | NumPy arrays per symbol, no per-bar DataFrame copies |
| Async | no | Offline backtest |
| Fault tolerance | yes | Invariant checks raise on negative cash/open positions |
| Degradation | yes | Missing confidence defaults to 1.0; missing bars skipped |
| CAP | no | Single-process simulation |
| Checks | yes | pytest, ruff, mypy, go test (package) |

## Task Breakdown
- [x] T1: Portfolio config, types and schema.
- [x] T2: Shared-cash event loop with max positions/exposure.
- [x] T3: Mode presets and allocation policies.
- [x] T4: Metrics, attribution and artifact.
- [x] T5: API portfolio param validation/forwarding.
- [x] T6: Tests and docs.

## Requirement Traceability
| Requirement | Verification |
|-------------|--------------|
| Cash/exposure caps | `test_cash_never_negative_and_exposure_capped` |
| Max positions | `test_max_positions_limits_entries_and_records_skips` |
| Intraday square-off | `test_intraday_squares_off_at_session_close` |
| Long-term holding | `test_long_term_holds_across_weekend` |
| Metrics/attribution | schema + attribution test |
| Determinism | `test_same_inputs_produce_identical_result` |

## Blast Radius, Risks & Rollback
- **Risk:** new execution model diverges from single-stock semantics ->
  **Mitigation:** shares fill/charge/metrics helpers; separate module.
- **Risk:** leverage loss exceeds margin on a gap -> **Mitigation:** leverage
  defaults to 1; margin model recorded as a limitation.
- **Rollback:** additive module; existing engines untouched.

## Council Outcome
Mini-council: the simplest alternative (fan-out then average) was rejected
because it cannot model shared capital. The breaker's main concern (negative
cash) is handled by debiting margin before entry and asserting the invariant.
