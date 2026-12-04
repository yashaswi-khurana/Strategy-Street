# STATE LOG: auth-engineer
<!-- Writer: auth-engineer only. Readers: all agents + Orchestrator. Keep terse: tags, paths, tables. Content inside HTML comments is ignored by the linter. -->

## IDENTITY & ROLE
- agent_id: auth-engineer
- skill: pessimistic-minimalist-backend
- work_package: WP-AUTH-2
- write_scope: api/internal/upstox/auth/**, .orchestrator/logs/auth-engineer.state.md
- upstream: orchestrator (WP-AUTH-0)
- downstream: http-engineer (WP-AUTH-3), reviewer-2 (RV-AUTH-2)

## GOAL & ACCEPTANCE CRITERIA
- goal: Implement `api/internal/upstox/auth` (AES-256-GCM crypto + Redact helper, OAuth2 URL() + Exchange(ctx, code) with JWT exp parsing, PGStore with single-row upsert, thread-safe TokenSource + Status()) and comprehensive unit/concurrency/redaction tests.
- accept: URL() builds /v2/login/authorization/dialog URL with response_type=code, client_id, redirect_uri
- accept: Exchange(ctx, code) calls POST /v2/login/authorization/token with form fields (code, client_id, client_secret, redirect_uri, grant_type=authorization_code), parses JWT exp claim into UTC ExpiresAt, tested against httptest fake Upstox for success, 401, 500, and timeout
- accept: AES-256-GCM Encrypt/Decrypt + ParseEncryptionKey pass round-trip and corruption error tests
- accept: Redact(token) never exposes any token substring; grep-based test on a captured slog JSON log buffer asserts zero occurrences of the plaintext token or substrings
- accept: PGStore upsert query uses ON CONFLICT (id) DO UPDATE so duplicate exchanges keep at most one active row (and unit/fake-store test verifies single active row)
- accept: TokenSource.Token(ctx) refreshes from DB (never memory-only), returns token when now < expires_at - 5m, returns ErrTokenExpired when expired or within 5m; Status() returns valid|expiring|expired|missing; 100-goroutine concurrency test passes with `go test -race`
- accept: `cd api && go test -race -v ./internal/upstox/auth/...` and `cd api && go vet ./internal/upstox/auth/...` pass
- accept: Zero occurrences of `t.Context(` in `api/internal/upstox/auth/` (`grep -rn "t\.Context(" api/internal/upstox/auth/` returns no matches)
- accept: All `*_test.go` files in `api/internal/upstox/auth/` import `"context"` cleanly where `context.Background()` is used

## CURRENT_STATE
- status: BLOCKED
- step: WP-AUTH-2 (repair 1) complete and verified; full go test -race / go vet still blocked by missing go toolchain on host
- heartbeat: 2026-11-27T14:56:15Z

## IMPLEMENTATION_LEDGER
- DECISION: Initialized state log in PLANNING status after reading frozen contract upstox-auth v1
- DECISION: Parse JWT exp claim via stdlib encoding/base64 + encoding/json instead of adding a dependency to out-of-scope api/go.mod
- DECISION: PGStore.MarkStale updates expires_at = LEAST(expires_at, now + 30m) to match frozen upstox_tokens schema without adding columns
- DECISION: Replaced all 35 t.Context() calls with context.Background() across api/internal/upstox/auth/*_test.go and added "context" import to crypto_test.go for Go 1.23.6 compatibility (RV-AUTH-2 P1 fix)
- FILE: api/internal/upstox/auth/types.go (created)
- FILE: api/internal/upstox/auth/crypto.go (created)
- FILE: api/internal/upstox/auth/client.go (created)
- FILE: api/internal/upstox/auth/store.go (created)
- FILE: api/internal/upstox/auth/source.go (created)
- FILE: api/internal/upstox/auth/crypto_test.go (modified: imported "context", replaced 3 t.Context() with context.Background())
- FILE: api/internal/upstox/auth/client_test.go (modified: replaced 4 t.Context() with context.Background())
- FILE: api/internal/upstox/auth/store_test.go (modified: replaced 12 t.Context() with context.Background())
- FILE: api/internal/upstox/auth/source_test.go (modified: replaced 16 t.Context() with context.Background())
- EXPORT: Status, StatusValid, StatusExpiring, StatusExpired, StatusMissing, ErrTokenExpired, ErrTokenMissing, Token, TokenStore -> api/internal/upstox/auth/types.go (contract upstox-auth v1)
- EXPORT: ParseEncryptionKey, Encrypt, Decrypt, Redact -> api/internal/upstox/auth/crypto.go (contract upstox-auth v1)
- EXPORT: Config, Client, NewClient, (*Client).URL, (*Client).Exchange -> api/internal/upstox/auth/client.go (contract upstox-auth v1)
- EXPORT: PGStore, NewPGStore, (*PGStore).Upsert, (*PGStore).Get, (*PGStore).MarkStale -> api/internal/upstox/auth/store.go (contract upstox-auth v1)
- EXPORT: TokenSource, Option, WithRefreshInterval, WithClock, NewTokenSource, (*TokenSource).Start, (*TokenSource).Close, (*TokenSource).Token, (*TokenSource).Status, (*TokenSource).Refresh, (*TokenSource).MarkStale -> api/internal/upstox/auth/source.go (contract upstox-auth v1)
- VERIFIED: grep -rn "t\.Context(" api/internal/upstox/auth/ -> exit 1 (0 matches)
- VERIFIED: python3 import/usage check on api/internal/upstox/auth/*_test.go -> all 4 files have 1 "context" import and context.Background() (client_test=4, crypto_test=3, source_test=16, store_test=12)

## ENVIRONMENT_SNAPSHOT (ENV)
- dep: go@1.23.6 (from api/go.mod; go binary absent on host)
- dep: github.com/jackc/pgx/v5@v5.7.1
- sandbox: no go toolchain installed on host

## BLOCKERS & ESCALATIONS
- [OPEN] go toolchain not installed on host; cannot run `go test -race -v ./internal/upstox/auth/...` or `go vet ./internal/upstox/auth/...` | needs: orchestrator/user to run Go verification in an environment with Go >= 1.23.6
