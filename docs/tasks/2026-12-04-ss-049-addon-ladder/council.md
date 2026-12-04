# Council Record: SS-049 — Guarded Add-On Ladder
**Checkpoint:** Code  **Mode:** Simulated (single agent, isolated written passes)  **Rounds:** 1

## Brief
Make "buy more when it drops" safe or keep it off. Bound steps, multiplier,
exposure, time and hard stop; require the SS-056 stop policy; report risk of
ruin before a run.

## Round 1
### Pragmatist — changes-needed
- [major] The simplest safe option is to ship only the risk-of-ruin report and
  no execution. Compromise: execution is disabled by default, denies itself
  without a validity callback, and is bounded in four independent ways.

### Architect — approve
- Policy is a pure decision object; portfolio owns cash/exposure integration.
  SS-056 plugs in via `validity_check` without a hard dependency.

### Breaker — changes-needed
- [major] A doubling ladder is martingale even with finite steps; reject
  `size_multiplier >= 2` and cap steps at 5.
- [major] An add debited margin but did not accumulate it, understating equity
  and overstating exit cash. Fixed.
- [minor] End-of-test close did not update the final cash/equity snapshot. Fixed.

### Operator — approve
- Vectorised Monte Carlo with a fixed seed; bounded default 5k paths.

### Maintainer — approve with nit
- [nit] The ladder is not the primary exit; docs state SS-056 remains primary.

## Decision
- **Chosen:** opt-in, stop-validated, four-way-bounded ladder + risk report.
- **Dissent logged:** Breaker preferred report-only; revisit if any real run
  needs add-ons without an SS-056 validity signal.
