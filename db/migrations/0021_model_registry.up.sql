-- SS-052 model registry. Mirrors the file-backed registry in engine/ml/registry.py.
CREATE TABLE IF NOT EXISTS model_registry (
    id              BIGSERIAL PRIMARY KEY,
    model_id        TEXT NOT NULL,
    version         TEXT NOT NULL,
    stage           TEXT NOT NULL CHECK (stage IN ('shadow', 'active', 'retired')),
    dataset_hash    TEXT NOT NULL,
    feature_version TEXT NOT NULL,
    code_commit     TEXT NOT NULL DEFAULT '',
    hyperparameters JSONB NOT NULL DEFAULT '{}'::jsonb,
    metrics         JSONB NOT NULL DEFAULT '{}'::jsonb,
    artifact_uri    TEXT NOT NULL,
    checksum        TEXT NOT NULL CHECK (length(checksum) = 64),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (model_id, version)
);

-- At most one active version per model.
CREATE UNIQUE INDEX IF NOT EXISTS model_registry_one_active
    ON model_registry (model_id)
    WHERE stage = 'active';

CREATE TABLE IF NOT EXISTS model_registry_audit (
    id         BIGSERIAL PRIMARY KEY,
    model_id   TEXT NOT NULL,
    version    TEXT NOT NULL,
    action     TEXT NOT NULL CHECK (action IN ('register', 'promote', 'rollback', 'retire')),
    stage      TEXT NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS model_registry_audit_model_idx
    ON model_registry_audit (model_id, occurred_at DESC);
