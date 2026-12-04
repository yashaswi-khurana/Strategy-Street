-- SS-055: append-only order audit ledger. Every order intent and outcome must
-- be recorded, whether it was allowed or rejected by the live gate.
CREATE TABLE IF NOT EXISTS order_audit (
    id              BIGSERIAL PRIMARY KEY,
    client_order_id TEXT NOT NULL,
    symbol          TEXT NOT NULL,
    side            TEXT NOT NULL,
    quantity        INTEGER NOT NULL,
    price           NUMERIC(18,4) NOT NULL,
    algo_id         TEXT NOT NULL DEFAULT '',
    strategy_id     TEXT NOT NULL DEFAULT '',
    allowed         BOOLEAN NOT NULL,
    reason          TEXT NOT NULL DEFAULT '',
    result_status   TEXT NOT NULL DEFAULT '',
    result_json     JSONB NOT NULL DEFAULT '{}'::jsonb,
    occurred_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS order_audit_client_order_idx
    ON order_audit (client_order_id);

CREATE INDEX IF NOT EXISTS order_audit_occurred_idx
    ON order_audit (occurred_at DESC);
