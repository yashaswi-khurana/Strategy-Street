# Code Review

## 1. Executive Summary & Change Stack Digest
- **Infra & Config:** `api/go.mod` adds direct dependency `golang.org/x/time v0.8.0`; `api/cmd/api/main.go` wires a single process-wide `rate.NewLimiter(rate.Limit(2), 1)` and `historical.NewClient(...)` when `cfg.UpstoxEnabled()` and `tokenSource != nil`, with `historicalClient.Close()` in `closeUpstox()`.
_Reviewed: 2 files across 1 stack. Skipped: none (`api/go.sum` was not updated because `go` toolchain is absent on host; `go mod tidy` and `go build ./...` unrun)._

## 2. Reviewer's Guide

### Blast-Radius & File Risk Table
| File | Change Stack | Blast Radius / Affected Callers | Risk Level |
|---|---|---|---|
| `api/go.mod` | Infra & Config | Enables `golang.org/x/time/rate` for `api/cmd/api/main.go` and `api/internal/upstox/historical` | Low |
| `api/cmd/api/main.go` | Infra & Config | Process entrypoint `main()`; single `rate.NewLimiter(rate.Limit(2), 1)` and `historical.NewClient`; `closeUpstox()` called on `serverErr` and `shutdownSig` | Low |

### AST Metrics Table
| Function | Length | Cognitive Complexity | Working Memory | Quality Score | Verdict |
|---|---|---|---|---|---|
| `closeUpstox` (`main.go:190-201`) | ~12 | ~7 | ~3 | ~94% | OK |
| `main` (`main.go:44-223`, entrypoint) | ~145 | ~24 | ~7 | ~50% | Watch (pre-existing entrypoint; diff reduced duplication via `closeUpstox`) |

(`~` prefix = hand-estimated; `gocognit` and `go` toolchain absent on host.)

## 3. Merge Gate
> **CLEAN PASS**

## 4. Findings
No findings above the confidence threshold.

## Verification Scope
- Verified `golang.org/x/time v0.8.0` in `api/go.mod` direct `require` block (L10).
- Verified `api/cmd/api/main.go` creates exactly one `rate.NewLimiter(rate.Limit(2), 1)` (L145) and one `historical.NewClient(...)` (L146-150) guarded by `cfg.UpstoxEnabled()` (L120) and `tokenSource != nil` (L144).
- Verified `closeUpstox()` (`main.go:190-201`) runs `appCancel()` -> `schedulerWG.Wait()` -> `historicalClient.Close()` (logging any error via `logger.Warn`) -> `tokenSource.Close()` on both `serverErr` (L206) and `shutdownSig` (L212) paths.
- Verified via `grep -rnE "historical\.(NewClient|RESTClient)|rate\.(NewLimiter|Limiter)" api/` that no other non-test file in `api/` instantiates `historical.RESTClient`, `historical.NewClient`, or `rate.NewLimiter`.
- **Unverified on host:** `go mod tidy` (to populate `api/go.sum`) and `go build ./...` could not run because the `go` toolchain is not installed on this host.
