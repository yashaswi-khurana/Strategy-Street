-- SS-024: Sector Composite Scoring, Leaderboard & Best-Strategy-Per-Stock

ALTER TABLE backtest_sector_summary
    ADD COLUMN IF NOT EXISTS rank                INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS insufficient_data   BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS avg_profit_factor   DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS avg_max_drawdown_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS net_pnl             DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS scoring_meta        JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS score_breakdown     JSONB NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE backtest_stock_metrics
    ADD COLUMN IF NOT EXISTS composite_score   DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS insufficient_data BOOLEAN NOT NULL DEFAULT FALSE;

CREATE INDEX IF NOT EXISTS idx_bsm_stock_tf_score
    ON backtest_stock_metrics (stock_id, timeframe, composite_score DESC);

CREATE TABLE IF NOT EXISTS paper_deployments (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    strategy_version_id UUID NOT NULL REFERENCES strategy_versions(id) ON DELETE RESTRICT,
    stock_id            INTEGER NOT NULL REFERENCES stocks(id) ON DELETE RESTRICT,
    timeframe           TEXT NOT NULL,
    initial_capital     DOUBLE PRECISION NOT NULL DEFAULT 100000,
    current_equity      DOUBLE PRECISION NOT NULL DEFAULT 100000,
    status              TEXT NOT NULL DEFAULT 'ACTIVE',
    win_rate_pct        DOUBLE PRECISION NOT NULL DEFAULT 0,
    total_trades        INTEGER NOT NULL DEFAULT 0,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE MATERIALIZED VIEW IF NOT EXISTS mv_best_strategy_per_stock AS
SELECT DISTINCT ON (m.stock_id, m.timeframe, sv.strategy_id)
    m.stock_id,
    st.symbol,
    m.timeframe,
    sv.strategy_id::text         AS strategy_id,
    s.name                       AS strategy_name,
    sv.id::text                  AS strategy_version_id,
    sv.version_number,
    m.backtest_run_id::text      AS backtest_run_id,
    m.composite_score,
    m.win_rate_pct,
    m.sharpe_ratio,
    m.profit_factor,
    m.net_pnl,
    m.return_pct,
    m.max_drawdown_pct,
    m.total_trades,
    m.insufficient_data,
    pd.win_rate_pct              AS live_paper_win_rate_pct,
    pd.status                    AS paper_status
FROM backtest_stock_metrics m
JOIN backtest_runs r ON r.id = m.backtest_run_id AND r.finalised_at IS NOT NULL
JOIN strategy_versions sv ON sv.id = r.strategy_version_id
JOIN strategies s ON s.id = sv.strategy_id
JOIN stocks st ON st.id = m.stock_id
LEFT JOIN LATERAL (
    SELECT p.win_rate_pct, p.status
    FROM paper_deployments p
    WHERE p.strategy_version_id = sv.id
      AND p.stock_id = m.stock_id
      AND p.timeframe = m.timeframe
    ORDER BY p.created_at DESC
    LIMIT 1
) pd ON TRUE
ORDER BY m.stock_id, m.timeframe, sv.strategy_id, m.composite_score DESC, m.sharpe_ratio DESC;

CREATE INDEX IF NOT EXISTS idx_mv_best_strategy_lookup
    ON mv_best_strategy_per_stock (stock_id, timeframe, composite_score DESC);
