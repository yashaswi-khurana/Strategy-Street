package ws

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/strategy-street/api/internal/marketdata/agg"
	"github.com/strategy-street/api/internal/marketdata/submgr"
	"github.com/strategy-street/api/internal/store/candles"
)

// FrameType identifies the kind of server -> client WebSocket frame.
type FrameType string

const (
	FrameSnapshot         FrameType = "SNAPSHOT"
	FrameCandle           FrameType = "CANDLE"
	FrameTick             FrameType = "TICK"
	FrameIndicator        FrameType = "INDICATOR"
	FrameTrade            FrameType = "TRADE"
	FramePaperStats       FrameType = "PAPER_STATS"
	FrameBackfillProgress FrameType = "BACKFILL_PROGRESS"
	FrameBacktestProgress FrameType = "BACKTEST_PROGRESS"
	FrameError            FrameType = "ERROR"
	FramePong             FrameType = "PONG"
)

// ClientMessageType identifies the kind of client -> server WebSocket message.
type ClientMessageType string

const (
	ClientSubscribeView   ClientMessageType = "SUBSCRIBE_VIEW"
	ClientUnsubscribeView ClientMessageType = "UNSUBSCRIBE_VIEW"
	ClientPing            ClientMessageType = "PING"
)

// DisconnectReason classifies why a WebSocket connection was terminated.
type DisconnectReason string

const (
	ReasonClientClosed      DisconnectReason = "client_closed"
	ReasonSlowConsumer      DisconnectReason = "slow_consumer"
	ReasonPingTimeout       DisconnectReason = "ping_timeout"
	ReasonServerShutdown    DisconnectReason = "server_shutdown"
	ReasonReadError         DisconnectReason = "read_error"
	ReasonWriteError        DisconnectReason = "write_error"
	ReasonAuthFailed        DisconnectReason = "auth_failed"
	ReasonConnLimitExceeded DisconnectReason = "conn_limit_exceeded"
)

// ClientMessage is a JSON command sent from the Angular client to /ws/market-stream.
type ClientMessage struct {
	Type       ClientMessageType `json:"type"`
	Event      ClientMessageType `json:"event,omitempty"` // Legacy alias from platform doc §7.
	Stock      string            `json:"stock,omitempty"`
	TF         string            `json:"tf,omitempty"`
	StrategyID string            `json:"strategy_id,omitempty"`
}

func (m ClientMessage) effectiveType() ClientMessageType {
	if m.Type != "" {
		return m.Type
	}
	return m.Event
}

// Frame is the typed server -> client WebSocket envelope.
// Every frame carries a per-connection monotonic Seq and UTC TS.
type Frame struct {
	Type             FrameType                `json:"type"`
	Seq              uint64                   `json:"seq"`
	TS               time.Time                `json:"ts"`
	Stock            string                   `json:"stock,omitempty"`
	TF               candles.Timeframe        `json:"tf,omitempty"`
	Candles          []candles.Candle         `json:"candles,omitempty"`
	Candle           *candles.Candle          `json:"candle,omitempty"`
	LTP              *float64                 `json:"ltp,omitempty"`
	Volume           *int64                   `json:"volume,omitempty"`
	OI               *float64                 `json:"oi,omitempty"`
	BuyQty           *int64                   `json:"buy_qty,omitempty"`
	SellQty          *int64                   `json:"sell_qty,omitempty"`
	Name             string                   `json:"name,omitempty"`
	Value            json.RawMessage          `json:"value,omitempty"`
	StrategyID       string                   `json:"strategy_id,omitempty"`
	Trade            json.RawMessage          `json:"trade,omitempty"`
	PaperStats       *PaperStatsPayload       `json:"paper_stats,omitempty"`
	Backfill         *BackfillPayload         `json:"backfill,omitempty"`
	BacktestProgress *BacktestProgressPayload `json:"backtest_progress,omitempty"`
	Error            *ErrorPayload            `json:"error,omitempty"`
}

// PaperStatsPayload streams throttled paper deployment stats over /ws/market-stream.
type PaperStatsPayload struct {
	DeploymentID string  `json:"deployment_id"`
	Equity       float64 `json:"equity"`
	WinRatePct   float64 `json:"win_rate_pct"`
	Trades       int     `json:"trades"`
	DayPnl       float64 `json:"day_pnl"`
}

// BacktestProgressPayload reports backtest run progress over the WebSocket stream.
type BacktestProgressPayload struct {
	RunID         string  `json:"run_id"`
	Done          int     `json:"done"`
	Total         int     `json:"total"`
	Percent       float64 `json:"percent"`
	CurrentSymbol string  `json:"current_symbol,omitempty"`
	EtaSeconds    float64 `json:"eta_seconds"`
	Status        string  `json:"status"`
}

// BackfillPayload reports backfill progress over the WebSocket stream.
type BackfillPayload struct {
	BarsFetched  int64  `json:"bars_fetched"`
	BarsExpected int64  `json:"bars_expected"`
	Status       string `json:"status,omitempty"`
}

// ErrorPayload describes a non-fatal protocol or subscription error sent to the client.
type ErrorPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Hub is the client-facing WebSocket market-stream hub.
// Broadcast is kept behind an interface to allow swapping in Redis pub/sub for multi-node fan-out later.
type Hub interface {
	HandleConn(ctx context.Context, w http.ResponseWriter, r *http.Request)
	Broadcast(stockID int32, msg Frame)
	BroadcastAll(msg Frame)
	Stats() HubStats
}

// HubStats reports point-in-time diagnostics for the WebSocket hub.
type HubStats struct {
	ActiveConns     int                         `json:"active_conns"`
	ActiveRooms     int                         `json:"active_rooms"`
	DroppedTotal    map[FrameType]uint64        `json:"dropped_total"`
	DisconnectTotal map[DisconnectReason]uint64 `json:"disconnect_total"`
}

// StockResolver maps between trading symbols (e.g. "TCS") and internal stock IDs.
type StockResolver interface {
	ResolveSymbol(ctx context.Context, symbol string) (int32, error)
}

// SnapshotProvider returns buffered candles in ascending bucket_time order for (stockID, tf).
type SnapshotProvider interface {
	Snapshot(stockID int32, tf candles.Timeframe) []candles.Candle
}

// SubManager manages refcounted vendor feed subscriptions.
type SubManager interface {
	Acquire(ctx context.Context, source submgr.Source, stockID int32) error
	Release(source submgr.Source, stockID int32)
	ReleaseAll(source submgr.Source)
}

// AuthFunc authenticates an incoming WebSocket upgrade request and returns the user ID.
type AuthFunc func(r *http.Request) (userID string, err error)

// Config configures a MarketHub.
type Config struct {
	SubMgr             SubManager
	Stocks             StockResolver
	Snapshots          SnapshotProvider
	Bus                *agg.EventBus
	Auth               AuthFunc
	MaxConnsPerUser    int
	QueueSize          int
	MaxOverflows       int
	MaxTickOverflows   int
	SnapshotLimit      int
	PingInterval       time.Duration
	PongTimeout        time.Duration
	WriteTimeout       time.Duration
	WriteStallTimeout  time.Duration
	InsecureSkipOrigin bool
	Logger             *slog.Logger
	Metrics            *Metrics
}
