-- SS-026: Deterministic Paper-Trading Engine (Bar Evaluations, Orders, Trades, Append-Only Ledger)

CREATE TABLE IF NOT EXISTS paper_bar_evaluations (
    deployment_id UUID NOT NULL REFERENCES paper_deployments(id) ON DELETE CASCADE,
    bucket_time   TIMESTAMPTZ NOT NULL,
    signal        INTEGER NOT NULL DEFAULT 0,
    status        TEXT NOT NULL CHECK (status IN ('EVALUATED', 'SKIPPED', 'TIMEOUT')),
    reason        TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (deployment_id, bucket_time)
);

CREATE TABLE IF NOT EXISTS paper_orders (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    deployment_id UUID NOT NULL REFERENCES paper_deployments(id) ON DELETE CASCADE,
    bucket_time   TIMESTAMPTZ NOT NULL,
    side          TEXT NOT NULL CHECK (side IN ('BUY', 'SELL')),
    order_type    TEXT NOT NULL CHECK (order_type IN ('MARKET', 'LIMIT', 'SL', 'SL-M')),
    tif           TEXT NOT NULL CHECK (tif IN ('DAY', 'IOC')),
    qty           INTEGER NOT NULL CHECK (qty > 0),
    limit_price   DOUBLE PRECISION,
    trigger_price DOUBLE PRECISION,
    status        TEXT NOT NULL CHECK (status IN ('PENDING', 'TRIGGERED', 'FILLED', 'REJECTED', 'CANCELLED', 'EXPIRED')),
    filled_qty    INTEGER NOT NULL DEFAULT 0 CHECK (filled_qty >= 0),
    filled_price  DOUBLE PRECISION,
    charges       DOUBLE PRECISION NOT NULL DEFAULT 0 CHECK (charges >= 0),
    reject_reason TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (deployment_id, bucket_time, side, order_type)
);

CREATE INDEX IF NOT EXISTS idx_paper_orders_resting
    ON paper_orders (deployment_id, created_at ASC)
    WHERE status IN ('PENDING', 'TRIGGERED');

CREATE TABLE IF NOT EXISTS paper_trades (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    deployment_id     UUID NOT NULL REFERENCES paper_deployments(id) ON DELETE CASCADE,
    side              TEXT NOT NULL CHECK (side IN ('BUY', 'SELL')),
    entry_time        TIMESTAMPTZ NOT NULL,
    entry_price       DOUBLE PRECISION NOT NULL,
    exit_time         TIMESTAMPTZ NOT NULL,
    exit_price        DOUBLE PRECISION NOT NULL,
    qty               INTEGER NOT NULL CHECK (qty > 0),
    gross_pnl         DOUBLE PRECISION NOT NULL,
    charges_and_taxes DOUBLE PRECISION NOT NULL,
    net_pnl           DOUBLE PRECISION NOT NULL,
    is_win            BOOLEAN NOT NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (deployment_id, entry_time, exit_time, side)
);

CREATE INDEX IF NOT EXISTS idx_paper_trades_deployment
    ON paper_trades (deployment_id, exit_time ASC);

CREATE TABLE IF NOT EXISTS paper_ledger_events (
    deployment_id UUID NOT NULL REFERENCES paper_deployments(id) ON DELETE CASCADE,
    seq           BIGINT NOT NULL CHECK (seq >= 1),
    bucket_time   TIMESTAMPTZ NOT NULL,
    event_type    TEXT NOT NULL,
    payload_json  JSONB NOT NULL DEFAULT '{}'::jsonb,
    event_hash    TEXT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (deployment_id, seq)
);

CREATE OR REPLACE FUNCTION prevent_paper_ledger_mutation()
RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'paper_ledger_events is append-only: % is forbidden', TG_OP;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_paper_ledger_immutable ON paper_ledger_events;
CREATE TRIGGER trg_paper_ledger_immutable
    BEFORE UPDATE OR DELETE ON paper_ledger_events
    FOR EACH ROW
    EXECUTE FUNCTION prevent_paper_ledger_mutation();
