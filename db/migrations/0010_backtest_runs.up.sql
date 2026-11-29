-- SS-022: Backtest Orchestration & Run Lifecycle

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_type WHERE typname = 'backtest_run_status') THEN
        CREATE TYPE backtest_run_status AS ENUM (
            'QUEUED',
            'RUNNING',
            'COMPLETED',
            'COMPLETED_WITH_ERRORS',
            'FAILED',
            'CANCELLED'
        );
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS backtest_runs (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id             TEXT NOT NULL DEFAULT 'dev-user',
    strategy_version_id UUID NOT NULL REFERENCES strategy_versions(id) ON DELETE RESTRICT,
    timeframe           TEXT NOT NULL,
    range_from          TIMESTAMPTZ NOT NULL,
    range_to            TIMESTAMPTZ NOT NULL,
    universe_filter     JSONB NOT NULL DEFAULT '{}'::jsonb,
    status              backtest_run_status NOT NULL DEFAULT 'QUEUED',
    total_stocks        INTEGER NOT NULL DEFAULT 0 CHECK (total_stocks >= 0),
    completed_stocks    INTEGER NOT NULL DEFAULT 0 CHECK (completed_stocks >= 0),
    failed_stocks       INTEGER NOT NULL DEFAULT 0 CHECK (failed_stocks >= 0),
    params_json         JSONB NOT NULL DEFAULT '{}'::jsonb,
    rules_version       TEXT NOT NULL DEFAULT '',
    cost_config_version TEXT NOT NULL DEFAULT 'v1',
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at          TIMESTAMPTZ,
    finished_at         TIMESTAMPTZ,
    last_heartbeat_at   TIMESTAMPTZ,
    error               TEXT NOT NULL DEFAULT '',
    cancel_requested    BOOLEAN NOT NULL DEFAULT FALSE
);

CREATE INDEX IF NOT EXISTS idx_backtest_runs_version_created
    ON backtest_runs (strategy_version_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_backtest_runs_created
    ON backtest_runs (created_at DESC);

CREATE INDEX IF NOT EXISTS idx_backtest_runs_idempotent
    ON backtest_runs (strategy_version_id, timeframe, range_from, range_to)
    WHERE status IN ('COMPLETED', 'COMPLETED_WITH_ERRORS');

CREATE INDEX IF NOT EXISTS idx_backtest_runs_running
    ON backtest_runs (last_heartbeat_at)
    WHERE status = 'RUNNING';
