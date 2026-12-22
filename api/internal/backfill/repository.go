package backfill

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/upstox/historical"
)

// JobRepository persists and claims backfill_jobs rows in PostgreSQL.
type JobRepository struct {
	db DB
}

// NewJobRepository constructs a JobRepository backed by db.
func NewJobRepository(db DB) *JobRepository {
	return &JobRepository{db: db}
}

const enqueueJobSQL = `
WITH upserted AS (
	INSERT INTO backfill_jobs (
		stock_id, tf, range_from, range_to, priority, status, bars_expected, next_run_at, created_at, updated_at
	)
	VALUES ($1, $2, $3, $4, $5, 'pending', $6, $7, $7, $7)
	ON CONFLICT (stock_id, tf, range_from, range_to) WHERE status IN ('pending', 'running')
	DO UPDATE SET
		priority = LEAST(backfill_jobs.priority, EXCLUDED.priority),
		updated_at = EXCLUDED.updated_at
	RETURNING *, (xmax = 0) AS inserted
)
SELECT
	u.id, u.stock_id, COALESCE(s.instrument_key, ''), u.tf, u.range_from, u.range_to,
	u.priority, u.status, u.attempts, u.next_run_at, COALESCE(u.last_error, ''),
	u.bars_fetched, u.bars_expected, u.earliest_available_at, u.created_at, u.updated_at,
	u.inserted
FROM upserted u
LEFT JOIN stocks s ON s.id = u.stock_id;
`

const claimNextJobSQL = `
WITH candidate AS (
	SELECT id
	FROM backfill_jobs
	WHERE status = 'pending' AND next_run_at <= $1
	ORDER BY priority ASC, created_at ASC
	LIMIT 1
	FOR UPDATE SKIP LOCKED
),
updated AS (
	UPDATE backfill_jobs j
	SET status = 'running',
		attempts = j.attempts + 1,
		updated_at = $1
	FROM candidate c
	WHERE j.id = c.id
	RETURNING j.*
)
SELECT
	u.id, u.stock_id, COALESCE(s.instrument_key, ''), u.tf, u.range_from, u.range_to,
	u.priority, u.status, u.attempts, u.next_run_at, COALESCE(u.last_error, ''),
	u.bars_fetched, u.bars_expected, u.earliest_available_at, u.created_at, u.updated_at
FROM updated u
LEFT JOIN stocks s ON s.id = u.stock_id;
`

const resumeRunningJobsSQL = `
WITH updated AS (
	UPDATE backfill_jobs
	SET status = 'pending',
		next_run_at = $1,
		updated_at = $1
	WHERE status = 'running'
	RETURNING *
)
SELECT
	u.id, u.stock_id, COALESCE(s.instrument_key, ''), u.tf, u.range_from, u.range_to,
	u.priority, u.status, u.attempts, u.next_run_at, COALESCE(u.last_error, ''),
	u.bars_fetched, u.bars_expected, u.earliest_available_at, u.created_at, u.updated_at
FROM updated u
LEFT JOIN stocks s ON s.id = u.stock_id
ORDER BY u.priority ASC, u.created_at ASC;
`

const updateProgressSQL = `
UPDATE backfill_jobs
SET bars_fetched = $2,
	bars_expected = GREATEST(bars_expected, $3),
	earliest_available_at = COALESCE(LEAST(earliest_available_at, $4), earliest_available_at, $4),
	updated_at = $5
WHERE id = $1;
`

const markCompletedSQL = `
UPDATE backfill_jobs
SET status = 'completed',
	bars_fetched = $2,
	last_error = NULL,
	earliest_available_at = COALESCE(LEAST(earliest_available_at, $3), earliest_available_at, $3),
	updated_at = $4
WHERE id = $1;
`

const markFailedRetrySQL = `
UPDATE backfill_jobs
SET status = 'pending',
	last_error = $2,
	next_run_at = $3,
	updated_at = $4
WHERE id = $1;
`

const markFailedTerminalSQL = `
UPDATE backfill_jobs
SET status = 'failed',
	last_error = $2,
	updated_at = $3
WHERE id = $1;
`

