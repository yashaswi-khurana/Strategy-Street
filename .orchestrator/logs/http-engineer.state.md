# STATE LOG: http-engineer
<!-- Writer: http-engineer only. Readers: all agents + Orchestrator. Keep terse: tags, paths, tables. Content inside HTML comments is ignored by the linter. -->

## IDENTITY & ROLE
- agent_id: http-engineer
- skill: pessimistic-minimalist-backend
- work_package: WP-AUTH-3
- write_scope: api/internal/config/**, api/internal/httpx/**, api/cmd/api/**, .orchestrator/logs/http-engineer.state.md
- upstream: auth-engineer (WP-AUTH-2), orchestrator (WP-AUTH-0)
- downstream: reviewer-2 (RV-AUTH-3)

## GOAL & ACCEPTANCE CRITERIA
- goal: Wire Upstox OAuth2 config, admin login/callback HTTP endpoints, RequireUpstoxToken middleware, /readyz non-fatal upstox status warning, and 03:15 IST scheduler into api/internal/config, api/internal/httpx, and api/cmd/api.
- accept: api/internal/config/config.go loads UPSTOX_CLIENT_ID, UPSTOX_CLIENT_SECRET, UPSTOX_REDIRECT_URI, TOKEN_ENC_KEY, UPSTOX_FRONTEND_SETTINGS_URL (default "/settings") without breaking existing LoadFromEnv tests
- accept: GET /api/v1/admin/upstox/login returns 302 to auth.URL()
- accept: GET /api/v1/admin/upstox/callback?code=... returns 400 on missing/bad code and stores nothing; on valid code exchanges, upserts, refreshes TokenSource, and redirects 302 to <UPSTOX_FRONTEND_SETTINGS_URL>?status=connected
- accept: RequireUpstoxToken middleware returns 503 with error.code="upstox_auth_required" and error.details.login_url populated when Token(ctx) fails
- accept: /readyz includes upstox status in ReadyResponse as a non-fatal warning (returns 200 when DB+Redis are up even if upstox is expired/missing)
- accept: 03:15 IST (Asia/Kolkata) scheduler in api/cmd/api calls MarkStale and logs a structured slog.Warn health message; clean shutdown
- accept: Keep Go 1.23.6 compatibility (use context.Background() in tests, never t.Context())
- accept: Keep existing httpx.NewRouter(logger, checker) signature working so existing tests compile unchanged

## CURRENT_STATE
- status: BLOCKED
- step: WP-AUTH-3 implementation and unit tests complete and statically verified; go test/go vet blocked by missing go toolchain on host
- heartbeat: 2026-11-27T15:00:30Z

## IMPLEMENTATION_LEDGER
- DECISION: Initialized state log in PLANNING status after reading frozen contract upstox-auth v1 and auth-engineer exports
- DECISION: Keep Upstox env vars optional in LoadFromEnv so existing tests pass; validate TOKEN_ENC_KEY and UPSTOX_REDIRECT_URI if non-empty; expose Config.UpstoxEnabled()
- DECISION: Use variadic RouterOption on httpx.NewRouter(logger, checker, opts...) so existing callers compile unchanged
- DECISION: Load Asia/Kolkata with FixedZone IST fallback in scheduler.go for minimal container compatibility
- FILE: api/internal/config/config.go (modified: added Upstox fields, validation, and UpstoxEnabled())
- FILE: api/internal/config/config_test.go (modified: added default and Upstox validation test cases)
- FILE: api/internal/httpx/health.go (modified: added UpstoxStatusProvider, ReadyResponse.Upstox, ReadyzHandlerWithUpstox)
- FILE: api/internal/httpx/upstox.go (created: UpstoxLoginHandler, UpstoxCallbackHandler, RequireUpstoxToken, interfaces)
- FILE: api/internal/httpx/router.go (modified: added RouterOption, WithUpstox, admin upstox routes, wired ReadyzHandlerWithUpstox)
- FILE: api/internal/httpx/upstox_test.go (created: unit tests for login, callback, RequireUpstoxToken, non-fatal /readyz)
- FILE: api/cmd/api/scheduler.go (created: 03:15 IST scheduler with MarkStale, slog.Warn, clean shutdown)
- FILE: api/cmd/api/scheduler_test.go (created: unit tests for nextDailyISTRun, runUpstoxStaleTrigger, clean shutdown)
- FILE: api/cmd/api/main.go (modified: wired Upstox PGStore, Client, TokenSource, 03:15 IST scheduler, WithUpstox, clean shutdown)
- EXPORT: Config.UpstoxClientID, Config.UpstoxClientSecret, Config.UpstoxRedirectURI, Config.TokenEncKey, Config.UpstoxFrontendSettingsURL, (*Config).UpstoxEnabled -> api/internal/config/config.go (contract upstox-auth v1)
- EXPORT: GET /api/v1/admin/upstox/login, GET /api/v1/admin/upstox/callback -> api/internal/httpx/router.go (contract upstox-auth v1)
- EXPORT: RequireUpstoxToken, UpstoxLoginHandler, UpstoxCallbackHandler, RouterOption, WithUpstox, ReadyzHandlerWithUpstox, UpstoxStatusProvider, TokenProvider -> api/internal/httpx/upstox.go, api/internal/httpx/router.go, api/internal/httpx/health.go (contract upstox-auth v1)
- VERIFIED: grep -rn "t\.Context(" api/internal/config/ api/internal/httpx/ api/cmd/api/ -> exit 0 (0 matches)
- VERIFIED: python3 static syntax/brace/Go-1.23.6 check across 14 Go files in config, httpx, cmd/api -> passed
- VERIFIED: git status --short -> all modified/created files strictly within write_scope

## ENVIRONMENT_SNAPSHOT (ENV)
- dep: go@1.23.6 (from api/go.mod; go binary absent on host)
- dep: github.com/go-chi/chi/v5@v5.1.0
- dep: github.com/jackc/pgx/v5@v5.7.1
- dep: github.com/redis/go-redis/v9@v9.7.0
- env: UPSTOX_CLIENT_ID (string, optional when Upstox disabled)
- env: UPSTOX_CLIENT_SECRET (string, optional when Upstox disabled)
- env: UPSTOX_REDIRECT_URI (string, optional when Upstox disabled)
- env: TOKEN_ENC_KEY (string, 32-byte key in 64-char hex, 44-char base64, or raw 32 bytes)
- env: UPSTOX_FRONTEND_SETTINGS_URL (string, defaults to "/settings")
- sandbox: no go toolchain installed on host

## BLOCKERS & ESCALATIONS
- [OPEN] go toolchain not installed on host; cannot run `cd api && go test -race ./...` or `cd api && go vet ./...` | needs: orchestrator/user to run Go verification in an environment with Go >= 1.23.6
