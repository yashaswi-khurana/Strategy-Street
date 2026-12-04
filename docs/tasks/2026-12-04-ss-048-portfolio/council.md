# Council Record: SS-048 — Capital-Aware Portfolio Backtest
**Checkpoint:** Code  **Mode:** Simulated (single agent, isolated written passes)  **Rounds:** 1

## Brief
Model a basket with shared capital, max slots, intraday vs long-term rules, and
per-symbol attribution. Cash must never go negative; results deterministic.

## Round 1
### Pragmatist — changes-needed
- [major] Reusing the single-stock simulator per symbol then averaging is less
  code, but it cannot share cash. Rejected; one portfolio loop is justified.
- [minor] DCA is optional; recorded as a limitation rather than half-built.

### Architect — approve
- Separate portfolio module, reuses costs/metrics/fill helpers. API params merge
  into existing run params instead of a schema migration.

### Breaker — changes-needed
- [major] Leverage could make a gap loss exceed the margin and drive cash
  negative. Mitigated by defaulting leverage to 1x, debiting margin, and adding
  a final cash invariant; leverage is flagged as a margin model.
- [minor] `max_positions` excess signals are skipped and counted.

### Operator — approve
- O(bars × symbols), no unbounded result growth beyond bars × symbols; artifact
  size is capped by `max_result_bytes`.

### Maintainer — approve with nit
- [nit] Allocation weights were initially not normalized for the equal policy;
  caught by the max-position test and fixed to `1/n`.

## Decision
- **Chosen:** shared-cash portfolio loop with normalized allocations.
- **Dissent logged:** none.
- **Deferred:** dedicated Go portfolio job/aggregation over the per-stock queue.
