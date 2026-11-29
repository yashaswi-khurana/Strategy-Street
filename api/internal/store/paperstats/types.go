package paperstats

import (
	"context"

	"github.com/strategy-street/api/internal/store/paperledger"
)

// DeploymentSummary is a single O(1) row in GET /api/v1/paper-trading/summary.
type DeploymentSummary struct {
	DeploymentID       string  `json:"deployment_id"`
	Symbol             string  `json:"symbol"`
	Timeframe          string  `json:"timeframe"`
	Status             string  `json:"status"`
	InitialCapital     float64 `json:"initial_capital"`
	Equity             float64 `json:"equity"`
	Cash               float64 `json:"cash"`
	RealizedPnl        float64 `json:"realized_pnl"`
	UnrealizedPnl      float64 `json:"unrealized_pnl"`
	TotalReturnPct     float64 `json:"total_return_pct"`
	WinRatePct         float64 `json:"win_rate_pct"`
	TotalTrades        int     `json:"total_trades"`
	Wins               int     `json:"wins"`
	Losses             int     `json:"losses"`
	ProfitFactor       float64 `json:"profit_factor"`
	MaxDrawdownPct     float64 `json:"max_drawdown_pct"`
	AvgHoldingPeriod   int64   `json:"avg_holding_period"`
}

// PortfolioSummary aggregates all deployments for a user.
type PortfolioSummary struct {
	InitialCapital   float64             `json:"initial_capital"`
	Equity           float64             `json:"equity"`
	Cash             float64             `json:"cash"`
	RealizedPnl      float64             `json:"realized_pnl"`
	UnrealizedPnl    float64             `json:"unrealized_pnl"`
	TotalReturnPct   float64             `json:"total_return_pct"`
	WinRatePct       float64             `json:"win_rate_pct"`
	TotalTrades      int                 `json:"total_trades"`
	Wins             int                 `json:"wins"`
	Losses           int                 `json:"losses"`
	ProfitFactor     float64             `json:"profit_factor"`
	MaxDrawdownPct   float64             `json:"max_drawdown_pct"`
	AvgHoldingPeriod int64               `json:"avg_holding_period"`
	Deployments      []DeploymentSummary `json:"deployments"`
}

// TradesPage is returned by keyset-paginated GET /deployments/{id}/trades.
type TradesPage struct {
	Trades     []paperledger.Trade `json:"trades"`
	NextCursor string              `json:"next_cursor,omitempty"`
}

// EquityPoint is a single IST-ordered point on GET /deployments/{id}/equity-curve.
type EquityPoint struct {
	TimeIST string  `json:"time_ist"`
	Equity  float64 `json:"equity"`
}

// ReconcileDelta records a mismatch repaired by ReconcileAll.
type ReconcileDelta struct {
	DeploymentID string  `json:"deployment_id"`
	OldTrades    int     `json:"old_trades"`
	NewTrades    int     `json:"new_trades"`
	OldWinRate   float64 `json:"old_win_rate_pct"`
	NewWinRate   float64 `json:"new_win_rate_pct"`
}

// Store defines the O(1) summary, keyset trades, equity curve, and reconciliation contract.
type Store interface {
	GetSummary(ctx context.Context, userID string) (*PortfolioSummary, error)
	ListTradesKeyset(ctx context.Context, deploymentID, userID, cursor string, limit int) (*TradesPage, error)
	GetEquityCurve(ctx context.Context, deploymentID, userID, tf string) ([]EquityPoint, error)
	ReconcileAll(ctx context.Context) ([]ReconcileDelta, error)
}