// Enqueue inserts a pending job or returns the existing in-flight job on conflict.
func (r *JobRepository) Enqueue(
	ctx context.Context,
	stockID int,
	instrumentKey string,
	tf candles.Timeframe,
	from, to time.Time,
	p historical.Priority,
	barsExpected int64,
) (Job, bool, error) {
	if r.db == nil {
		return Job{}, false, fmt.Errorf("backfill: nil database in JobRepository")
	}

	qCtx, cancel := withDefaultTimeout(ctx, defaultQueryTimeout)
	defer cancel()

	now := time.Now().UTC()
	var job Job
	var tfStr, statusStr string
	var prio int16
	var inserted bool

	err := r.db.QueryRow(
		qCtx,
		enqueueJobSQL,
		stockID,
		string(tf),
		from.UTC(),
		to.UTC(),
		int16(p),
		barsExpected,
		now,
	).Scan(
		&job.ID,
		&job.StockID,
		&job.InstrumentKey,
		&tfStr,
		&job.From,
		&job.To,
		&prio,
		&statusStr,
		&job.Attempts,
		&job.NextRunAt,
		&job.LastError,
		&job.BarsFetched,
		&job.BarsExpected,
		&job.EarliestAvailableAt,
		&job.CreatedAt,
		&job.UpdatedAt,
		&inserted,
	)
	if err != nil {
		return Job{}, false, fmt.Errorf("backfill: enqueue job for stock %d: %w", stockID, err)
	}

	job.Timeframe = candles.Timeframe(tfStr)
	job.Status = JobStatus(statusStr)
	job.Priority = historical.Priority(prio)
	if job.InstrumentKey == "" {
		job.InstrumentKey = instrumentKey
	}
	normalizeJobTimes(&job)
	return job, inserted, nil
}

// ClaimNext atomically claims the highest-priority pending job whose next_run_at <= now
// using SELECT ... FOR UPDATE SKIP LOCKED. Returns (nil, nil) if no job is ready.
func (r *JobRepository) ClaimNext(ctx context.Context, now time.Time) (*Job, error) {
	if r.db == nil {
		return nil, fmt.Errorf("backfill: nil database in JobRepository")
	}

	qCtx, cancel := withDefaultTimeout(ctx, defaultQueryTimeout)
	defer cancel()

	row := r.db.QueryRow(qCtx, claimNextJobSQL, now.UTC())
	job, err := scanJob(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("backfill: claim next job: %w", err)
	}
	return &job, nil
}

// ResumeRunning resets any jobs left in 'running' state (e.g. after a crash) back to 'pending'
// so workers can resume them on startup.
func (r *JobRepository) ResumeRunning(ctx context.Context, now time.Time) ([]Job, error) {
	if r.db == nil {
		return nil, fmt.Errorf("backfill: nil database in JobRepository")
	}

	qCtx, cancel := withDefaultTimeout(ctx, defaultQueryTimeout)
	defer cancel()

	rows, err := r.db.Query(qCtx, resumeRunningJobsSQL, now.UTC())
	if err != nil {
		return nil, fmt.Errorf("backfill: resume running jobs: %w", err)
	}
	defer rows.Close()

	var jobs []Job
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("backfill: scanning resumed job: %w", err)
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("backfill: reading resumed jobs: %w", err)
	}
	return jobs, nil
}

// UpdateProgress records incremental progress and earliest_available_at for a running job.
func (r *JobRepository) UpdateProgress(ctx context.Context, jobID int64, barsFetched, barsExpected int64, earliestAvailableAt *time.Time) error {
	if r.db == nil {
		return fmt.Errorf("backfill: nil database in JobRepository")
	}

	qCtx, cancel := withDefaultTimeout(ctx, defaultQueryTimeout)
	defer cancel()

	var earliest any
	if earliestAvailableAt != nil {
		t := earliestAvailableAt.UTC()
		earliest = &t
	}
	if _, err := r.db.Exec(qCtx, updateProgressSQL, jobID, barsFetched, barsExpected, earliest, time.Now().UTC()); err != nil {
		return fmt.Errorf("backfill: update progress for job %d: %w", jobID, err)
	}
	return nil
}

// MarkCompleted transitions a job to completed and records final bars_fetched and earliest_available_at.
func (r *JobRepository) MarkCompleted(ctx context.Context, jobID int64, barsFetched int64, earliestAvailableAt *time.Time) error {
	if r.db == nil {
		return fmt.Errorf("backfill: nil database in JobRepository")
	}

	qCtx, cancel := withDefaultTimeout(ctx, defaultQueryTimeout)
	defer cancel()

	var earliest any
	if earliestAvailableAt != nil {
		t := earliestAvailableAt.UTC()
		earliest = &t
	}
	if _, err := r.db.Exec(qCtx, markCompletedSQL, jobID, barsFetched, earliest, time.Now().UTC()); err != nil {
		return fmt.Errorf("backfill: mark job %d completed: %w", jobID, err)
	}
	return nil
}

