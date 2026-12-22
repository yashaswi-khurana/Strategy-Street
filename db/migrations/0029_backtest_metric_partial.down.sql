ALTER TABLE backtest_stock_metrics
    DROP COLUMN IF EXISTS error,
    DROP COLUMN IF EXISTS data_from;
