-- SS-023: Backtest Results Persistence & Query API

ALTER TABLE backtest_runs
    ADD COLUMN IF NOT EXISTS finalised_at TIMESTAMPTZ;

CREATE TABLE IF NOT EXISTS backtest_stock_metrics (
    id                  BIGSERIAL PRIMARY KEY,
    backtest_run_id     UUID NOT NULL REFERENCES backtest_runs(id) ON DELETE CASCADE,
    stock_id            INTEGER NOT NULL REFERENCES stocks(id) ON DELETE RESTRICT,
    sector_id           INTEGER REFERENCES sectors(id) ON DELETE SET NULL,
    timeframe           TEXT NOT NULL,
    params_json         JSONB NOT NULL DEFAULT '{}'::jsonb,
    rules_version       TEXT NOT NULL DEFAULT '',
    cost_config_version TEXT NOT NULL DEFAULT 'v1',
    total_trades        INTEGER NOT NULL DEFAULT 0,
    win_rate_pct        DOUBLE PRECISION NOT NULL DEFAULT 0,
    net_pnl             DOUBLE PRECISION NOT NULL DEFAULT 0,
    return_pct          DOUBLE PRECISION NOT NULL DEFAULT 0,
    profit_factor       DOUBLE PRECISION NOT NULL DEFAULT 0,
    sharpe_ratio        DOUBLE PRECISION NOT NULL DEFAULT 0,
    sortino_ratio       DOUBLE PRECISION NOT NULL DEFAULT 0,
    calmar_ratio        DOUBLE PRECISION NOT NULL DEFAULT 0,
    max_drawdown_pct    DOUBLE PRECISION NOT NULL DEFAULT 0,
    expectancy          DOUBLE PRECISION NOT NULL DEFAULT 0,
    cagr                DOUBLE PRECISION NOT NULL DEFAULT 0,
    avg_holding_period  DOUBLE PRECISION NOT NULL DEFAULT 0,
    trades_uri          TEXT NOT NULL DEFAULT '',
    equity_uri          TEXT NOT NULL DEFAULT '',
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (backtest_run_id, stock_id)
);

CREATE INDEX IF NOT EXISTS idx_bsm_run_net_pnl
    ON backtest_stock_metrics (backtest_run_id, net_pnl DESC, stock_id DESC);

CREATE INDEX IF NOT EXISTS idx_bsm_run_sharpe
    ON backtest_stock_metrics (backtest_run_id, sharpe_ratio DESC, stock_id DESC);

CREATE INDEX IF NOT EXISTS idx_bsm_run_return
    ON backtest_stock_metrics (backtest_run_id, return_pct DESC, stock_id DESC);

CREATE INDEX IF NOT EXISTS idx_bsm_run_win_rate
    ON backtest_stock_metrics (backtest_run_id, win_rate_pct DESC, stock_id DESC);

CREATE INDEX IF NOT EXISTS idx_bsm_run_sector
    ON backtest_stock_metrics (backtest_run_id, sector_id);

CREATE INDEX IF NOT EXISTS idx_bsm_stock_tf
    ON backtest_stock_metrics (stock_id, timeframe);

CREATE TABLE IF NOT EXISTS backtest_sector_summary (
    id               BIGSERIAL PRIMARY KEY,
    backtest_run_id  UUID NOT NULL REFERENCES backtest_runs(id) ON DELETE CASCADE,
    sector_id        INTEGER REFERENCES sectors(id) ON DELETE SET NULL,
    stock_count      INTEGER NOT NULL DEFAULT 0,
    trade_count      INTEGER NOT NULL DEFAULT 0,
    avg_win_rate_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
    avg_return_pct   DOUBLE PRECISION NOT NULL DEFAULT 0,
    median_sharpe    DOUBLE PRECISION NOT NULL DEFAULT 0,
    best_stock_id    INTEGER REFERENCES stocks(id) ON DELETE SET NULL,
    composite_score  DOUBLE PRECISION NOT NULL DEFAULT 0,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE NULLS NOT DISTINCT (backtest_run_id, sector_id)
);

CREATE INDEX IF NOT EXISTS idx_bss_run_score
    ON backtest_sector_summary (backtest_run_id, composite_score DESC);
