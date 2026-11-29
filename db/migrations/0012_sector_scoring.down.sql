DROP INDEX IF EXISTS idx_mv_best_strategy_lookup;
DROP MATERIALIZED VIEW IF EXISTS mv_best_strategy_per_stock;
DROP INDEX IF EXISTS idx_bsm_stock_tf_score;
ALTER TABLE backtest_stock_metrics
    DROP COLUMN IF EXISTS insufficient_data,
    DROP COLUMN IF EXISTS composite_score;
ALTER TABLE backtest_sector_summary
    DROP COLUMN IF EXISTS score_breakdown,
    DROP COLUMN IF EXISTS scoring_meta,
    DROP COLUMN IF EXISTS net_pnl,
    DROP COLUMN IF EXISTS avg_max_drawdown_pct,
    DROP COLUMN IF EXISTS avg_profit_factor,
    DROP COLUMN IF EXISTS insufficient_data,
    DROP COLUMN IF EXISTS rank;
