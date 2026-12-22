package backfill

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/strategy-street/api/internal/marketcal"
	"github.com/strategy-street/api/internal/marketdata/fetchflight"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/upstox/historical"
)

const (
	defaultWorkers                 = 2
	defaultPollInterval            = 500 * time.Millisecond
	defaultMaxAttempts             = 5
	defaultBaseBackoff             = 2 * time.Second
	defaultMaxBackoff              = 5 * time.Minute
	defaultCircuitFailureThreshold = 5
	defaultCircuitOpenDuration     = 60 * time.Second
	defaultQueryTimeout            = 30 * time.Second
	defaultJobTimeout              = 5 * time.Minute
	progressChannelBuffer          = 64
)

var (
	// ErrNotBackfillable is returned when backfill is requested for a live-only timeframe (1s).
	ErrNotBackfillable = errors.New("timeframe is not backfillable (1s is live-only)")
	// ErrCircuitOpen is returned when consecutive upstream failures have tripped the circuit breaker.
	ErrCircuitOpen = errors.New("backfill circuit breaker open")
	// ErrDataUnavailable is returned after the retry budget is exhausted with no vendor bars.
	ErrDataUnavailable = errors.New("market data unavailable")
)

// Gap represents a contiguous missing trading window detected in candles_1m.
type Gap struct {
	From   time.Time
	To     time.Time
	Reason string
}

// JobStatus represents the durable lifecycle state of a backfill job.
type JobStatus string

const (
	JobStatusPending   JobStatus = "pending"
	JobStatusRunning   JobStatus = "running"
	JobStatusCompleted JobStatus = "completed"
	JobStatusFailed    JobStatus = "failed"
)

// Job represents a persisted row in backfill_jobs.
type Job struct {
	ID                  int64
	StockID             int
	InstrumentKey       string
	Timeframe           candles.Timeframe
	From                time.Time
	To                  time.Time
	Priority            historical.Priority
	Status              JobStatus
	Attempts            int
	NextRunAt           time.Time
	LastError           string
	BarsFetched         int64
	BarsExpected        int64
	EarliestAvailableAt *time.Time
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// ProgressEvent reports job progress to subscribers.
type ProgressEvent struct {
	JobID        int64
	StockID      int
	Timeframe    candles.Timeframe
	BarsFetched  int64
	BarsExpected int64
	Status       JobStatus
}

// EnsureResult describes the outcome of an EnsureFresh call.
type EnsureResult struct {
	JobID           int64
	BackfillPending bool
	BarsFetched     int64
	BarsExpected    int64
	Status          JobStatus
	Gaps            []Gap
}

// Service defines the public backfill contract consumed by HTTP handlers and CLI commands.
type Service interface {
	Plan(ctx context.Context, stockID int, tf candles.Timeframe, from, to time.Time) ([]Gap, error)
	Run(ctx context.Context, stockID int, instrumentKey string, tf candles.Timeframe, gaps []Gap, p historical.Priority) error
	EnsureFresh(ctx context.Context, stockID int, instrumentKey string, tf candles.Timeframe, from, to time.Time, p historical.Priority) (EnsureResult, error)
	Start(ctx context.Context)
	Close() error
}

// DB abstracts the database operations required by SQLPlanner and JobRepository.
// Satisfied by *pgxpool.Pool.
type DB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Begin(ctx context.Context) (pgx.Tx, error)
}

// GapPlanner detects missing candle windows for a stock and timeframe.
type GapPlanner interface {
	Plan(ctx context.Context, stockID int, tf candles.Timeframe, from, to time.Time) ([]Gap, error)
}

// JobStore abstracts durable persistence for backfill_jobs.
type JobStore interface {
	Enqueue(ctx context.Context, stockID int, instrumentKey string, tf candles.Timeframe, from, to time.Time, p historical.Priority, barsExpected int64) (Job, bool, error)
	ClaimNext(ctx context.Context, now time.Time) (*Job, error)
	ResumeRunning(ctx context.Context, now time.Time) ([]Job, error)
	UpdateProgress(ctx context.Context, jobID int64, barsFetched, barsExpected int64, earliestAvailableAt *time.Time) error
	MarkCompleted(ctx context.Context, jobID int64, barsFetched int64, earliestAvailableAt *time.Time) error
	MarkFailed(ctx context.Context, jobID int64, errMsg string, retryable bool, nextRunAt time.Time) error
}

// Config configures a backfill Scheduler.
type Config struct {
	DB                      DB                  // optional if Planner and Repo are both provided
	Planner                 GapPlanner          // optional; defaults to NewSQLPlanner(DB)
	Repo                    JobStore            // optional; defaults to NewJobRepository(DB)
	CandleStore             candles.CandleStore // required
	Historical              historical.Client   // required
	FetchGroup              *fetchflight.Group  // optional; shared with the read-through provider
	Calendar                *marketcal.Calendar // optional; defaults to marketcal.NewDefaultCalendar()
	Logger                  *slog.Logger        // optional; defaults to slog.Default()
	Metrics                 *Metrics            // optional; defaults to NewMetrics()
	Workers                 int                 // optional; defaults to 2
	PollInterval            time.Duration       // optional; defaults to 500ms
	MaxAttempts             int                 // optional; defaults to 5
	BaseBackoff             time.Duration       // optional; defaults to 2s
	MaxBackoff              time.Duration       // optional; defaults to 5m
	CircuitFailureThreshold int                 // optional; defaults to 5
	CircuitOpenDuration     time.Duration       // optional; defaults to 60s
	OnProgress              func(ProgressEvent) // optional synchronous/non-blocking progress hook
	Now                     func() time.Time    // optional clock for deterministic tests
}
