package analytics

import (
	"context"
	"errors"
	"time"

	"github.com/strategy-street/api/internal/analytics/scoring"
)

var (
	ErrNotFound     = errors.New("analytics: resource not found")
	ErrInvalidInput = errors.New("analytics: invalid query parameter")
)

// RunContext labels the exact run a sector leaderboard belongs to (scores are per-run only).
type RunContext struct {
	RunID             string    `json:"run_id"`
	StrategyID        string    `json:"strategy_id"`
	StrategyVersionID string    `json:"strategy_version_id"`
	VersionNumber     int       `json:"version_number"`
	Timeframe         string    `json:"timeframe"`
	From              time.Time `json:"from"`
	To                time.Time `json:"to"`
}

// SectorLeaderboardRow represents one sector's persisted score, rank, metrics, and breakdown.
type SectorLeaderboardRow struct {
	SectorID         *int                   `json:"sector_id,omitempty"`
	SectorName       string                 `json:"sector_name"`
	Rank             int                    `json:"rank"`
	CompositeScore   float64                `json:"composite_score"`
	InsufficientData bool                   `json:"insufficient_data"`
	StockCount       int                    `json:"stock_count"`
	TradeCount       int                    `json:"trade_count"`
	AvgWinRatePct    float64                `json:"avg_win_rate_pct"`
	AvgReturnPct     float64                `json:"avg_return_pct"`
	MedianSharpe     float64                `json:"median_sharpe"`
	AvgProfitFactor  float64                `json:"avg_profit_factor"`
	AvgMaxDrawdown   float64                `json:"avg_max_drawdown_pct"`
	NetPnL           float64                `json:"net_pnl"`
	BestStockID      *int                   `json:"best_stock_id,omitempty"`
	BestSymbol       *string                `json:"best_symbol,omitempty"`
	ScoreBreakdown   scoring.ScoreBreakdown `json:"score_breakdown"`
}

// SectorLeaderboardResponse is returned by GET /api/v1/analytics/sectors/{strategy_id}.
type SectorLeaderboardResponse struct {
	Run         RunContext             `json:"run"`
	ScoringMeta scoring.ScoringMeta    `json:"scoring_meta"`
	Sectors     []SectorLeaderboardRow `json:"sectors"`
}

// BestStrategyRow represents one ranked strategy for a given stock and timeframe.
type BestStrategyRow struct {
	StockID            int      `json:"stock_id"`
	Symbol             string   `json:"symbol"`
	Timeframe          string   `json:"timeframe"`
	StrategyID         string   `json:"strategy_id"`
	StrategyName       string   `json:"strategy_name"`
	StrategyVersionID  string   `json:"strategy_version_id"`
	VersionNumber      int      `json:"version_number"`
	BacktestRunID      string   `json:"backtest_run_id"`
	CompositeScore     float64  `json:"composite_score"`
	WinRatePct         float64  `json:"win_rate_pct"`
	SharpeRatio        float64  `json:"sharpe_ratio"`
	ProfitFactor       float64  `json:"profit_factor"`
	NetPnL             float64  `json:"net_pnl"`
	ReturnPct          float64  `json:"return_pct"`
	MaxDrawdownPct     float64  `json:"max_drawdown_pct"`
	TotalTrades        int      `json:"total_trades"`
	InsufficientData   bool     `json:"insufficient_data"`
	LivePaperWinRate   *float64 `json:"live_paper_win_rate_pct,omitempty"`
	PaperStatus        *string  `json:"paper_status,omitempty"`
}

// BestStrategiesResponse is returned by GET /api/v1/analytics/stocks/{symbol}/best-strategies.
type BestStrategiesResponse struct {
	Symbol     string            `json:"symbol"`
	Timeframe  string            `json:"timeframe"`
	Strategies []BestStrategyRow `json:"strategies"`
}

// Store defines the analytics persistence and query contract.
type Store interface {
	ScoreRun(ctx context.Context, runID string) error
	GetSectorLeaderboard(ctx context.Context, strategyID, timeframe, runID string) (*SectorLeaderboardResponse, error)
	GetBestStrategies(ctx context.Context, symbol, timeframe string, limit int) (*BestStrategiesResponse, error)
}
