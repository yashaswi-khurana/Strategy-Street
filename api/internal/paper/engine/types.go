package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"

	"github.com/strategy-street/api/internal/marketdata/agg"
	"github.com/strategy-street/api/internal/paper"
	"github.com/strategy-street/api/internal/paper/costs"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/store/paperledger"
)

const (
	EventTradeExecuted     paper.EventType = "TradeExecuted"
	EventOrderRejected     paper.EventType = "OrderRejected"
	EventBarSkipped        paper.EventType = "BarSkipped"
	EventEvaluationTimeout paper.EventType = "EvaluationTimeout"
)

var (
	ErrEvaluationTimeout = errors.New("engine: evaluator timed out")
	ErrNotWarmedUp       = errors.New("engine: warmup incomplete")
)

// TradeExecuted is emitted on the bus when a fill executes.
type TradeExecuted struct {
	DeploymentID string    `json:"deployment_id"`
	StockID      int64     `json:"stock_id"`
	Symbol       string    `json:"symbol"`
	Side         string    `json:"side"`
	Qty          int       `json:"qty"`
	Price        float64   `json:"price"`
	Charges      float64   `json:"charges"`
	BucketTime   time.Time `json:"bucket_time"`
}

func (TradeExecuted) EventType() paper.EventType { return EventTradeExecuted }

// OrderRejected is emitted when an order is rejected (e.g., pre-trade hook or zero bar volume).
type OrderRejected struct {
	DeploymentID string    `json:"deployment_id"`
	Reason       string    `json:"reason"`
	BucketTime   time.Time `json:"bucket_time"`
}

func (OrderRejected) EventType() paper.EventType { return EventOrderRejected }

// BarSkipped is emitted when a bar is skipped (e.g. warmup incomplete or market closed).
type BarSkipped struct {
	DeploymentID string    `json:"deployment_id"`
	Reason       string    `json:"reason"`
	BucketTime   time.Time `json:"bucket_time"`
}

func (BarSkipped) EventType() paper.EventType { return EventBarSkipped }

// EvaluationTimeout is emitted when the Python evaluator exceeds its timeout.
type EvaluationTimeout struct {
	DeploymentID string    `json:"deployment_id"`
	BucketTime   time.Time `json:"bucket_time"`
	Err          string    `json:"error"`
}

func (EvaluationTimeout) EventType() paper.EventType { return EventEvaluationTimeout }

// EvaluateRequest is sent to the Python strategy evaluator on each closed bar.
type EvaluateRequest struct {
	DeploymentID      string           `json:"deployment_id"`
	StrategyVersionID string           `json:"strategy_version_id"`
	SourceRef         string           `json:"source_ref"`
	Symbol            string           `json:"symbol"`
	Timeframe         string           `json:"timeframe"`
	ActivatedAt       *time.Time       `json:"activated_at,omitempty"`
	Bars              []candles.Candle `json:"bars"`
}

// Decision is returned by the Python strategy evaluator.
type Decision struct {
	Signal      int                `json:"signal"` // 1 = BUY, -1 = SELL, 0 = HOLD
	OrderType   string             `json:"order_type,omitempty"`
	TIF         string             `json:"tif,omitempty"`
	LimitPrice  *float64           `json:"limit_price,omitempty"`
	Trigger     *float64           `json:"trigger_price,omitempty"`
	Indicators  map[string]float64 `json:"indicators,omitempty"`
	Diagnostics []string           `json:"diagnostics,omitempty"`
}

// Evaluator evaluates a closed bar window and returns a trading Decision.
type Evaluator interface {
	EvaluateBar(ctx context.Context, req EvaluateRequest) (Decision, error)
}

// TimeoutEvaluator wraps an Evaluator with a strict timeout and single retry on transient non-timeout errors.
type TimeoutEvaluator struct {
	Inner   Evaluator
	Timeout time.Duration
}

