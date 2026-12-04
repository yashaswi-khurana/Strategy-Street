# Council Record: SS-046 — Calibrated Confidence Model & Overfitting Gate
**Checkpoint:** Code  **Mode:** Simulated (single agent, isolated written passes)  **Rounds:** 1

## Brief
Goal: calibrated `P(profitable trade)` plus a promotion gate. Constraints: SS-045
dataset contract, purged walk-forward, deterministic artifacts, no RL/sizing/UI.
Open questions: is the gate rejecting honestly? Can artifact serialization fail?

## Round 1: Independent reviews

### Pragmatist — changes-needed
- [minor] A separate gate module plus calibration module is justified (both are
  unit-testable), but MAPIE and a neural net were correctly dropped.
- Alternative: calibration only, no gate. Rejected: the issue requires promotion
  refusal, and ECE alone cannot detect multiple-testing overfit.

### Architect — changes-needed
- [major] `ModelConfig.to_dict()` includes `version`, but `ModelConfig` has no
  such field; `from_payload` would raise on every artifact load. Fixed by
  filtering config keys through `dataclasses.fields`.
- [minor] PBO trials are decision thresholds, not models. Acceptable because the
  threshold is the only free parameter left at promotion time; documented.

### Breaker — changes-needed
- [major] `GateResult.mintrl` can be `inf`; `json.dumps(allow_nan=False)` would
  crash artifact writing when MinTRL is disabled. Fixed: non-finite MinTRL is
  serialized as `null`.
- [minor] Hand-rolled AUC mishandles tied scores. Fixed by using scikit-learn.

### Operator — approve
- One artifact write, atomic temp-file replace, 256 MiB cap, single-threaded
  deterministic LightGBM. Rejected models write nothing, so no partial state.

### Maintainer — approve with nit
- [nit] `predict_proba` re-parses the LightGBM booster on every call. At the
  measured batch size this is well under the 10 ms/signal budget; leaving it
  simple rather than caching mutable state inside a frozen contract.

## Decision matrix
| Option | Correctness | Simplicity | Reversibility | Fit | Maintainability |
|---|---|---|---|---|---|
| Chosen (calibration + gate + artifact) | high | medium | high | high | good |
| Calibration only | low (no overfit gate) | high | high | low | good |
| Pure-NumPy models | medium | low | high | medium | poor |

## Decision
- **Chosen:** chosen design after the two blocker-level serialization/correctness
  fixes above.
- **Dissent logged:** none blocking.
- **Deferred:** cache the parsed booster only if profiling shows a real hotspot;
  a model registry is SS-052.
