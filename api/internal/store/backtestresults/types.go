package backtestresults

import (
	"context"
	"errors"
	"time"
)

var (
	ErrNotFound     = errors.New("backtest result not found")
	ErrRunFinalised = errors.New("backtest run is finalised and immutable")
	ErrInvalidSort  = errors.New("invalid sort column or order")
	ErrInvalidInput = errors.New("invalid backtest results query")
)

// StockMetric represents a persisted row in backtest_stock_metrics.
type StockMetric struct {
	ID                int64          `json:"id"`
	BacktestRunID     string         `json:"backtest_run_id"`
	StockID           int            `json:"stock_id"`
	Symbol            string         `json:"symbol"`
	SectorID          *int           `json:"sector_id,omitempty"`
	SectorName        *string        `json:"sector_name,omitempty"`
	Timeframe         string         `json:"timeframe"`
	Params            map[string]any `json:"params"`
	RulesVersion      string         `json:"rules_version"`
	CostConfigVersion string         `json:"cost_config_version"`
	TotalTrades       int            `json:"total_trades"`
	WinRatePct        float64        `json:"win_rate_pct"`
	NetPnL            float64        `json:"net_pnl"`
	ReturnPct         float64        `json:"return_pct"`
	ProfitFactor      float64        `json:"profit_factor"`
	SharpeRatio       float64        `json:"sharpe_ratio"`
	SortinoRatio      float64        `json:"sortino_ratio"`
	CalmarRatio       float64        `json:"calmar_ratio"`
	MaxDrawdownPct    float64        `json:"max_drawdown_pct"`
	Expectancy        float64        `json:"expectancy"`
	CAGR              float64        `json:"cagr"`
	AvgHoldingPeriod  float64        `json:"avg_holding_period"`
	TradesURI         string         `json:"trades_uri,omitempty"`
	EquityURI         string         `json:"equity_uri,omitempty"`
	DataSource        string         `json:"data_source,omitempty"`
	DataAsOf          *time.Time     `json:"data_as_of,omitempty"`
	DataFrom          *time.Time     `json:"data_from,omitempty"`
	Error             string         `json:"error,omitempty"`
	DatasetHash       string         `json:"dataset_hash,omitempty"`
	DatasetURI        string         `json:"dataset_uri,omitempty"`
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
}

// SectorSummary represents an aggregated row in backtest_sector_summary.
type SectorSummary struct {
	ID             int64   `json:"id"`
	BacktestRunID  string  `json:"backtest_run_id"`
	SectorID       *int    `json:"sector_id,omitempty"`
	SectorName     *string `json:"sector_name,omitempty"`
	StockCount     int     `json:"stock_count"`
	TradeCount     int     `json:"trade_count"`
	AvgWinRatePct  float64 `json:"avg_win_rate_pct"`
	AvgReturnPct   float64 `json:"avg_return_pct"`
	MedianSharpe   float64 `json:"median_sharpe"`
	BestStockID    *int    `json:"best_stock_id,omitempty"`
	BestSymbol     *string `json:"best_symbol,omitempty"`
	CompositeScore float64 `json:"composite_score"`
}

// ListQuery configures keyset-paginated results queries.
type ListQuery struct {
	Sort   string
	Order  string
	Limit  int
	Cursor string
}

// ListPage is a keyset-paginated page of StockMetric rows.
type ListPage struct {
	Results    []*StockMetric `json:"results"`
	NextCursor string         `json:"next_cursor,omitempty"`
	HasMore    bool           `json:"has_more"`
}

// RunSummary aggregates run-level metrics, distribution stats, and best/worst stocks.
type RunSummary struct {
	BacktestRunID    string           `json:"backtest_run_id"`
	StockCount       int              `json:"stock_count"`
	TotalTrades      int              `json:"total_trades"`
	ProfitableStocks int              `json:"profitable_stocks"`
	AvgWinRatePct    float64          `json:"avg_win_rate_pct"`
	AvgReturnPct     float64          `json:"avg_return_pct"`
	MedianSharpe     float64          `json:"median_sharpe"`
	BestStock        *StockMetric     `json:"best_stock,omitempty"`
	WorstStock       *StockMetric     `json:"worst_stock,omitempty"`
	Sectors          []*SectorSummary `json:"sectors"`
}

// CompareCell holds a stock's metric for one run or a missing marker.
type CompareCell struct {
	RunID   string       `json:"run_id"`
	Missing bool         `json:"missing"`
	Metric  *StockMetric `json:"metric,omitempty"`
}

// CompareRow aligns metrics for one symbol across multiple runs.
type CompareRow struct {
	Symbol string        `json:"symbol"`
	Runs   []CompareCell `json:"runs"`
}

// CompareResult is the side-by-side comparison response.
type CompareResult struct {
	RunIDs []string     `json:"run_ids"`
	Rows   []CompareRow `json:"rows"`
}

// Store defines the persistence and query contract for backtest results.
type Store interface {
	UpsertStockMetric(ctx context.Context, m *StockMetric) error
	FinaliseRun(ctx context.Context, runID string) ([]*SectorSummary, error)
	ListResults(ctx context.Context, runID string, q ListQuery) (*ListPage, error)
	GetResultBySymbol(ctx context.Context, runID, symbol string) (*StockMetric, error)
	GetSummary(ctx context.Context, runID string) (*RunSummary, error)
	CompareRuns(ctx context.Context, runIDs []string) (*CompareResult, error)
}
