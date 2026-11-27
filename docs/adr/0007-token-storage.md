# ADR 0007: Upstox OAuth2 Daily Token Lifecycle & Storage

## Status
Accepted

## Context
Strategy Street relies on the Upstox v2 API for market-data ingestion and broker connectivity. Unlike standard OAuth2 providers that issue long-lived `refresh_token` credentials, Upstox issues a daily JWT `access_token` with **no `refresh_token`**, and invalidates active sessions on a daily cycle ahead of the next Indian equity market session.

Without a durable, secure, and observable token lifecycle:
1. Storing plaintext tokens in PostgreSQL or application logs exposes live broker credentials if database backups, read replicas, or log aggregators are compromised.
2. Hardcoding a wall-clock expiry (such as `03:30 IST`) risks silent drift if Upstox changes its token TTL or if timezone/clock assumptions fail.
3. Holding tokens only in process memory loses authentication state across API restarts and prevents coordinated staleness checks.
4. Failing to surface impending or active expiry cleanly blocks downstream data pipelines without actionable operator guidance.

## Decisions

### 1. AES-256-GCM Encryption at Rest & Log Redaction
- **Encryption at Rest**: `upstox_tokens.access_token` is stored as `BYTEA` in PostgreSQL, encrypted with **AES-256-GCM** using a random 12-byte nonce prepended to the ciphertext (`nonce || ciphertext`).
- **Key Management (`TOKEN_ENC_KEY`)**: The 32-byte encryption key is supplied via the `TOKEN_ENC_KEY` environment variable (parsed by `auth.ParseEncryptionKey` from 64-char hex, 44-char base64, or a raw 32-byte string) and is never persisted in the database. Compromising a database dump without `TOKEN_ENC_KEY` does not reveal the Upstox bearer token.
- **Log Redaction**: Plaintext access tokens must never appear in structured logs, error messages, or HTTP responses. `auth.Redact(token)` returns `"[REDACTED]"` (or `""` when empty) and never exposes any substring of the token, verified by grep-based log assertions in unit tests.

### 2. Single-Account Constraint (`id = 1` Upsert)
- **Schema Enforcement**: The `upstox_tokens` table enforces a single-row invariant at the database layer:
  ```sql
  id INTEGER PRIMARY KEY DEFAULT 1 CHECK (id = 1)
  ```
- **Idempotent Upsert**: Re-authentication executes an `INSERT ... ON CONFLICT (id) DO UPDATE` targeting `id = 1`, atomically replacing `user_id`, `access_token`, `issued_at`, `expires_at`, and `updated_at` without accumulating historical token rows.
- **Why Multi-Tenant Is Out of Scope**: Milestone 1 (SS-007) operates a single institutional/operator Upstox connection for market-data ingestion. Supporting multiple concurrent broker accounts would require per-tenant keying, user-scoped RBAC, and isolated token refresh loops—unnecessary complexity for the current single-feed architecture.

### 3. UTC Storage, IST Display, & JWT `exp`-Derived Expiry
- **UTC in PostgreSQL, IST in UI**: All database timestamps (`issued_at`, `expires_at`, `updated_at`) are stored as `TIMESTAMPTZ` in **UTC**. Operator-facing UI views and operational schedules convert and display times in **IST (`Asia/Kolkata`, UTC+05:30)** to match NSE/BSE market hours.
- **JWT `exp` Claim Over Hardcoded `03:30 IST`**: During `Exchange()`, the service decodes the JWT `exp` claim from the returned `access_token` and records `expires_at` in UTC rather than hardcoding `03:30 IST`. Deriving expiry directly from the token's cryptographic claim prevents drift if Upstox alters session lifetimes or issues tokens with non-standard validity windows.
- **Safety Buffer & Daily Staleness Scheduler**:
  - `TokenSource.Token(ctx)` refreshes from PostgreSQL (never trusting stale memory alone) and enforces a 5-minute safety margin (`now >= expires_at - 5m` returns `ErrTokenExpired`).
  - `Status()` reports `valid`, `expiring` (within 1 hour of `expires_at` or marked stale), `expired` (`now >= expires_at - 5m`), or `missing`.
  - A daily scheduler runs at **03:15 IST (`Asia/Kolkata`)** to call `MarkStale(ctx)` and emit a structured `slog.Warn` health message ahead of market open.

### 4. No Refresh Token: Daily Browser Re-Authentication (Runbook SS-034)
- **Operational Flow**: Because Upstox provides no `refresh_token`, unattended OAuth2 refresh-grant renewal is not possible. Daily re-authentication requires either a human operator or an automated browser flow (documented in runbook **SS-034**) to complete the Upstox login dialog:
  1. Navigate to `GET /api/v1/admin/upstox/login`, which redirects (`302`) to Upstox's authorization dialog.
  2. Upstox redirects back to `GET /api/v1/admin/upstox/callback?code=...`, which exchanges the authorization code, encrypts and upserts the new token, refreshes `TokenSource`, and redirects (`302`) to `<UPSTOX_FRONTEND_SETTINGS_URL>?status=connected`.
- **Degraded-State Handling**:
  - `RequireUpstoxToken` middleware gates Upstox-dependent endpoints and returns `503 Service Unavailable` with `code: "upstox_auth_required"` and `details.login_url` when the token is missing or expired.
  - `GET /readyz` surfaces the Upstox token status (`valid | expiring | expired | missing`) as a non-fatal warning field (`upstox`), still returning `200 OK` when PostgreSQL and Redis are healthy so orchestrators do not needlessly restart the API pod during a routine daily token expiry.

## Consequences

### Positive
- **Defense in Depth**: Database snapshots and logs cannot leak usable Upstox bearer tokens without `TOKEN_ENC_KEY`.
- **Single-Row Simplicity**: `CHECK (id = 1)` eliminates multi-row ambiguity and makes token rotation atomic.
- **Accurate Expiry & Clean Degradation**: JWT `exp` parsing avoids hardcoded timezone bugs, while `/readyz` keeps the service online and `503` responses guide operators directly to the login URL.

### Negative / Trade-offs
- **Daily Operational Dependency**: Until automated browser login (runbook **SS-034**) is enabled, an operator must complete the OAuth2 login flow each trading day before market open.
- **Key Rotation Impact**: Rotating `TOKEN_ENC_KEY` invalidates the existing `upstox_tokens` row, requiring an immediate re-authentication via `/api/v1/admin/upstox/login`.
- **Future Multi-Tenancy Migration**: Supporting multiple broker accounts later will require a schema migration to drop the `CHECK (id = 1)` constraint and key tokens by account or user ID.
