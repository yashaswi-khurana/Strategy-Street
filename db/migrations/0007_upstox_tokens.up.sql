-- SS-007: Upstox OAuth2 Single-Account Token Storage
CREATE TABLE IF NOT EXISTS upstox_tokens (
  id           INTEGER PRIMARY KEY DEFAULT 1 CHECK (id = 1),
  user_id      TEXT NOT NULL,
  access_token BYTEA NOT NULL, -- AES-256-GCM encrypted (nonce || ciphertext)
  issued_at    TIMESTAMPTZ NOT NULL, -- UTC
  expires_at   TIMESTAMPTZ NOT NULL, -- UTC (derived from JWT exp claim)
  updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
