-- SS-035: Extend raw candle retention for write-back and 5-year backtests.
--
-- The original 0004 policies kept only 30 days of 1m and 7 days of 1s data.
-- That is too short to rebuild adjusted price history after a corporate action
-- or to reproduce multi-year backtests from raw bars. Retention is widened to
-- 5 years for 1m and 5 weeks for 1s. Compression policies are intentionally
-- left untouched; only the two retention policies below change.
--
-- Drop the existing policies first so the migration is re-runnable after a
-- rollback/upgrade cycle (add_retention_policy creates a new background job).

SELECT remove_retention_policy('candles_1m', if_exists => true);
SELECT remove_retention_policy('candles_1s', if_exists => true);

-- 1825 days = 5 years of raw minute bars (backtest + write-back horizon).
SELECT add_retention_policy('candles_1m', INTERVAL '1825 days');

-- 35 days keeps high-velocity tick data bounded while covering a month of
-- replay/debug windows.
SELECT add_retention_policy('candles_1s', INTERVAL '35 days');
