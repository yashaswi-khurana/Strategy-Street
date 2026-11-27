# CONTRACT: upstox-historical v1   status: FROZEN
- producer: hist-engineer   consumers: wiring-engineer, docs-engineer
- shared paths: `api/internal/upstox/historical/**`, `api/cmd/api/main.go`, `api/go.mod`

## 1. Go Package `github.com/strategy-street/api/internal/upstox/historical`
### Types & Errors
```go
type Priority int

const (
	P1UI Priority = iota
	P2PaperWarmup
	P3Background
)

func (p Priority) String() string // "p1_ui", "p2_paper_warmup", "p3_background"

type Client interface {
	Fetch(ctx context.Context, instrumentKey string, tf candles.Timeframe, from, to time.Time, p Priority) ([]candles.Candle, error)
	Close() error
}
```
Typed errors:
- `var ErrUnauthorized = errors.New("upstox unauthorized")`
- `var ErrRateLimited = errors.New("upstox rate limited")`
- `var ErrInvalidRequest = errors.New("invalid historical candle request")`
- `var ErrUpstream = errors.New("upstox upstream error")`

### Token Provider Dependency
```go
type TokenProvider interface {
	Token(ctx context.Context) (string, error)
}
```
Compatible with `*auth.TokenSource`.

### Constructor & Options
```go
type Config struct {
	BaseURL          string        // defaults to "https://api.upstox.com"
	HTTPClient       *http.Client  // optional; defaults to 15s timeout
	Limiter          *rate.Limiter // required process-wide limiter (e.g. rate.NewLimiter(rate.Limit(2), 1))
	Tokens           TokenProvider // required
	Logger           *slog.Logger  // optional; defaults to slog.Default()
	Metrics          *Metrics      // optional; created if nil
	Workers          int           // defaults to 3
	StarvationAfter  time.Duration // defaults to 60s
	MaxAttempts      int           // defaults to 3
	MaxBackoff       time.Duration // defaults to 30s
	BaseBackoff      time.Duration // defaults to 500ms (overridable in tests)
	Now              func() time.Time // optional clock for deterministic tests
}

func NewClient(cfg Config) (*RESTClient, error)
```
Note: `RESTClient` implements `Client`. `NewClient` starts 3 worker goroutines draining the 3 FIFO priority deques (`P1UI`, `P2PaperWarmup`, `P3Background`) with starvation guard (`StarvationAfter`, default 60s, promoting aged P3 jobs).

### Upstox Endpoint & Windowing
- Unit mapping (`candles.Timeframe` -> Upstox `{unit}`, `{interval}`):
  - `1s` -> `seconds`, `1` (max window: 1 day)
  - `1m` -> `minutes`, `1` (max window: 1 month / 30 days)
  - `5m` -> `minutes`, `5` (max window: 1 month)
  - `10m` -> `minutes`, `10` (max window: 1 month)
  - `15m` -> `minutes`, `15` (max window: 1 month)
  - `30m` -> `minutes`, `30` (max window: 1 month)
  - `1h` -> `hours`, `1` (max window: 3 months)
  - `3h` -> `hours`, `3` (max window: 3 months)
  - `1d` -> `days`, `1` (max window: 1 year)
  - `15d` -> `days`, `15` (max window: 1 year)
  - `1mo` -> `months`, `1` (max window: 5 years)
  - `6mo` -> `months`, `6` (max window: 10 years)
  - `1y` -> `months`, `12` (max window: 10 years)
- Endpoint paths:
  - Historical: `GET {BaseURL}/v2/historical-candle/{instrument_key}/{unit}/{interval}/{to_date}/{from_date}` (dates formatted `YYYY-MM-DD` in IST `Asia/Kolkata`).
  - Intraday today (`1m` when window is today in IST): `GET {BaseURL}/v2/historical-candle/intraday/{instrument_key}/{unit}/{interval}`.
- Response JSON:
  - `{"status":"success","data":{"candles":[["2024-01-02T09:15:00+05:30",100.5,101.0,100.0,100.8,12345,0], ...]}}`
  - Normalized to `[]candles.Candle` (UTC `BucketTime`, `Numeric` OHLC via `candles.Float64ToNumeric`, `Volume`, `OI`), sorted oldest-first, deterministically de-duplicated on `BucketTime` (keeping last), counting duplicates in `Metrics.DuplicateBarsTotal`.

### Retry & Rate Limiting
- Every HTTP attempt calls `limiter.Wait(ctx)` first.
- `401`: return `ErrUnauthorized` immediately (1 attempt, no retry).
- `429`: retry with exponential backoff + jitter (capped at `MaxBackoff`), up to `MaxAttempts` (3); after 3 attempts return `ErrRateLimited`.
- `5xx`: retry with exponential backoff + jitter (capped at `MaxBackoff`), up to `MaxAttempts` (3); after 3 attempts return `ErrUpstream`.
- Context cancellation (`ctx.Err() != nil`): return `ctx.Err()` immediately without consuming a retry.

### Metrics
- `Metrics` exposes atomic counters/histograms and `PrometheusText() string`:
  - `upstox_requests_total{priority,outcome}`
  - `upstox_queue_depth{priority}`
  - `upstox_wait_duration_seconds` (count & sum)
  - `upstox_duplicate_bars_total`

## 2. Change rule
Only the Orchestrator edits this file. A change bumps the version and issues a CHANGE directive to every consumer.
