package queue

import "context"

// JobLimits bounds per-job execution resources.
type JobLimits struct {
	TimeoutSeconds int32 `json:"timeout_seconds"`
	MemoryMB       int32 `json:"memory_mb"`
	MaxBars        int32 `json:"max_bars"`
}

// BacktestJob is the unit of work dispatched from Go to the Python worker pool.
type BacktestJob struct {
	JobID             string         `json:"job_id"`
	RunID             string         `json:"run_id"`
	StrategyVersionID string         `json:"strategy_version_id"`
	StrategyID        string         `json:"strategy_id"`
	SourceRef         string         `json:"source_ref"`
	StockID           int64          `json:"stock_id"`
	Symbol            string         `json:"symbol"`
	Timeframe         string         `json:"timeframe"`
	From              string         `json:"from"`
	To                string         `json:"to"`
	Params            map[string]any `json:"params,omitempty"`
	CostConfigVersion string         `json:"cost_config_version"`
	// DataSource is the run-level policy: "auto" (DB-first + Upstox top-up)
	// or "strict" (DB-only; coverage was validated at run start).
	DataSource  string    `json:"data_source,omitempty"`
	Limits      JobLimits `json:"limits"`
	StocksTotal int32     `json:"stocks_total,omitempty"`
}

// Progress represents a monotonic progress event for a backtest run.
type Progress struct {
	JobID         string  `json:"job_id"`
	RunID         string  `json:"run_id"`
	StocksDone    int32   `json:"stocks_done"`
	StocksTotal   int32   `json:"stocks_total"`
	Percent       float64 `json:"percent"`
	CurrentSymbol string  `json:"current_symbol"`
	EtaSeconds    float64 `json:"eta_seconds"`
	Status        string  `json:"status"`
}

// ResourceUsage captures execution resource consumption for a completed job.
type ResourceUsage struct {
	CPUMS      int64   `json:"cpu_ms"`
	PeakRSSMB  float64 `json:"peak_rss_mb"`
	DurationMS int64   `json:"duration_ms"`
}

// JobResult is the cached terminal outcome for a single BacktestJob.
type JobResult struct {
	JobID     string         `json:"job_id"`
	RunID     string         `json:"run_id"`
	Status    string         `json:"status"`
	Metrics   map[string]any `json:"metrics"`
	TradesURI string         `json:"trades_uri"`
	Error     string         `json:"error"`
	Usage     ResourceUsage  `json:"usage"`
}

// DeadLetter represents an entry in the jobs:dead Redis stream.
type DeadLetter struct {
	StreamID string `json:"stream_id"`
	JobID    string `json:"job_id"`
	RunID    string `json:"run_id"`
	Payload  string `json:"payload"`
	Error    string `json:"error"`
	Attempts int    `json:"attempts"`
}

// WorkerStats summarizes queue and worker pool visibility metrics.
type WorkerStats struct {
	InFlight      int     `json:"in_flight"`
	Completed     int64   `json:"completed"`
	Failed        int64   `json:"failed"`
	AvgDurationMS float64 `json:"avg_duration_ms"`
}

// Queue defines the asynchronous job transport between Go and Python workers.
type Queue interface {
	Enqueue(ctx context.Context, job BacktestJob) error
	Progress(ctx context.Context, runID string) (<-chan Progress, func(), error)
	Cancel(ctx context.Context, runID string) error
	GetResult(ctx context.Context, jobID string) (*JobResult, error)
	DeadLetters(ctx context.Context, count int64) ([]DeadLetter, error)
	Stats(ctx context.Context) (WorkerStats, error)
}
