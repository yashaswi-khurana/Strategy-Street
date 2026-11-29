-- SS-021: Strategy CRUD + Immutable Versioning

CREATE TABLE IF NOT EXISTS strategies (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id         TEXT NOT NULL,
    name            TEXT NOT NULL,
    description     TEXT NOT NULL DEFAULT '',
    current_version INTEGER NOT NULL DEFAULT 1 CHECK (current_version >= 1),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id, name)
);

CREATE INDEX IF NOT EXISTS idx_strategies_user_id ON strategies (user_id, created_at DESC);

CREATE TABLE IF NOT EXISTS strategy_versions (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    strategy_id     UUID NOT NULL REFERENCES strategies(id) ON DELETE RESTRICT,
    version_number  INTEGER NOT NULL CHECK (version_number >= 1),
    python_code     TEXT NOT NULL,
    parameters_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    ast_hash        TEXT NOT NULL,
    rules_version   TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (strategy_id, version_number),
    UNIQUE (strategy_id, ast_hash)
);

CREATE INDEX IF NOT EXISTS idx_strategy_versions_lookup
    ON strategy_versions (strategy_id, version_number DESC);

CREATE TABLE IF NOT EXISTS strategy_version_validations (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    strategy_version_id UUID NOT NULL REFERENCES strategy_versions(id) ON DELETE RESTRICT,
    rules_version       TEXT NOT NULL,
    valid               BOOLEAN NOT NULL,
    diagnostics_json    JSONB NOT NULL DEFAULT '[]'::jsonb,
    stats_json          JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE OR REPLACE FUNCTION prevent_strategy_version_mutation()
RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'strategy_versions is append-only: % is forbidden', TG_OP;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_strategy_versions_immutable ON strategy_versions;
CREATE TRIGGER trg_strategy_versions_immutable
    BEFORE UPDATE OR DELETE ON strategy_versions
    FOR EACH ROW
    EXECUTE FUNCTION prevent_strategy_version_mutation();
