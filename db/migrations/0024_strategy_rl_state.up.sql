-- Per-strategy adaptive RL state (no model versions exposed).
CREATE TABLE IF NOT EXISTS strategy_rl_state (
    strategy_id          UUID PRIMARY KEY REFERENCES strategies(id) ON DELETE CASCADE,
    architecture_version TEXT NOT NULL,
    weights              JSONB NOT NULL,
    optimizer_state      JSONB NOT NULL DEFAULT '{}'::jsonb,
    baseline             NUMERIC(18,8) NOT NULL DEFAULT 0,
    updates              BIGINT NOT NULL DEFAULT 0,
    last_reward          NUMERIC(18,8),
    state_hash           TEXT NOT NULL,
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS strategy_rl_state_updated_idx
    ON strategy_rl_state (updated_at DESC);
