-- SS-028: Rolling Paper Deployment Stats & Keyset Pagination Index

CREATE TABLE IF NOT EXISTS paper_deployment_stats (
    deployment_id      UUID PRIMARY KEY REFERENCES paper_deployments(id) ON DELETE CASCADE,
    total_trades       INTEGER NOT NULL DEFAULT 0,
    wins               INTEGER NOT NULL DEFAULT 0,
    losses             INTEGER NOT NULL DEFAULT 0,
    win_rate_pct       DOUBLE PRECISION NOT NULL DEFAULT 0,
    gross_profit       DOUBLE PRECISION NOT NULL DEFAULT 0,
    gross_loss         DOUBLE PRECISION NOT NULL DEFAULT 0,
    profit_factor      DOUBLE PRECISION NOT NULL DEFAULT 0,
    peak_equity        DOUBLE PRECISION NOT NULL DEFAULT 0,
    max_drawdown_pct   DOUBLE PRECISION NOT NULL DEFAULT 0,
    total_holding_secs BIGINT NOT NULL DEFAULT 0,
    avg_holding_secs   BIGINT NOT NULL DEFAULT 0,
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_paper_trades_keyset
    ON paper_trades (deployment_id, exit_time DESC, id DESC);
