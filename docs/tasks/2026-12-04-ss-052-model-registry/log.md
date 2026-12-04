# Implementation Log: SS-052 — Model Registry

## T1: Schema / migration
- Added `db/migrations/0021_model_registry.up.sql` and `.down.sql` with the
  registry table, one-active partial index and audit table.

## T2: Artifact writer
- Added `engine/ml/registry.py`: content-addressed artifact copy, SHA-256
  checksum, JSON index, atomic replace, append-only audit log, secret/PII key
  rejection.

## T3: Loader + A/B
- Version-pinned `load` verifies checksum and supports confidence-model, stop
  model and RL-policy payloads. `ABRouter` hashes the request key.

## T4: CLI
- Added `engine/ml/registry_cli.py` with `register`, `list`, `promote`,
  `rollback`, `diff`.

## T5: Verification
- `cd engine && .venv/bin/ruff check .` -> All checks passed.
- `cd engine && .venv/bin/mypy .` -> no issues (102 files).
- `cd engine && .venv/bin/pytest -q` -> 213 passed, 2 skipped.
- New registry suite: 8 passed.
- Migration SQL: `UNVERIFIED IN RUNTIME` (no local Postgres/migrate in this
  environment); the file follows the existing migration shape.

## Plan check
Matches plan. Review fix: annotated the polymorphic loaded model as `Any` so the
confidence/stop/RL branches type-check, and removed an unused checksum helper.
