package backtest

import (
	"context"
	"errors"
	"fmt"
	"strings"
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

const (
	// DataSourceAuto is DB-first with Upstox top-up for gaps.
	DataSourceAuto = "auto"
	// DataSourceSmart is the default: yfinance-first with DB/Upstox fallback.
	DataSourceSmart = "smart"
	// DataSourceStrict rejects runs whose coverage is below threshold.
	DataSourceStrict = "strict"
)

// Backtest engine identifiers understood by the Python worker.
const (
	EngineDefault    = "default"
	EngineBarByBar   = "bar-by-bar"
	EngineBacktrader = "backtrader"
	EngineZipline    = "zipline"
)

// NormalizeEngine validates the run's backtest engine selection.
func NormalizeEngine(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", EngineDefault:
		return EngineDefault, nil
	case EngineBarByBar:
		return EngineBarByBar, nil
	case EngineBacktrader:
		return EngineBacktrader, nil
	case EngineZipline:
		return EngineZipline, nil
	default:
		return "", fmt.Errorf(
			"%w: engine must be one of %q, %q, %q, %q",
			ErrInvalidRequest, EngineDefault, EngineBarByBar, EngineBacktrader, EngineZipline,
		)
	}
}

// NormalizeDataSource validates the run's data policy.
func NormalizeDataSource(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", DataSourceSmart:
		return DataSourceSmart, nil
	case DataSourceAuto:
		return DataSourceAuto, nil
	case DataSourceStrict:
		return DataSourceStrict, nil
	default:
		return "", fmt.Errorf("%w: data_source must be one of %q, %q, or %q", ErrInvalidRequest, DataSourceSmart, DataSourceAuto, DataSourceStrict)
	}
}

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
	// DataSource is "auto" (default) or "strict". Auto treats coverage as
	// advisory and top-ups from Upstox; strict rejects under-covered runs.
	DataSource string `json:"data_source,omitempty"`
	// Engine selects the Python backtest engine: default, bar-by-bar,
	// backtrader, or zipline. Empty means the default vectorized engine.
	Engine string `json:"engine,omitempty"`
	// SS-048 shared-cash portfolio controls. Empty mode keeps the legacy
	// per-stock fan-out.
	Mode         string   `json:"mode,omitempty"`
	Capital      *float64 `json:"capital,omitempty"`
	MaxPositions *int     `json:"max_positions,omitempty"`
	Allocation   string   `json:"allocation,omitempty"`
	// ModelVersion selects an RL policy (e.g. "rl_decision@1") used to blend
	// with the strategy signal during backtest execution.
	ModelVersion string `json:"model_version,omitempty"`
	// RLWeight blends the per-strategy RL runtime with the deterministic
	// strategy (0 = pure strategy, 1 = pure RL).
	RLWeight *float64 `json:"rl_weight,omitempty"`
	// RLLearning enables online causal updates during the run (default true).
	RLLearning *bool `json:"rl_learning,omitempty"`
}

// StartRunResponse represents the 202 (or 200 if reused) response payload.
type StartRunResponse struct {
	RunID     string           `json:"run_id"`
	TotalJobs int              `json:"total_jobs"`
	Status    backtests.Status `json:"status"`
	Reused    bool             `json:"reused,omitempty"`
	// DataSource echoes the effective policy (auto/strict).
	DataSource string `json:"data_source"`
	// UnderCovered is an advisory list in auto mode; empty in strict mode
	// because under-covered runs are rejected with 422.
	UnderCovered []UnderCoveredSymbol `json:"under_covered,omitempty"`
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

// BackfillEnqueuer durably enqueues P2 data backfill jobs in auto mode.
type BackfillEnqueuer interface {
	EnsureFresh(ctx context.Context, stockID int, instrumentKey string, tf candles.Timeframe, from, to time.Time, p historical.Priority) (backfill.EnsureResult, error)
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
