package backtests

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrNotFound is returned when a requested backtest run does not exist.
	ErrNotFound = errors.New("backtest run not found")
)

// Status represents the lifecycle state of a backtest run.
type Status string

const (
	StatusQueued              Status = "QUEUED"
	StatusRunning             Status = "RUNNING"
	StatusCompleted           Status = "COMPLETED"
	StatusCompletedWithErrors Status = "COMPLETED_WITH_ERRORS"
	StatusFailed              Status = "FAILED"
	StatusCancelled           Status = "CANCELLED"
)

// IsTerminal reports whether the status is a final state.
func (s Status) IsTerminal() bool {
	switch s {
	case StatusCompleted, StatusCompletedWithErrors, StatusFailed, StatusCancelled:
		return true
	default:
		return false
	}
}

// UniverseFilter records the universe selection criteria for a run.
type UniverseFilter struct {
	SectorIDs []int64  `json:"sector_ids,omitempty"`
	Symbols   []string `json:"symbols,omitempty"`
}

// Run represents a persisted row in backtest_runs.
type Run struct {
	ID                string         `json:"id"`
	UserID            string         `json:"user_id"`
	StrategyVersionID string         `json:"strategy_version_id"`
	Timeframe         string         `json:"timeframe"`
	From              time.Time      `json:"from"`
	To                time.Time      `json:"to"`
	UniverseFilter    UniverseFilter `json:"universe_filter"`
	Status            Status         `json:"status"`
	TotalStocks       int            `json:"total_stocks"`
	CompletedStocks   int            `json:"completed_stocks"`
	FailedStocks      int            `json:"failed_stocks"`
	Params            map[string]any `json:"params"`
	RulesVersion      string         `json:"rules_version"`
	CostConfigVersion string         `json:"cost_config_version"`
	CreatedAt         time.Time      `json:"created_at"`
	StartedAt         *time.Time     `json:"started_at,omitempty"`
	FinishedAt        *time.Time     `json:"finished_at,omitempty"`
	LastHeartbeatAt   *time.Time     `json:"last_heartbeat_at,omitempty"`
	Error             string         `json:"error,omitempty"`
	CancelRequested   bool           `json:"cancel_requested"`
}

// ListFilter filters and paginates backtest run history queries.
type ListFilter struct {
	StrategyVersionID string
	Status            Status
	Limit             int
	Offset            int
}

// Store defines the persistence contract for backtest_runs.
type Store interface {
	CreateRun(ctx context.Context, run *Run) (*Run, error)
	GetRun(ctx context.Context, runID string) (*Run, error)
	ListRuns(ctx context.Context, filter ListFilter) ([]*Run, error)
	FindCompletedRun(ctx context.Context, strategyVersionID, timeframe string, from, to time.Time) (*Run, error)
	MarkRunning(ctx context.Context, runID string, now time.Time) error
	FlushCounters(ctx context.Context, runID string, completed, failed int, heartbeatAt time.Time) error
	MarkTerminal(ctx context.Context, runID string, status Status, completed, failed int, errMsg string, finishedAt time.Time) error
	RequestCancel(ctx context.Context, runID string) (*Run, error)
	RecoverStaleRuns(ctx context.Context, staleBefore time.Time, now time.Time) ([]string, error)
	DeleteRun(ctx context.Context, runID string) error
}
