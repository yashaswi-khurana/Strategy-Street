# STATE LOG: db-engineer
<!-- Writer: db-engineer only. Readers: all agents + Orchestrator. Keep terse: tags, paths, tables. Content inside HTML comments is ignored by the linter. -->

## IDENTITY & ROLE
- agent_id: db-engineer
- skill: pessimistic-minimalist-backend
- work_package: WP-AUTH-1
- write_scope: db/migrations/0007_upstox_tokens.up.sql, db/migrations/0007_upstox_tokens.down.sql, .env.example, .orchestrator/logs/db-engineer.state.md
- upstream: orchestrator (WP-AUTH-0)
- downstream: reviewer-1 (RV-AUTH-1), auth-engineer (WP-AUTH-2), http-engineer (WP-AUTH-3)

## GOAL & ACCEPTANCE CRITERIA
- goal: Create PostgreSQL migration 0007_upstox_tokens (up and down) and wire Upstox/encryption env vars into .env.example.
- accept: db/migrations/0007_upstox_tokens.up.sql creates the single-account `upstox_tokens` table matching `.orchestrator/contracts/upstox-auth.md` (id=1 CHECK, user_id, BYTEA access_token, UTC TIMESTAMPTZ issued_at/expires_at/updated_at)
- accept: db/migrations/0007_upstox_tokens.down.sql cleanly drops `upstox_tokens`
- accept: .env.example contains UPSTOX_CLIENT_ID, UPSTOX_CLIENT_SECRET, UPSTOX_REDIRECT_URI, TOKEN_ENC_KEY (and UPSTOX_FRONTEND_SETTINGS_URL=/settings) with safe placeholder/example values (no real secrets)

## CURRENT_STATE
- status: COMPLETED
- step: done
- heartbeat: 2026-11-27T14:51:05Z

## IMPLEMENTATION_LEDGER
- DECISION: match frozen contract `upstox-auth` v1 verbatim for `upstox_tokens` without extra CHECK constraints (e.g. no `expires_at > issued_at`) so expired-token test fixtures remain insertable.
- DECISION: use obvious non-secret placeholder strings in `.env.example` (`your-upstox-client-id`, `your-upstox-client-secret`, `replace-with-32-byte-hex-or-base64-key`) to avoid tripping secret scanners.
- FILE: db/migrations/0007_upstox_tokens.up.sql (created)
- FILE: db/migrations/0007_upstox_tokens.down.sql (created)
- FILE: .env.example (modified)
- EXPORT: table upstox_tokens -> db/migrations/0007_upstox_tokens.up.sql (contract upstox-auth v1)
- EXPORT: env UPSTOX_CLIENT_ID, UPSTOX_CLIENT_SECRET, UPSTOX_REDIRECT_URI, TOKEN_ENC_KEY, UPSTOX_FRONTEND_SETTINGS_URL -> .env.example (contract upstox-auth v1)
- VERIFIED: cat db/migrations/0007_upstox_tokens.up.sql -> defines upstox_tokens with id=1 CHECK, user_id TEXT NOT NULL, access_token BYTEA NOT NULL, issued_at/expires_at/updated_at TIMESTAMPTZ NOT NULL matching contract upstox-auth v1
- VERIFIED: cat db/migrations/0007_upstox_tokens.down.sql -> executes DROP TABLE IF EXISTS upstox_tokens;
- VERIFIED: grep -E '^(UPSTOX_CLIENT_ID|UPSTOX_CLIENT_SECRET|UPSTOX_REDIRECT_URI|TOKEN_ENC_KEY|UPSTOX_FRONTEND_SETTINGS_URL)=' .env.example -> all 5 vars present with safe placeholder/example values

## ENVIRONMENT_SNAPSHOT (ENV)
- env: UPSTOX_CLIENT_ID (string, optional when Upstox disabled)
- env: UPSTOX_CLIENT_SECRET (string, secret)
- env: UPSTOX_REDIRECT_URI (string, URL)
- env: TOKEN_ENC_KEY (string, 32-byte AES-256 key in hex/base64/raw)
- env: UPSTOX_FRONTEND_SETTINGS_URL (string, default /settings)

## BLOCKERS & ESCALATIONS
