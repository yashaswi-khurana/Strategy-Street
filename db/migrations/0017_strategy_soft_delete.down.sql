-- Revert SS-021 soft-delete support for strategies.
-- Run only after 0018 has restored the unfiltered materialized view.

DROP INDEX IF EXISTS idx_strategies_active_user;
DROP INDEX IF EXISTS uq_strategies_active_name;
ALTER TABLE strategies DROP COLUMN IF EXISTS deleted_at;
ALTER TABLE strategies ADD CONSTRAINT strategies_user_id_name_key UNIQUE (user_id, name);
