-- Record truncated-history start and per-stock failure reasons on backtest metrics.
ALTER TABLE backtest_stock_metrics
    ADD COLUMN IF NOT EXISTS data_from TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS error TEXT NOT NULL DEFAULT '';
