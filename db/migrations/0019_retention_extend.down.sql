-- SS-035 rollback: restore the original 0004 retention policies.

SELECT remove_retention_policy('candles_1m', if_exists => true);
SELECT remove_retention_policy('candles_1s', if_exists => true);

SELECT add_retention_policy('candles_1m', INTERVAL '30 days');
SELECT add_retention_policy('candles_1s', INTERVAL '7 days');
