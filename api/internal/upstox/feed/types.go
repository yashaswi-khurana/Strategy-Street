package feed

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"
)

const (
	defaultAuthorizeURL = "https://api.upstox.com/v3/feed/market-data-feed/authorize"
	defaultTickBuffer   = 1024
	defaultPongTimeout  = 30 * time.Second
	defaultMinBackoff   = 1 * time.Second
	defaultMaxBackoff   = 30 * time.Second
	defaultHTTPTimeout  = 10 * time.Second
	defaultReadLimit    = 4 << 20 // 4 MiB
)

var (
	// ErrInvalidConfig indicates missing or invalid Client configuration.
	ErrInvalidConfig = errors.New("feed: invalid config")
	// ErrInvalidMode indicates an unsupported subscription mode.
	ErrInvalidMode = errors.New("feed: invalid mode")
	// ErrClosed indicates the client has been shut down.
	ErrClosed = errors.New("feed: client closed")
)

// Mode represents an Upstox Market Data Feed V3 subscription mode.
type Mode string

const (
	ModeLTPC         Mode = "ltpc"
	ModeFull         Mode = "full"
	ModeOptionGreeks Mode = "option_greeks"
)

func (m Mode) valid() bool {
	switch m {
	case ModeLTPC, ModeFull, ModeOptionGreeks:
		return true
	default:
		return false
	}
}

// TokenProvider supplies bearer access tokens for authorizing the WebSocket feed.
type TokenProvider interface {
	Token(ctx context.Context) (string, error)
}

// Tick represents a decoded real-time market tick event.
type Tick struct {
	InstrumentKey string
	LTP           float64
	CP            float64
	Volume        int64
	OI            float64
	TotalVolume   int64
	BuyQty        int64 // total buy order-book quantity (tbq)
	SellQty       int64 // total sell order-book quantity (tsq)
	ExchangeTS    time.Time
	RecvTS        time.Time
	Mode          string
}

// Config configures a feed.Client.
type Config struct {
	AuthorizeURL string
	HTTPClient   *http.Client
	Tokens       TokenProvider
	Logger       *slog.Logger
	Metrics      *Metrics
	TickBuffer   int
	PongTimeout  time.Duration
	MinBackoff   time.Duration
	MaxBackoff   time.Duration
	Now          func() time.Time
}

type controlMethod string

const (
	methodSubscribe   controlMethod = "sub"
	methodUnsubscribe controlMethod = "unsub"
	methodChangeMode  controlMethod = "change_mode"
)

type controlMessage struct {
	GUID   string      `json:"guid"`
	Method string      `json:"method"`
	Data   controlData `json:"data"`
}

type controlData struct {
	Mode           string   `json:"mode,omitempty"`
	InstrumentKeys []string `json:"instrumentKeys"`
}

type controlReq struct {
	msg  controlMessage
	done chan error
}

type authorizeResponse struct {
	Status string `json:"status"`
	Data   struct {
		AuthorizedRedirectURI string `json:"authorized_redirect_uri"`
	} `json:"data"`
}
