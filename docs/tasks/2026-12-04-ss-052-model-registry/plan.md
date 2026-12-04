# SS-052 — Model Registry, Reproducibility & Online/Offline Parity
**Date:** 2026-12-04 | **Status:** Done | **Footprint:** Medium

## Goal & Done Criteria
Pin every model version to its dataset hash, feature version, code commit,
hyperparameters, metrics and artifact checksum; allow atomic promote/rollback,
deterministic inference, A/B routing and fail-closed corruption handling.

## Non-Goals (YAGNI Fence)
- No training (SS-046/SS-050), no UI (SS-053).
- No MLflow dependency: a JSON index + content-addressed artifacts is enough
  for local single-user deployments; the Postgres migration mirrors the fields.
- No secret/PII storage.

## Data / Type Design
- `ModelVersion`: model id, version, stage, dataset hash, feature version, commit,
  hyperparameters, metrics, artifact URI, checksum, created timestamp.
- `ModelRegistry`: register/get/list/active/promote/rollback/diff/load.
- `ABRouter`: deterministic hash bucket for two versions.
- `LoadedModel`: verified artifact + typed inference bundle.
- SQL: `model_registry` + `model_registry_audit` with a partial unique index for
  one active version per model.

## Approach & Trade-offs
The file registry writes its index atomically (temp + `os.replace`) and copies
artifacts under `registry/artifacts/{sha}.json`; loading recomputes SHA-256 and
fails closed. Promote/rollback update the index atomically and append an audit
entry. A/B routing hashes the request key, so both versions can serve without
shared mutable state. Alternative (MLflow) rejected for local deployment weight.

## Edge Cases & Failure Modes
| # | Scenario | Expected Behaviour | Test |
|---|----------|--------------------|------|
| 1 | duplicate version | registration error | registry code |
| 2 | corrupt artifact | checksum error, no load | `test_corrupt_artifact_fails_closed` |
| 3 | missing artifact | clear error | `test_missing_artifact_fails_closed` |
| 4 | promote twice | old active retired atomically | `test_promote_and_rollback_are_audited` |
| 5 | rollback | latest retired becomes active | same |
| 6 | A/B key | deterministic bucket | `test_ab_routing...` |
| 7 | secret metadata | rejected | `test_secret_metadata_is_rejected` |
| 8 | cross-process | identical prediction | `test_cross_process...` |

## Principles Check
| Principle | Applies? | Decision |
|-----------|----------|----------|
| DRY | yes | Reuses model/stop/RL payload loaders and artifact hashing |
| Worst case | yes | Fail closed on missing/corrupt artifact; no secrets |
| Scalability | yes | O(versions) index; artifact content-addressed |
| Performance | yes | One checksum read at load; predictions in-process |
| Async | no | Registry operations are synchronous/local |
| Fault tolerance | yes | Atomic index replace; audit trail |
| Degradation | yes | Version pinning allows safe rollback |
| CAP | no | Single-user local registry; Postgres schema for later |
| Checks | yes | pytest, ruff, mypy |

## Task Breakdown
- [x] T1: Registry schema/migration.
- [x] T2: Artifact + manifest writer with checksums.
- [x] T3: Version-pinned loader + A/B router.
- [x] T4: Promote/rollback CLI and audit.
- [x] T5: Tests + docs.

## Requirement Traceability
| Requirement | Verification |
|-------------|--------------|
| Links to dataset/feature/commit/metrics | `test_register_and_load_predicts` |
| Same input same prediction | `test_cross_process_predictions_are_identical` |
| Atomic promote/rollback + audit | `test_promote_and_rollback_are_audited` |
| Corrupt/missing fails closed | corruption/missing tests |
| No secrets | `test_secret_metadata_is_rejected` |
| Two versions A/B | `test_ab_routing...` |

## Blast Radius, Risks & Rollback
- **Risk:** registry index corruption -> **Mitigation:** atomic writes; corrupt
  index raises `RegistryError` instead of silently resetting.
- **Risk:** artifact drift -> **Mitigation:** checksum verified on every load.
- **Rollback:** file registry is additive; SQL migration is reversible.

## Council Outcome
Mini-council: MLflow was rejected as too heavy for a single-user local install;
the Postgres schema is still provided for service deployment. The breaker's
fail-closed requirement is enforced at load time, not at registration only.
