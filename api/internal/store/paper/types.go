package paper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/strategy-street/api/internal/paper/sizing"
)

// Status represents the lifecycle state of a paper trading deployment.
type Status string

const (
	StatusDraft  Status = "DRAFT"
	StatusActive Status = "ACTIVE"
	StatusPaused Status = "PAUSED"
	StatusKilled Status = "KILLED"
)

// AllStatuses lists every valid deployment status in lifecycle order.
var AllStatuses = []Status{StatusDraft, StatusActive, StatusPaused, StatusKilled}

// Valid reports whether s is a known deployment status.
func (s Status) Valid() bool {
	switch s {
	case StatusDraft, StatusActive, StatusPaused, StatusKilled:
		return true
	default:
		return false
	}
}

// CanTransition reports whether transitioning from -> to is permitted by the state machine:
// DRAFT -> ACTIVE | KILLED
// ACTIVE -> PAUSED | KILLED
// PAUSED -> ACTIVE | KILLED
// KILLED -> (none, terminal)
func CanTransition(from, to Status) bool {
	switch from {
	case StatusDraft:
		return to == StatusActive || to == StatusKilled
	case StatusActive:
		return to == StatusPaused || to == StatusKilled
	case StatusPaused:
		return to == StatusActive || to == StatusKilled
	case StatusKilled:
		return false
	default:
		return false
	}
}

var (
	ErrNotFound                  = errors.New("paper: deployment not found")
	ErrForbidden                 = errors.New("paper: deployment does not belong to user")
	ErrIllegalTransition         = errors.New("paper: illegal state transition")
	ErrDuplicateActiveDeployment = errors.New("paper: an ACTIVE deployment already exists for this strategy_version_id, stock_id, and timeframe")
	ErrInactiveStock             = errors.New("paper: stock is inactive")
	ErrUnsupportedTimeframe      = errors.New("paper: unsupported timeframe")
	ErrCapitalBelowMinimum       = errors.New("paper: initial_capital must be at least 10000")
	ErrMaxDeploymentsExceeded    = errors.New("paper: max deployments per user exceeded")
	ErrNotionalBudgetExceeded    = errors.New("paper: user notional capital budget exceeded")
	ErrInsufficientCash          = errors.New("paper: insufficient cash in wallet")
	ErrInvalidInput              = errors.New("paper: invalid input")
)

// TransitionError describes an illegal state transition, naming both current and attempted states.
type TransitionError struct {
	From Status `json:"current_state"`
	To   Status `json:"attempted_state"`
}

func (e *TransitionError) Error() string {
	return fmt.Sprintf("illegal state transition from %s to %s", e.From, e.To)
}

func (e *TransitionError) Is(target error) bool {
	return target == ErrIllegalTransition
}

// FillSide represents the direction of an executed fill.
type FillSide string

const (
	FillSideBuy  FillSide = "BUY"
	FillSideSell FillSide = "SELL"
)

// LimitsConfig configures per-user paper trading guardrails.
type LimitsConfig struct {
	MinCapital            float64
	MaxDeploymentsPerUser int
	UserNotionalBudget    float64
	DefaultCostVersion    string
	DefaultSlippageJSON   json.RawMessage
	DefaultRiskJSON       json.RawMessage
}

// DefaultLimitsConfig returns sensible production defaults for paper trading guardrails.
func DefaultLimitsConfig() LimitsConfig {
	return LimitsConfig{
		MinCapital:            10000,
		MaxDeploymentsPerUser: 20,
		UserNotionalBudget:    10_000_000,
		DefaultCostVersion:    "v1",
		DefaultSlippageJSON:   json.RawMessage(`{"mode":"bps","bps":5}`),
		DefaultRiskJSON:       json.RawMessage(`{"daily_max_loss_pct":5}`),
	}
}

