package paperledger

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	paperstore "github.com/strategy-street/api/internal/store/paper"
)

type OrderType string

const (
	OrderTypeMarket OrderType = "MARKET"
	OrderTypeLimit  OrderType = "LIMIT"
	OrderTypeSL     OrderType = "SL"
	OrderTypeSLM    OrderType = "SL-M"
)

type TimeInForce string

const (
	TIFDay TimeInForce = "DAY"
	TIFIOC TimeInForce = "IOC"
)

type OrderStatus string

const (
	OrderStatusPending   OrderStatus = "PENDING"
	OrderStatusTriggered OrderStatus = "TRIGGERED"
	OrderStatusFilled    OrderStatus = "FILLED"
	OrderStatusRejected  OrderStatus = "REJECTED"
	OrderStatusCancelled OrderStatus = "CANCELLED"
	OrderStatusExpired   OrderStatus = "EXPIRED"
)

type EvalStatus string

const (
	EvalStatusEvaluated EvalStatus = "EVALUATED"
	EvalStatusSkipped   EvalStatus = "SKIPPED"
	EvalStatusTimeout   EvalStatus = "TIMEOUT"
)

// Order represents a row in paper_orders.
type Order struct {
	ID           string      `json:"id"`
	DeploymentID string      `json:"deployment_id"`
	BucketTime   time.Time   `json:"bucket_time"`
	Side         string      `json:"side"`
	OrderType    OrderType   `json:"order_type"`
	TIF          TimeInForce `json:"tif"`
	Qty          int         `json:"qty"`
	LimitPrice   *float64    `json:"limit_price,omitempty"`
	TriggerPrice *float64    `json:"trigger_price,omitempty"`
	Status       OrderStatus `json:"status"`
	FilledQty    int         `json:"filled_qty"`
	FilledPrice  *float64    `json:"filled_price,omitempty"`
	Charges      float64     `json:"charges"`
	RejectReason string      `json:"reject_reason,omitempty"`
	CreatedAt    time.Time   `json:"created_at"`
	UpdatedAt    time.Time   `json:"updated_at"`
}

// Trade represents a closed round-trip trade in paper_trades (spec §5.3).
type Trade struct {
	ID              string    `json:"id"`
	DeploymentID    string    `json:"deployment_id"`
	Side            string    `json:"side"`
	EntryTime       time.Time `json:"entry_time"`
	EntryPrice      float64   `json:"entry_price"`
	ExitTime        time.Time `json:"exit_time"`
	ExitPrice       float64   `json:"exit_price"`
	Qty             int       `json:"qty"`
	GrossPnl        float64   `json:"gross_pnl"`
	ChargesAndTaxes float64   `json:"charges_and_taxes"`
	NetPnl          float64   `json:"net_pnl"`
	IsWin           bool      `json:"is_win"`
}

// LedgerEvent represents an append-only row in paper_ledger_events.
type LedgerEvent struct {
	DeploymentID string          `json:"deployment_id"`
	Seq          int64           `json:"seq"`
	BucketTime   time.Time       `json:"bucket_time"`
	EventType    string          `json:"event_type"`
	Payload      json.RawMessage `json:"payload"`
	EventHash    string          `json:"event_hash"`
}

// ActiveDeploymentRuntime holds deployment metadata + stock tick/lot + source_ref needed by the engine.
type ActiveDeploymentRuntime struct {
	paperstore.Deployment
	LotSize       int
	TickSize      float64
	SourceRef     string
	LastBarTime   *time.Time
	Wallet        paperstore.Wallet
	OpenPositions []paperstore.Position
	RestingOrders []Order
}

// ComputeEventHash produces a deterministic SHA-256 hex digest for a ledger event.
func ComputeEventHash(seq int64, bucketTime time.Time, eventType string, payload []byte) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d|%d|%s|", seq, bucketTime.UTC().UnixNano(), eventType)
	h.Write(payload)
	return hex.EncodeToString(h.Sum(nil))
}

// Store defines the persistence contract for the deterministic paper-trading engine.
type Store interface {
	TryClaimBarEvaluation(ctx context.Context, deploymentID string, bucketTime time.Time) (bool, error)
	UpdateBarEvaluation(ctx context.Context, deploymentID string, bucketTime time.Time, signal int, status EvalStatus, reason string) error
	CreateOrder(ctx context.Context, order Order) (Order, error)
	UpdateOrder(ctx context.Context, order Order) error
	ListRestingOrders(ctx context.Context, deploymentID string) ([]Order, error)
	InsertTrade(ctx context.Context, trade Trade) (Trade, error)
	ListTrades(ctx context.Context, deploymentID string) ([]Trade, error)
	AppendLedgerEvent(ctx context.Context, deploymentID string, bucketTime time.Time, eventType string, payload any) (LedgerEvent, error)
	ListLedgerEvents(ctx context.Context, deploymentID string) ([]LedgerEvent, error)
	LoadActiveDeployments(ctx context.Context) ([]ActiveDeploymentRuntime, error)
}
