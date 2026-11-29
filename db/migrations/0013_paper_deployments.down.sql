DROP TABLE IF EXISTS paper_positions;
DROP TABLE IF EXISTS paper_wallet_fills;
DROP TABLE IF EXISTS paper_wallets;

DROP TRIGGER IF EXISTS trg_paper_deployments_state_transition ON paper_deployments;
DROP FUNCTION IF EXISTS enforce_paper_deployment_transition();

DROP INDEX IF EXISTS idx_paper_deployments_user_status;
DROP INDEX IF EXISTS idx_paper_deployments_one_active;

ALTER TABLE paper_deployments DROP CONSTRAINT IF EXISTS chk_paper_deployments_max_positions;
ALTER TABLE paper_deployments DROP CONSTRAINT IF EXISTS chk_paper_deployments_sizing_value;
ALTER TABLE paper_deployments DROP CONSTRAINT IF EXISTS chk_paper_deployments_sizing_mode;
ALTER TABLE paper_deployments DROP CONSTRAINT IF EXISTS chk_paper_deployments_initial_capital;
ALTER TABLE paper_deployments DROP CONSTRAINT IF EXISTS chk_paper_deployments_status;

ALTER TABLE paper_deployments
    DROP COLUMN IF EXISTS kill_reason,
    DROP COLUMN IF EXISTS killed_at,
    DROP COLUMN IF EXISTS paused_at,
    DROP COLUMN IF EXISTS activated_at,
    DROP COLUMN IF EXISTS risk_config_json,
    DROP COLUMN IF EXISTS slippage_config_json,
    DROP COLUMN IF EXISTS cost_config_version,
    DROP COLUMN IF EXISTS allow_short,
    DROP COLUMN IF EXISTS max_positions,
    DROP COLUMN IF EXISTS sizing_value,
    DROP COLUMN IF EXISTS sizing_mode,
    DROP COLUMN IF EXISTS user_id;

ALTER TABLE paper_deployments
    ALTER COLUMN status SET DEFAULT 'ACTIVE';
