DROP INDEX IF EXISTS idx_backtest_runs_running;
DROP INDEX IF EXISTS idx_backtest_runs_idempotent;
DROP INDEX IF EXISTS idx_backtest_runs_created;
DROP INDEX IF EXISTS idx_backtest_runs_version_created;
DROP TABLE IF EXISTS backtest_runs;
DROP TYPE IF EXISTS backtest_run_status;
