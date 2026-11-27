-- SS-009: Durable Backfill Job Queue & Gap Tracking
CREATE TABLE IF NOT EXISTS backfill_jobs (
  id                    BIGSERIAL PRIMARY KEY,
  stock_id              INT NOT NULL REFERENCES stocks(id) ON DELETE CASCADE,
  tf                    TEXT NOT NULL,
  range_from            TIMESTAMPTZ NOT NULL,
  range_to              TIMESTAMPTZ NOT NULL,
  priority              SMALLINT NOT NULL DEFAULT 2,
  status                TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'running', 'completed', 'failed')),
  attempts              INT NOT NULL DEFAULT 0,
  next_run_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
  last_error            TEXT,
  bars_fetched          BIGINT NOT NULL DEFAULT 0,
  bars_expected         BIGINT NOT NULL DEFAULT 0,
  earliest_available_at TIMESTAMPTZ,
  created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at            TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS backfill_jobs_claim_idx
  ON backfill_jobs (status, next_run_at, priority, created_at)
  WHERE status = 'pending';

CREATE UNIQUE INDEX IF NOT EXISTS backfill_jobs_inflight_uniq
  ON backfill_jobs (stock_id, tf, range_from, range_to)
  WHERE status IN ('pending', 'running');
