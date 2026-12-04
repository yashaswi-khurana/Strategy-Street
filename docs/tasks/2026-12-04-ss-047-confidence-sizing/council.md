# Council Record: SS-047 — Confidence-Gated Position Sizing
**Checkpoint:** Code  **Mode:** Simulated (single agent, isolated written passes)  **Rounds:** 1

## Brief
Add conviction-aware sizing without changing the strategy contract. Hard caps:
max position, cash and per-trade risk. Missing model must not break a run.

## Round 1
### Pragmatist — approve
- One sizing implementation in `ExecutionSimulator`; both engines delegate.
  Alternative (separate sizing classes per engine) would duplicate the risk
  math and drift. Rejected.

### Architect — changes-needed
- [major] Confidence must be lagged with the signal; reading it at the
  execution bar would leak the execution bar's close. Fixed with
  `_pending_confidence` in the simulator.
- [minor] Use `sizing_value` as the base budget so confidence 1.0 matches
  `FIXED_CAPITAL`; documented.

### Breaker — changes-needed
- [major] A provider returning `NaN`/`1.5` could create absurd sizes. Fixed by
  validating `[0, 1]`, falling back to unscaled sizing, and recording
  `confidence_invalid`.
- [minor] `confidence=0` should not trade; it produces a zero budget.

### Operator — approve
- O(1) sizing, no extra bar copies; provider called only for non-zero signals.

### Maintainer — approve with nit
- [nit] The warning text says "without a provider" even when a provider
  returned `None`; both are the same safe fallback, left as one message.

## Decision
- **Chosen:** shared simulator sizing with lagged confidence.
- **Dissent logged:** none.
- **Deferred:** portfolio-level risk aggregation (SS-048).
