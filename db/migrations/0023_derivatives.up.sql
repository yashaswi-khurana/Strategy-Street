-- SS-054 F&O derivatives data foundation. Expired-contract history is plan-gated;
-- these tables store instrument metadata, expiry calendar, chain snapshots and
-- indicative margin rules. No live execution.
CREATE TABLE IF NOT EXISTS derivative_contracts (
    instrument_key TEXT PRIMARY KEY,
    underlying     TEXT NOT NULL,
    exchange       TEXT NOT NULL DEFAULT 'NSE',
    expiry         DATE NOT NULL,
    kind           TEXT NOT NULL CHECK (kind IN ('FUT', 'CE', 'PE')),
    strike         NUMERIC(18,4),
    option_type    TEXT CHECK (option_type IN ('CE', 'PE')),
    lot_size       INT NOT NULL CHECK (lot_size >= 1),
    tick_size      NUMERIC(10,4) NOT NULL DEFAULT 0.05,
    is_active      BOOLEAN NOT NULL DEFAULT TRUE,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (
        (kind = 'FUT' AND strike IS NULL AND option_type IS NULL)
        OR (kind IN ('CE', 'PE') AND strike IS NOT NULL AND option_type = kind)
    )
);

CREATE INDEX IF NOT EXISTS derivative_contracts_lookup_idx
    ON derivative_contracts (underlying, expiry, kind, strike, option_type)
    WHERE is_active;

CREATE TABLE IF NOT EXISTS expiry_calendar (
    underlying TEXT NOT NULL,
    expiry     DATE NOT NULL,
    exchange   TEXT NOT NULL DEFAULT 'NSE',
    PRIMARY KEY (underlying, expiry, exchange)
);

CREATE TABLE IF NOT EXISTS option_chain_snapshots (
    id             BIGSERIAL PRIMARY KEY,
    instrument_key TEXT NOT NULL REFERENCES derivative_contracts (instrument_key),
    observed_at    TIMESTAMPTZ NOT NULL,
    ltp            NUMERIC(18,4),
    oi             BIGINT,
    volume         BIGINT,
    iv             NUMERIC(10,6),
    delta          NUMERIC(10,6),
    gamma          NUMERIC(10,6),
    theta          NUMERIC(10,6),
    vega           NUMERIC(10,6),
    UNIQUE (instrument_key, observed_at)
);

CREATE INDEX IF NOT EXISTS option_chain_snapshots_time_idx
    ON option_chain_snapshots (instrument_key, observed_at DESC);

CREATE TABLE IF NOT EXISTS margin_rules (
    segment        TEXT PRIMARY KEY,
    effective_from DATE NOT NULL DEFAULT '2026-01-01',
    margin_pct     NUMERIC(6,4) NOT NULL CHECK (margin_pct > 0 AND margin_pct <= 1),
    minimum_margin NUMERIC(18,2) NOT NULL DEFAULT 0,
    notes          TEXT NOT NULL DEFAULT ''
);

INSERT INTO margin_rules (segment, margin_pct, notes)
VALUES
    ('fno_futures_intraday', 0.1200, 'Indicative; replace with broker/SPAN before live'),
    ('fno_options_intraday', 0.1000, 'Indicative; premium + underlying risk')
ON CONFLICT (segment) DO NOTHING;
