# Code Review

## 1. Executive Summary & Change Stack Digest
- **New Features:** `api/internal/upstox/auth` package implementing `Token`/`Status`/`TokenStore` (`types.go`), AES-256-GCM crypto and `Redact` (`crypto.go`), Upstox OAuth2 `Client` with JWT `exp` parsing (`client.go`), PostgreSQL `PGStore` (`store.go`), and thread-safe `TokenSource` (`source.go`).
- **Tests:** Unit, redaction, fake-PG, httptest, and 100-goroutine concurrency tests (`crypto_test.go`, `client_test.go`, `store_test.go`, `source_test.go`) updated to use `context.Background()` with `"context"` imported for Go 1.23.6 compatibility.
_Reviewed: 9 files across 3 stacks (re-review of WP-AUTH-2 repair 1). Skipped: none. Static audit only (`go` toolchain is not installed on host, so `go test -race` and `go vet` were not executed)._

## 2. Reviewer's Guide

### Blast-Radius & File Risk Table
| File | Change Stack | Blast Radius / Affected Callers | Risk Level |
|---|---|---|---|
| `api/internal/upstox/auth/types.go` | Core Business Logic | Contract `upstox-auth v1` shared types; 0 current callers in `api/` | Low |
| `api/internal/upstox/auth/crypto.go` | Core Business Logic | `PGStore`, `Token.LogValue`, `Token.String`, `TokenSource` | Low |
| `api/internal/upstox/auth/client.go` | Core Business Logic | Downstream `http-engineer` (WP-AUTH-3) | Low |
| `api/internal/upstox/auth/store.go` | Data Layer | `upstox_tokens` table (`0007_upstox_tokens.up.sql`) | Low |
| `api/internal/upstox/auth/source.go` | Core Business Logic | Downstream `http-engineer` (WP-AUTH-3) | Low |
| `api/internal/upstox/auth/*_test.go` | Tests | Zero `t.Context(` calls remain; all 4 test files import `"context"` and use `context.Background()` | Low |

### AST Metrics Table
| Function | Length | Cognitive Complexity | Working Memory | Quality Score | Verdict |
|---|---|---|---|---|---|
| `(*Client).Exchange` | ~55 | ~11 | ~5 | ~77% | Watch |
| `NewClient` | ~29 | ~8 | ~4 | ~100% | OK |
| `ParseEncryptionKey` | ~25 | ~9 | ~3 | ~100% | OK |
| `Encrypt` | ~18 | ~4 | ~4 | ~100% | OK |
| `Decrypt` | ~22 | ~5 | ~4 | ~100% | OK |
| `(*PGStore).Upsert` | ~21 | ~4 | ~4 | ~100% | OK |
| `(*PGStore).Get` | ~24 | ~4 | ~5 | ~100% | OK |
| `(*TokenSource).Start` | ~24 | ~5 | ~3 | ~100% | OK |
| `(*TokenSource).Refresh` | ~25 | ~7 | ~4 | ~100% | OK |
| `(*TokenSource).runRefreshCheck` | ~25 | ~5 | ~5 | ~100% | OK |

_Unverified edges: runtime compilation, `go vet`, and `go test -race` could not be executed because the `go` binary is absent on this host._

## 3. Merge Gate
> **CLEAN PASS** (0 Critical, 0 High, 0 Medium)

## 4. Findings
No findings above the confidence threshold.
