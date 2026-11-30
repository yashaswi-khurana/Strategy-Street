-- Exclude soft-deleted strategies from the best-strategy leaderboard.

DROP MATERIALIZED VIEW IF EXISTS mv_best_strategy_per_stock;
CREATE MATERIALIZED VIEW mv_best_strategy_per_stock AS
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
JOIN strategies s ON s.id = sv.strategy_id AND s.deleted_at IS NULL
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
