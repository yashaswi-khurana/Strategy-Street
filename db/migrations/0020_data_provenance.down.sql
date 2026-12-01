-- SS-035 rollback: remove backtest dataset provenance columns.

ALTER TABLE backtest_stock_metrics
    DROP COLUMN IF EXISTS dataset_uri,
    DROP COLUMN IF EXISTS dataset_hash,
    DROP COLUMN IF EXISTS data_as_of,
    DROP COLUMN IF EXISTS data_source;
