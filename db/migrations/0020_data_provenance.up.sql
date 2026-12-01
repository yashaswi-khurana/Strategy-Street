-- SS-035: Record the dataset a backtest result was produced from.
--
-- data_source     provider/feed identifier (for example "upstox")
-- data_as_of      freshness of the input dataset at run time
-- dataset_hash    deterministic hash of the exact input bars used
-- dataset_uri     pointer to the archived dataset/snapshot
--
-- Existing rows predate provenance tracking and keep the empty-string defaults;
-- data_as_of stays NULL until a run is re-executed with provenance enabled.

ALTER TABLE backtest_stock_metrics
    ADD COLUMN IF NOT EXISTS data_source TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS data_as_of TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS dataset_hash TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS dataset_uri TEXT NOT NULL DEFAULT '';
