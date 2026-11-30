-- SS-021 follow-up: soft-delete strategies.
-- strategy_versions are append-only and referenced by backtests/paper deployments,
-- so deletion marks the parent strategy and hides it from lists/queries.
-- Best-strategy view filtering lives in 0018.

ALTER TABLE strategies
    ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ;

-- Allow reusing the name of a deleted strategy.
ALTER TABLE strategies DROP CONSTRAINT IF EXISTS strategies_user_id_name_key;
CREATE UNIQUE INDEX IF NOT EXISTS uq_strategies_active_name
    ON strategies (user_id, name)
    WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_strategies_active_user
    ON strategies (user_id, created_at DESC)
    WHERE deleted_at IS NULL;