// EvaluateBar executes Inner.EvaluateBar with Timeout; retries once on non-timeout error.
func (t *TimeoutEvaluator) EvaluateBar(ctx context.Context, req EvaluateRequest) (Decision, error) {
	timeout := t.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		callCtx, cancel := context.WithTimeout(ctx, timeout)
		dec, err := t.Inner.EvaluateBar(callCtx, req)
		cancel()
		if err == nil {
			return dec, nil
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return Decision{}, fmt.Errorf("%w: %v", ErrEvaluationTimeout, err)
		}
		lastErr = err
	}
	return Decision{}, lastErr
}

// WarmupLoader fetches missing warmup history (e.g. from a vendor) when the DB
// does not yet hold enough bars to warm a deployment.
type WarmupLoader func(ctx context.Context, stockID int, symbol string, tf candles.Timeframe, from, to time.Time) ([]candles.Candle, error)

// DedupeStore prevents duplicate bar evaluations across restarts/deliveries.
type DedupeStore interface {
	TryClaim(ctx context.Context, deploymentID string, bucketTime time.Time) (bool, error)
}

// RedisDedupeStore implements DedupeStore using Redis SETNX paper:done:<dep>:<ts>.
type RedisDedupeStore struct {
	Client *redis.Client
	TTL    time.Duration
}

func (r *RedisDedupeStore) TryClaim(ctx context.Context, deploymentID string, bucketTime time.Time) (bool, error) {
	if r == nil || r.Client == nil {
		return true, nil
	}
	ttl := r.TTL
	if ttl <= 0 {
		ttl = 7 * 24 * time.Hour
	}
	key := fmt.Sprintf("paper:done:%s:%d", deploymentID, bucketTime.UTC().Unix())
	ok, err := r.Client.SetNX(ctx, key, "1", ttl).Result()
	if err != nil {
		return false, err
	}
	return ok, nil
}

// PreTradeRequest is passed to the SS-027 pre-trade risk hook before order submission.
type PreTradeRequest struct {
	DeploymentID string
	Side         string
	Qty          int
	Price        float64
	BucketTime   time.Time
}

// PreTradeHook allows SS-027 risk guards to approve or reject an order.
type PreTradeHook func(ctx context.Context, req PreTradeRequest) error

// LedgerDiff summarizes a deterministic Replay run for SS-028 verification.
type LedgerDiff struct {
	DeploymentID string                    `json:"deployment_id"`
	TradeCount   int                       `json:"trade_count"`
	FinalEquity  float64                   `json:"final_equity"`
	LedgerHash   string                    `json:"ledger_hash"`
	Trades       []paperledger.Trade       `json:"trades"`
	Events       []paperledger.LedgerEvent `json:"events"`
}

// Engine defines the SS-026 deterministic paper-trading engine contract.
type Engine interface {
	OnBarClosed(ctx context.Context, ev agg.BarClosed) error
	OnDeploy(ctx context.Context, ev paper.DeploymentActivated) error
	OnStop(ctx context.Context, ev paper.Event) error
	Replay(ctx context.Context, deploymentID string, bars []agg.BarClosed) (LedgerDiff, error)
}

// SlippageFromConfig builds a deterministic SS-016 SlippageModel from deployment JSON config.
func SlippageFromConfig(raw json.RawMessage) costs.SlippageModel {
	var cfg struct {
		Mode  string  `json:"mode"`
		BPS   float64 `json:"bps"`
		Ticks int     `json:"ticks"`
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &cfg)
	}
	switch cfg.Mode {
	case "ticks":
		if cfg.Ticks > 0 {
			return costs.FixedTicksSlippage{Ticks: cfg.Ticks}
		}
	case "bps":
		if cfg.BPS > 0 {
			rate := decimal.NewFromFloat(cfg.BPS).Div(decimal.NewFromInt(10000))
			return costs.PercentSlippage{Rate: rate}
		}
	}
	// Default: 5 bps adverse slippage matching paper_deployments default.
	return costs.PercentSlippage{Rate: decimal.RequireFromString("0.0005")}
}
