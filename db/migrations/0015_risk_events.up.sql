-- SS-027: Risk Guards & Audit Events

CREATE TABLE IF NOT EXISTS risk_events (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    deployment_id UUID NOT NULL REFERENCES paper_deployments(id) ON DELETE CASCADE,
    rule          TEXT NOT NULL,
    severity      TEXT NOT NULL CHECK (severity IN ('INFO', 'WARN', 'CRITICAL')),
    action        TEXT NOT NULL CHECK (action IN ('ALLOW', 'RESIZE', 'REJECT', 'EXIT', 'KILL_SWITCH')),
    context_json  JSONB NOT NULL DEFAULT '{}'::jsonb,
    bar_ts        TIMESTAMPTZ NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_risk_events_dep_bar
    ON risk_events (deployment_id, bar_ts DESC, created_at DESC);
