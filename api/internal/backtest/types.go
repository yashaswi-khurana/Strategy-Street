package backtest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/strategy-street/api/internal/backfill"
	"github.com/strategy-street/api/internal/httpapi/ws"
	"github.com/strategy-street/api/internal/queue"
	"github.com/strategy-street/api/internal/store/backtestresults"
	"github.com/strategy-street/api/internal/store/backtests"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/store/metadata"
	"github.com/strategy-street/api/internal/store/strategies"
	"github.com/strategy-street/api/internal/upstox/historical"
)

var (
	// ErrInvalidRequest indicates malformed or invalid run parameters.
	ErrInvalidRequest = errors.New("invalid backtest run request")
	// ErrEmptyUniverse indicates no active stocks matched the universe filter.
	ErrEmptyUniverse = errors.New("no active stocks matched universe filter")
	// ErrVersionNotFound indicates the requested strategy_version_id does not exist.
	ErrVersionNotFound = errors.New("strategy version not found")
)

// UnderCoveredSymbol describes a symbol that failed the coverage pre-flight check.
type UnderCoveredSymbol struct {
	Symbol            string     `json:"symbol"`
	StockID           int64      `json:"stock_id"`
	EarliestAvailable *time.Time `json:"earliest_available,omitempty"`
	MissingGaps       int        `json:"missing_gaps"`
	WarmupRequired    bool       `json:"warmup_required"`
}

// InsufficientCoverageError is returned (HTTP 422) when coverage is below threshold and allow_partial is false.
type InsufficientCoverageError struct {
	WarmupRequired bool                 `json:"warmup_required"`
	Symbols        []UnderCoveredSymbol `json:"symbols"`
	Threshold      float64              `json:"threshold"`
}

func (e *InsufficientCoverageError) Error() string {
	return fmt.Sprintf("insufficient data coverage for %d symbol(s); warmup required", len(e.Symbols))
}

// StartRunRequest represents the POST /api/v1/backtests/run payload.
type StartRunRequest struct {
	UserID            string         `json:"-"`
	StrategyVersionID string         `json:"strategy_version_id"`
	Timeframe         string         `json:"timeframe"`
	From              time.Time      `json:"from"`
	To                time.Time      `json:"to"`
	SectorIDs         []int64        `json:"sector_ids,omitempty"`
	Symbols           []string       `json:"symbols,omitempty"`
	Params            map[string]any `json:"params,omitempty"`
	AllowPartial      bool           `json:"allow_partial,omitempty"`
	ReuseCompleted    bool           `json:"reuse_completed,omitempty"`
}

// StartRunResponse represents the 202 (or 200 if reused) response payload.
type StartRunResponse struct {
	RunID     string           `json:"run_id"`
	TotalJobs int              `json:"total_jobs"`
	Status    backtests.Status `json:"status"`
	Reused    bool             `json:"reused,omitempty"`
}

// RunStatusResponse represents GET /api/v1/backtests/{run_id}.
type RunStatusResponse struct {
	*backtests.Run
	Done       int     `json:"done"`
	Percent    float64 `json:"percent"`
	EtaSeconds float64 `json:"eta_seconds"`
}

// StrategyVersionStore fetches immutable strategy versions.
type StrategyVersionStore interface {
	GetVersion(ctx context.Context, userID, versionID string) (strategies.StrategyVersion, error)
}

// UniverseStore resolves active stocks for a backtest run.
type UniverseStore interface {
	ResolveActiveUniverse(ctx context.Context, sectorIDs []int64, symbols []string) ([]*metadata.Stock, error)
}

// CandleCoverageStore checks the latest available candle timestamp for a stock.
type CandleCoverageStore interface {
	LatestTime(ctx context.Context, stockID int, tf candles.Timeframe) (time.Time, error)
}

// GapPlanner detects missing trading-session intervals for a stock.
type GapPlanner interface {
	Plan(ctx context.Context, stockID int, tf candles.Timeframe, from, to time.Time) ([]backfill.Gap, error)
}

// BackfillEnqueuer enqueues P2 data backfill jobs when allow_partial=true.
type BackfillEnqueuer interface {
	Run(ctx context.Context, stockID int, instrumentKey string, tf candles.Timeframe, gaps []backfill.Gap, p historical.Priority) error
}

// ProgressBroadcaster fans out WebSocket frames to connected clients.
type ProgressBroadcaster interface {
	BroadcastAll(msg ws.Frame)
}

// CounterStore tracks hot-path atomic counters per run in Redis.
type CounterStore interface {
	InitRun(ctx context.Context, runID string, total int) error
	IncrCompleted(ctx context.Context, runID string) (completed, failed int, err error)
	IncrFailed(ctx context.Context, runID string) (completed, failed int, err error)
	GetCounters(ctx context.Context, runID string) (completed, failed int, found bool, err error)
}

// RunScorer computes and persists sector composite scores on run finalisation.
type RunScorer interface {
	ScoreRun(ctx context.Context, runID string) error
}

// Config configures the backtest Orchestrator.
type Config struct {
	Runs              backtests.Store
	Results           backtestresults.Store
	Scorer            RunScorer
	Strategies        StrategyVersionStore
	Universe          UniverseStore
	Candles           CandleCoverageStore
	Planner           GapPlanner
	Backfill          BackfillEnqueuer
	Queue             queue.Queue
	Counters          CounterStore
	Broadcaster       ProgressBroadcaster
	CoverageThreshold float64
	FlushInterval     time.Duration
	BroadcastInterval time.Duration
	StaleHeartbeatAge time.Duration
	DefaultDBPoolSize int
}
