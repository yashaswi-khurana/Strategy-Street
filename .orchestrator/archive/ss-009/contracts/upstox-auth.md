# CONTRACT: upstox-auth v1   status: FROZEN
- producer: auth-engineer, db-engineer   consumers: http-engineer, docs-engineer
- shared paths: `db/migrations/0007_upstox_tokens.*.sql`, `api/internal/upstox/auth/**`, `api/internal/httpx/**`, `api/internal/config/**`

## 1. Database Schema (`upstox_tokens`)
Single-account table (enforced by `id INTEGER PRIMARY KEY DEFAULT 1 CHECK (id = 1)`):
```sql
CREATE TABLE IF NOT EXISTS upstox_tokens (
  id           INTEGER PRIMARY KEY DEFAULT 1 CHECK (id = 1),
  user_id      TEXT NOT NULL,
  access_token BYTEA NOT NULL, -- AES-256-GCM encrypted (nonce || ciphertext)
  issued_at    TIMESTAMPTZ NOT NULL, -- UTC
  expires_at   TIMESTAMPTZ NOT NULL, -- UTC (derived from JWT exp claim)
  updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
```
Upsert semantics:
`INSERT INTO upstox_tokens (id, user_id, access_token, issued_at, expires_at, updated_at) VALUES (1, $1, $2, $3, $4, now()) ON CONFLICT (id) DO UPDATE SET user_id = EXCLUDED.user_id, access_token = EXCLUDED.access_token, issued_at = EXCLUDED.issued_at, expires_at = EXCLUDED.expires_at, updated_at = now();`

## 2. Go Package `github.com/strategy-street/api/internal/upstox/auth`
### Types & Errors
- `type Status string`
  - `StatusValid Status = "valid"`
  - `StatusExpiring Status = "expiring"` (within 1 hour of `expires_at` or marked stale)
  - `StatusExpired Status = "expired"` (`now >= expires_at - 5m`)
  - `StatusMissing Status = "missing"` (no token in DB)
- `var ErrTokenExpired = errors.New("upstox access token expired")`
- `var ErrTokenMissing = errors.New("upstox access token missing")`
- `type Token struct { AccessToken string; UserID string; IssuedAt time.Time; ExpiresAt time.Time }`

### Crypto & Redaction
- `ParseEncryptionKey(raw string) ([]byte, error)`: accepts 64-char hex, 44-char base64, or raw 32-byte string; returns 32-byte AES-256 key or error.
- `Encrypt(plaintext string, key []byte) ([]byte, error)`: AES-256-GCM with random 12-byte nonce prepended.
- `Decrypt(ciphertext []byte, key []byte) (string, error)`: AES-256-GCM decrypt; returns clean error on short/corrupt input.
- `Redact(token string) string`: returns `"[REDACTED]"` (or `""` if empty); never returns any substring of `token`.

### OAuth2 Client
- `Config`: `ClientID`, `ClientSecret`, `RedirectURI`, `BaseURL` (defaults to `"https://api.upstox.com"`), `HTTPClient` (optional, defaults to 10s timeout).
- `URL() string`: builds `<BaseURL>/v2/login/authorization/dialog?response_type=code&client_id=...&redirect_uri=...`
- `Exchange(ctx context.Context, code string) (Token, error)`: `POST <BaseURL>/v2/login/authorization/token` with `application/x-www-form-urlencoded` (`code`, `client_id`, `client_secret`, `redirect_uri`, `grant_type=authorization_code`). Parses JWT `exp` claim from `access_token` (in UTC) for `ExpiresAt`; `IssuedAt` = `now.UTC()`.

### TokenSource & Store
- `TokenStore` interface:
  - `Upsert(ctx context.Context, tok Token) error`
  - `Get(ctx context.Context) (Token, error)`
  - `MarkStale(ctx context.Context) error`
- `PGStore` implements `TokenStore` using `*pgxpool.Pool` and 32-byte encryption key.
- `TokenSource`:
  - `NewTokenSource(store TokenStore, logger *slog.Logger, opts ...Option) *TokenSource`
  - `Start(ctx context.Context)` / `Close()`: single background goroutine owns periodic DB refresh checks and health logging (including alert if `expiring` for > 1 hour).
  - `Token(ctx context.Context) (string, error)`: refreshes from DB (never memory-only); returns `AccessToken` if `now < expires_at - 5m`, else `ErrTokenExpired`. Readers use `RLock`.
  - `Status() Status`: thread-safe (`RLock`) status (`valid | expiring | expired | missing`).
  - `Refresh(ctx context.Context) error`: reloads from DB into `TokenSource` state.
  - `MarkStale(ctx context.Context) error`: marks token stale in DB and refreshes state.

## 3. HTTP Endpoints, Middleware, Config, & Scheduler
### Environment Variables (`.env.example` & `internal/config`)
- `UPSTOX_CLIENT_ID` (string, optional in local/test if Upstox disabled, required when Upstox enabled or empty-safe in `LoadFromEnv`)
- `UPSTOX_CLIENT_SECRET` (string)
- `UPSTOX_REDIRECT_URI` (string, e.g. `http://localhost:8080/api/v1/admin/upstox/callback`)
- `TOKEN_ENC_KEY` (string, 32-byte key hex/base64)
- `UPSTOX_FRONTEND_SETTINGS_URL` (string, defaults to `/settings`)

### Routes (`api/internal/httpx`)
- `GET /api/v1/admin/upstox/login` → `302` redirect to `authClient.URL()`.
- `GET /api/v1/admin/upstox/callback?code=...` →
  - Missing/empty `code` → `400` JSON error (`invalid_request`).
  - `Exchange` error → `400` JSON error (`upstox_exchange_failed`), stores nothing.
  - Success → `Upsert` + `TokenSource.Refresh`, `302` redirect to `<UPSTOX_FRONTEND_SETTINGS_URL>?status=connected`.
- `RequireUpstoxToken(provider TokenProvider, loginURL string) func(http.Handler) http.Handler`:
  - Calls `provider.Token(r.Context())`.
  - On error → `503` JSON error with `code: "upstox_auth_required"`, `details: {"login_url": loginURL}`.
- `GET /readyz`:
  - `ReadyResponse` includes `Upstox string` (`json:"upstox,omitempty"`).
  - Upstox status (`valid`, `expiring`, `expired`, `missing`) is surfaced as a non-fatal field/warning; `/readyz` still returns `200` when DB and Redis are up.

### Scheduler
- Runs at **03:15 IST** (`Asia/Kolkata`) daily: calls `MarkStale(ctx)` and logs a structured `slog.Warn` health message.

## 4. Change rule
Only the Orchestrator edits this file. A change bumps the version and issues a CHANGE directive to every consumer.
