-- SS-025: Paper Deployment Lifecycle, Virtual Wallet & Position Sizing

CREATE TABLE IF NOT EXISTS paper_deployments (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    strategy_version_id UUID NOT NULL REFERENCES strategy_versions(id) ON DELETE RESTRICT,
    stock_id            INTEGER NOT NULL REFERENCES stocks(id) ON DELETE RESTRICT,
    timeframe           TEXT NOT NULL,
    initial_capital     DOUBLE PRECISION NOT NULL DEFAULT 100000,
    current_equity      DOUBLE PRECISION NOT NULL DEFAULT 100000,
    status              TEXT NOT NULL DEFAULT 'DRAFT',
    win_rate_pct        DOUBLE PRECISION NOT NULL DEFAULT 0,
    total_trades        INTEGER NOT NULL DEFAULT 0,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE paper_deployments
    ALTER COLUMN status SET DEFAULT 'DRAFT';

ALTER TABLE paper_deployments
    ADD COLUMN IF NOT EXISTS user_id              TEXT NOT NULL DEFAULT 'dev-user',
    ADD COLUMN IF NOT EXISTS sizing_mode          TEXT NOT NULL DEFAULT 'pct_equity',
    ADD COLUMN IF NOT EXISTS sizing_value         DOUBLE PRECISION NOT NULL DEFAULT 100,
    ADD COLUMN IF NOT EXISTS max_positions        INTEGER NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS allow_short          BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS cost_config_version  TEXT NOT NULL DEFAULT 'v1',
    ADD COLUMN IF NOT EXISTS slippage_config_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS risk_config_json     JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS activated_at         TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS paused_at            TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS killed_at            TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS kill_reason          TEXT NOT NULL DEFAULT '';

ALTER TABLE paper_deployments DROP CONSTRAINT IF EXISTS chk_paper_deployments_status;
ALTER TABLE paper_deployments
    ADD CONSTRAINT chk_paper_deployments_status
    CHECK (status IN ('DRAFT', 'ACTIVE', 'PAUSED', 'KILLED'));

ALTER TABLE paper_deployments DROP CONSTRAINT IF EXISTS chk_paper_deployments_initial_capital;
ALTER TABLE paper_deployments
    ADD CONSTRAINT chk_paper_deployments_initial_capital
    CHECK (initial_capital >= 10000);

ALTER TABLE paper_deployments DROP CONSTRAINT IF EXISTS chk_paper_deployments_sizing_mode;
ALTER TABLE paper_deployments
    ADD CONSTRAINT chk_paper_deployments_sizing_mode
    CHECK (sizing_mode IN ('fixed_capital', 'pct_equity', 'fixed_qty'));

ALTER TABLE paper_deployments DROP CONSTRAINT IF EXISTS chk_paper_deployments_sizing_value;
ALTER TABLE paper_deployments
    ADD CONSTRAINT chk_paper_deployments_sizing_value
    CHECK (sizing_value > 0);

ALTER TABLE paper_deployments DROP CONSTRAINT IF EXISTS chk_paper_deployments_max_positions;
ALTER TABLE paper_deployments
    ADD CONSTRAINT chk_paper_deployments_max_positions
    CHECK (max_positions >= 1);

CREATE UNIQUE INDEX IF NOT EXISTS idx_paper_deployments_one_active
    ON paper_deployments (strategy_version_id, stock_id, timeframe)
    WHERE status = 'ACTIVE';

CREATE INDEX IF NOT EXISTS idx_paper_deployments_user_status
    ON paper_deployments (user_id, status, created_at DESC);

CREATE OR REPLACE FUNCTION enforce_paper_deployment_transition()
RETURNS TRIGGER AS $$
BEGIN
    IF OLD.status = NEW.status THEN
        RETURN NEW;
    END IF;

    IF OLD.status = 'DRAFT' AND NEW.status IN ('ACTIVE', 'KILLED') THEN
        RETURN NEW;
    ELSIF OLD.status = 'ACTIVE' AND NEW.status IN ('PAUSED', 'KILLED') THEN
        RETURN NEW;
    ELSIF OLD.status = 'PAUSED' AND NEW.status IN ('ACTIVE', 'KILLED') THEN
        RETURN NEW;
    END IF;

    RAISE EXCEPTION 'illegal paper_deployment state transition: % -> %', OLD.status, NEW.status;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_paper_deployments_state_transition ON paper_deployments;
CREATE TRIGGER trg_paper_deployments_state_transition
    BEFORE UPDATE OF status ON paper_deployments
    FOR EACH ROW
    EXECUTE FUNCTION enforce_paper_deployment_transition();

CREATE TABLE IF NOT EXISTS paper_wallets (
    deployment_id   UUID PRIMARY KEY REFERENCES paper_deployments(id) ON DELETE CASCADE,
    initial_capital DOUBLE PRECISION NOT NULL CHECK (initial_capital >= 0),
    cash            DOUBLE PRECISION NOT NULL CHECK (cash >= 0),
    equity          DOUBLE PRECISION NOT NULL,
    realized_pnl    DOUBLE PRECISION NOT NULL DEFAULT 0,
    unrealized_pnl  DOUBLE PRECISION NOT NULL DEFAULT 0,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS paper_wallet_fills (
    deployment_id UUID NOT NULL REFERENCES paper_deployments(id) ON DELETE CASCADE,
    fill_id       TEXT NOT NULL,
    side          TEXT NOT NULL CHECK (side IN ('BUY', 'SELL')),
    qty           INTEGER NOT NULL CHECK (qty > 0),
    price         DOUBLE PRECISION NOT NULL CHECK (price > 0),
    charges       DOUBLE PRECISION NOT NULL DEFAULT 0 CHECK (charges >= 0),
    realized_pnl  DOUBLE PRECISION NOT NULL DEFAULT 0,
    applied_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (deployment_id, fill_id)
);

CREATE TABLE IF NOT EXISTS paper_positions (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    deployment_id   UUID NOT NULL REFERENCES paper_deployments(id) ON DELETE CASCADE,
    stock_id        INTEGER NOT NULL REFERENCES stocks(id) ON DELETE RESTRICT,
    side            TEXT NOT NULL CHECK (side IN ('LONG', 'SHORT')),
    qty             INTEGER NOT NULL CHECK (qty > 0),
    avg_entry_price DOUBLE PRECISION NOT NULL CHECK (avg_entry_price > 0),
    unrealized_pnl  DOUBLE PRECISION NOT NULL DEFAULT 0,
    opened_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (deployment_id, stock_id)
);