// Deployment represents a row in paper_deployments.
type Deployment struct {
	ID                string          `json:"id"`
	UserID            string          `json:"user_id"`
	StrategyVersionID string          `json:"strategy_version_id"`
	StockID           int64           `json:"stock_id"`
	Symbol            string          `json:"symbol,omitempty"`
	InstrumentKey     string          `json:"instrument_key,omitempty"`
	Timeframe         string          `json:"timeframe"`
	InitialCapital    float64         `json:"initial_capital"`
	CurrentEquity     float64         `json:"current_equity"`
	SizingMode        sizing.Mode     `json:"sizing_mode"`
	SizingValue       float64         `json:"sizing_value"`
	MaxPositions      int             `json:"max_positions"`
	AllowShort        bool            `json:"allow_short"`
	CostConfigVersion string          `json:"cost_config_version"`
	SlippageConfig    json.RawMessage `json:"slippage_config"`
	RiskConfig        json.RawMessage `json:"risk_config"`
	Status            Status          `json:"status"`
	WinRatePct        float64         `json:"win_rate_pct"`
	TotalTrades       int             `json:"total_trades"`
	CreatedAt         time.Time       `json:"created_at"`
	ActivatedAt       *time.Time      `json:"activated_at,omitempty"`
	PausedAt          *time.Time      `json:"paused_at,omitempty"`
	KilledAt          *time.Time      `json:"killed_at,omitempty"`
	KillReason        string          `json:"kill_reason,omitempty"`
}

// Wallet represents a row in paper_wallets.
type Wallet struct {
	DeploymentID   string    `json:"deployment_id"`
	InitialCapital float64   `json:"initial_capital"`
	Cash           float64   `json:"cash"`
	Equity         float64   `json:"equity"`
	RealizedPnl    float64   `json:"realized_pnl"`
	UnrealizedPnl  float64   `json:"unrealized_pnl"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// Position represents an open position snapshot in paper_positions.
type Position struct {
	ID            string    `json:"id"`
	DeploymentID  string    `json:"deployment_id"`
	StockID       int64     `json:"stock_id"`
	Side          string    `json:"side"`
	Qty           int       `json:"qty"`
	AvgEntryPrice float64   `json:"avg_entry_price"`
	UnrealizedPnl float64   `json:"unrealized_pnl"`
	OpenedAt      time.Time `json:"opened_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// DeploymentDetail bundles a deployment with its wallet and open positions.
type DeploymentDetail struct {
	Deployment
	Wallet    Wallet     `json:"wallet"`
	Positions []Position `json:"positions"`
}

// CreateDeploymentInput holds validated inputs to create a DRAFT deployment + wallet.
type CreateDeploymentInput struct {
	UserID            string
	StrategyVersionID string
	StockID           int64
	Timeframe         string
	InitialCapital    float64
	SizingMode        sizing.Mode
	SizingValue       float64
	MaxPositions      int
	AllowShort        bool
	CostConfigVersion string
	SlippageConfig    json.RawMessage
	RiskConfig        json.RawMessage
}

// ListFilter filters deployments returned by ListDeployments.
type ListFilter struct {
	UserID            string
	Status            Status
	StockID           int64
	StrategyVersionID string
	Timeframe         string
	Limit             int
	Offset            int
}

// ApplyFillInput represents a single fill event applied to a deployment's wallet.
type ApplyFillInput struct {
	FillID  string
	Side    FillSide
	Qty     int
	Price   float64
	Charges float64
}

// Store defines the persistence contract for paper deployments, wallets, and positions.
type Store interface {
	CreateDeployment(ctx context.Context, input CreateDeploymentInput) (*DeploymentDetail, error)
	GetDeployment(ctx context.Context, id, userID string) (*DeploymentDetail, error)
	ListDeployments(ctx context.Context, filter ListFilter) ([]Deployment, error)
	Activate(ctx context.Context, id, userID string) (*Deployment, error)
	Pause(ctx context.Context, id, userID string) (*Deployment, error)
	PauseWithReason(ctx context.Context, id, userID, reason string) (*Deployment, error)
	Resume(ctx context.Context, id, userID string) (*Deployment, error)
	Kill(ctx context.Context, id, userID, reason string) (*Deployment, error)
	ApplyFill(ctx context.Context, deploymentID string, fill ApplyFillInput) (*Wallet, error)
}