// HasExhaustedFailure reports whether a prior same-range job failed terminally after maxAttempts,
// returning its last error so callers can skip further retries.
func (r *JobRepository) HasExhaustedFailure(ctx context.Context, stockID int, tf candles.Timeframe, from, to time.Time, maxAttempts int) (string, bool, error) {
	if r.db == nil {
		return "", false, fmt.Errorf("backfill: nil database in JobRepository")
	}
	qCtx, cancel := withDefaultTimeout(ctx, defaultQueryTimeout)
	defer cancel()

	var reason string
	err := r.db.QueryRow(qCtx, `
		SELECT COALESCE(last_error, '')
		FROM backfill_jobs
		WHERE stock_id = $1 AND tf = $2 AND range_from = $3 AND range_to = $4
		  AND status = 'failed' AND attempts >= $5
		ORDER BY updated_at DESC
		LIMIT 1
	`, stockID, string(tf), from.UTC(), to.UTC(), maxAttempts).Scan(&reason)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("backfill: check exhausted failures: %w", err)
	}
	return reason, true, nil
}

// MarkFailed either schedules a retry with exponential backoff (pending) or marks the job failed.
func (r *JobRepository) MarkFailed(ctx context.Context, jobID int64, errMsg string, retryable bool, nextRunAt time.Time) error {
	if r.db == nil {
		return fmt.Errorf("backfill: nil database in JobRepository")
	}

	qCtx, cancel := withDefaultTimeout(ctx, defaultQueryTimeout)
	defer cancel()

	now := time.Now().UTC()
	if retryable {
		if _, err := r.db.Exec(qCtx, markFailedRetrySQL, jobID, errMsg, nextRunAt.UTC(), now); err != nil {
			return fmt.Errorf("backfill: schedule retry for job %d: %w", jobID, err)
		}
		return nil
	}
	if _, err := r.db.Exec(qCtx, markFailedTerminalSQL, jobID, errMsg, now); err != nil {
		return fmt.Errorf("backfill: mark job %d failed: %w", jobID, err)
	}
	return nil
}

// BackoffDuration computes capped exponential backoff: base * 2^(attempt-1), capped at maxBackoff.
func BackoffDuration(attempt int, base, maxBackoff time.Duration) time.Duration {
	if base <= 0 {
		base = defaultBaseBackoff
	}
	if maxBackoff <= 0 {
		maxBackoff = defaultMaxBackoff
	}
	if attempt <= 1 {
		if base > maxBackoff {
			return maxBackoff
		}
		return base
	}
	d := base
	for i := 1; i < attempt; i++ {
		if d > maxBackoff/2 {
			return maxBackoff
		}
		d *= 2
	}
	if d > maxBackoff {
		return maxBackoff
	}
	return d
}

func scanJob(row pgx.Row) (Job, error) {
	var job Job
	var tfStr, statusStr string
	var prio int16
	err := row.Scan(
		&job.ID,
		&job.StockID,
		&job.InstrumentKey,
		&tfStr,
		&job.From,
		&job.To,
		&prio,
		&statusStr,
		&job.Attempts,
		&job.NextRunAt,
		&job.LastError,
		&job.BarsFetched,
		&job.BarsExpected,
		&job.EarliestAvailableAt,
		&job.CreatedAt,
		&job.UpdatedAt,
	)
	if err != nil {
		return Job{}, err
	}
	job.Timeframe = candles.Timeframe(tfStr)
	job.Status = JobStatus(statusStr)
	job.Priority = historical.Priority(prio)
	normalizeJobTimes(&job)
	return job, nil
}

func normalizeJobTimes(job *Job) {
	job.From = job.From.UTC()
	job.To = job.To.UTC()
	job.NextRunAt = job.NextRunAt.UTC()
	job.CreatedAt = job.CreatedAt.UTC()
	job.UpdatedAt = job.UpdatedAt.UTC()
	if job.EarliestAvailableAt != nil {
		t := job.EarliestAvailableAt.UTC()
		job.EarliestAvailableAt = &t
	}
}

func withDefaultTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}
