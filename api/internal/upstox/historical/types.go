package historical

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/strategy-street/api/internal/store/candles"
	"golang.org/x/time/rate"
)

// Priority determines scheduling order in the historical client's 3-deque queue.
type Priority int

const (
	// P1UI is the highest priority, reserved for interactive UI chart requests.
	P1UI Priority = iota
	// P2PaperWarmup is medium priority, used for paper-trading warmup backfills.
	P2PaperWarmup
	// P3Background is lowest priority, used for nightly/background ingestion.
	P3Background
)

// String returns the canonical label for the priority.
func (p Priority) String() string {
	switch p {
	case P1UI:
		return "p1_ui"
	case P2PaperWarmup:
		return "p2_paper_warmup"
	case P3Background:
		return "p3_background"
	default:
		return "unknown"
	}
}

func (p Priority) valid() bool {
	return p >= P1UI && p <= P3Background
}

// Client fetches historical OHLCV candles from Upstox.
type Client interface {
	Fetch(ctx context.Context, instrumentKey string, tf candles.Timeframe, from, to time.Time, p Priority) ([]candles.Candle, error)
	Close() error
}

// TokenProvider supplies a valid Upstox OAuth2 access token.
// Compatible with *auth.TokenSource.
type TokenProvider interface {
	Token(ctx context.Context) (string, error)
}

var (
	// ErrUnauthorized indicates Upstox rejected the access token (HTTP 401) or token retrieval failed.
	ErrUnauthorized = errors.New("upstox unauthorized")
	// ErrRateLimited indicates Upstox returned HTTP 429 across all retry attempts.
	ErrRateLimited = errors.New("upstox rate limited")
	// ErrInvalidRequest indicates invalid caller parameters or a non-retryable 4xx client error.
	ErrInvalidRequest = errors.New("invalid historical candle request")
	// ErrUpstream indicates a 5xx server error, transport failure, or malformed upstream payload.
	ErrUpstream = errors.New("upstox upstream error")
)

// Config configures a RESTClient.
type Config struct {
	BaseURL         string             // defaults to "https://api.upstox.com"
	HTTPClient      *http.Client       // optional; defaults to 15s timeout
	Limiter         *rate.Limiter      // required process-wide limiter (e.g. rate.NewLimiter(rate.Limit(2), 1))
	Tokens          TokenProvider      // required
	Logger          *slog.Logger       // optional; defaults to slog.Default()
	Metrics         *Metrics           // optional; created if nil
	Workers         int                // defaults to 3
	StarvationAfter time.Duration      // defaults to 60s
	MaxAttempts     int                // defaults to 3
	MaxBackoff      time.Duration      // defaults to 30s
	BaseBackoff     time.Duration      // defaults to 500ms (overridable in tests)
	Now             func() time.Time   // optional clock for deterministic tests
}
