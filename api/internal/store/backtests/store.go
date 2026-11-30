package backtests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// DB abstracts pgxpool.Pool for backtest_runs persistence.
type DB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// PostgresStore implements Store on PostgreSQL.
type PostgresStore struct {
	db DB
}

// NewPostgresStore constructs a PostgresStore backed by db.
func NewPostgresStore(db DB) *PostgresStore {
	return &PostgresStore{db: db}
}

const runSelectCols = `
	id::text, user_id, strategy_version_id::text, timeframe, range_from, range_to,
	universe_filter, status::text, total_stocks, completed_stocks, failed_stocks,
	params_json, rules_version, cost_config_version, created_at,
	started_at, finished_at, last_heartbeat_at, error, cancel_requested
`

func scanRun(row pgx.Row) (*Run, error) {
	var (
		r          Run
		filterRaw  []byte
		paramsRaw  []byte
		statusStr  string
	)
	err := row.Scan(
		&r.ID,
		&r.UserID,
		&r.StrategyVersionID,
		&r.Timeframe,
		&r.From,
		&r.To,
		&filterRaw,
		&statusStr,
		&r.TotalStocks,
		&r.CompletedStocks,
		&r.FailedStocks,
		&paramsRaw,
		&r.RulesVersion,
		&r.CostConfigVersion,
		&r.CreatedAt,
		&r.StartedAt,
		&r.FinishedAt,
		&r.LastHeartbeatAt,
		&r.Error,
		&r.CancelRequested,
	)
	if err != nil {
		return nil, err
	}
	r.Status = Status(statusStr)
	r.From = r.From.UTC()
	r.To = r.To.UTC()
	r.CreatedAt = r.CreatedAt.UTC()
	if len(filterRaw) > 0 {
		_ = json.Unmarshal(filterRaw, &r.UniverseFilter)
	}
	if len(paramsRaw) > 0 {
		_ = json.Unmarshal(paramsRaw, &r.Params)
	}
	if r.Params == nil {
		r.Params = map[string]any{}
	}
	return &r, nil
}

// CreateRun inserts a new backtest_runs row in QUEUED status.
func (s *PostgresStore) CreateRun(ctx context.Context, run *Run) (*Run, error) {
	filterJSON, err := json.Marshal(run.UniverseFilter)
	if err != nil {
		return nil, fmt.Errorf("marshal universe_filter: %w", err)
	}
	params := run.Params
	if params == nil {
		params = map[string]any{}
	}
	paramsJSON, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("marshal params: %w", err)
	}

	userID := run.UserID
	if userID == "" {
		userID = "dev-user"
	}
	costVer := run.CostConfigVersion
	if costVer == "" {
		costVer = "v1"
	}
	status := run.Status
	if status == "" {
		status = StatusQueued
	}

	const q = `
		INSERT INTO backtest_runs (
			user_id, strategy_version_id, timeframe, range_from, range_to,
			universe_filter, status, total_stocks, params_json, rules_version, cost_config_version
		) VALUES (
			$1, $2::uuid, $3, $4, $5,
			$6::jsonb, $7::backtest_run_status, $8, $9::jsonb, $10, $11
		)
		RETURNING ` + runSelectCols

	created, err := scanRun(s.db.QueryRow(
		ctx, q,
		userID, run.StrategyVersionID, run.Timeframe, run.From.UTC(), run.To.UTC(),
		string(filterJSON), string(status), run.TotalStocks, string(paramsJSON),
		run.RulesVersion, costVer,
	))
	if err != nil {
		return nil, fmt.Errorf("insert backtest_run: %w", err)
	}
	return created, nil
}

// GetRun fetches a single backtest run by ID.
func (s *PostgresStore) GetRun(ctx context.Context, runID string) (*Run, error) {
	const q = `SELECT ` + runSelectCols + ` FROM backtest_runs WHERE id = $1::uuid`
	r, err := scanRun(s.db.QueryRow(ctx, q, runID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get backtest_run %q: %w", runID, err)
	}
	return r, nil
}

// ListRuns returns backtest runs matching filter ordered by created_at DESC.
func (s *PostgresStore) ListRuns(ctx context.Context, filter ListFilter) ([]*Run, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	var conds []string
	var args []any
	argIdx := 1

	if filter.StrategyVersionID != "" {
		conds = append(conds, fmt.Sprintf("strategy_version_id = $%d::uuid", argIdx))
		args = append(args, filter.StrategyVersionID)
		argIdx++
	}
	if filter.Status != "" {
		conds = append(conds, fmt.Sprintf("status = $%d::backtest_run_status", argIdx))
		args = append(args, string(filter.Status))
		argIdx++
	}

	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}

	q := fmt.Sprintf(
		`SELECT %s FROM backtest_runs %s ORDER BY created_at DESC LIMIT $%d OFFSET $%d`,
		runSelectCols, where, argIdx, argIdx+1,
	)
	args = append(args, limit, offset)

	rows, err := s.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list backtest_runs: %w", err)
	}
	defer rows.Close()

	runs := make([]*Run, 0)
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, fmt.Errorf("scan backtest_run: %w", err)
		}
		runs = append(runs, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate backtest_runs: %w", err)
	}
	return runs, nil
}

// FindCompletedRun returns the most recent completed run for (strategyVersionID, timeframe, from, to).
func (s *PostgresStore) FindCompletedRun(ctx context.Context, strategyVersionID, timeframe string, from, to time.Time) (*Run, error) {
	const q = `
		SELECT ` + runSelectCols + `
		FROM backtest_runs
		WHERE strategy_version_id = $1::uuid
		  AND timeframe = $2
		  AND range_from = $3
		  AND range_to = $4
		  AND status IN ('COMPLETED', 'COMPLETED_WITH_ERRORS')
		ORDER BY created_at DESC
		LIMIT 1
	`
	r, err := scanRun(s.db.QueryRow(ctx, q, strategyVersionID, timeframe, from.UTC(), to.UTC()))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("find completed backtest_run: %w", err)
	}
	return r, nil
}

// MarkRunning transitions a QUEUED run to RUNNING and sets started_at/last_heartbeat_at.
func (s *PostgresStore) MarkRunning(ctx context.Context, runID string, now time.Time) error {
	const q = `
		UPDATE backtest_runs
		SET status = 'RUNNING',
		    started_at = COALESCE(started_at, $2),
		    last_heartbeat_at = $2
		WHERE id = $1::uuid AND status = 'QUEUED'
	`
	_, err := s.db.Exec(ctx, q, runID, now.UTC())
	return err
}

// FlushCounters persists monotonic Redis counter snapshots and updates last_heartbeat_at.
func (s *PostgresStore) FlushCounters(ctx context.Context, runID string, completed, failed int, heartbeatAt time.Time) error {
	const q = `
		UPDATE backtest_runs
		SET completed_stocks = GREATEST(completed_stocks, LEAST($2, total_stocks)),
		    failed_stocks    = GREATEST(failed_stocks, LEAST($3, total_stocks)),
		    last_heartbeat_at = $4
		WHERE id = $1::uuid AND status IN ('QUEUED', 'RUNNING')
	`
	_, err := s.db.Exec(ctx, q, runID, completed, failed, heartbeatAt.UTC())
	return err
}

// MarkTerminal transitions a run to its final status and records final counters and timestamp.
func (s *PostgresStore) MarkTerminal(ctx context.Context, runID string, status Status, completed, failed int, errMsg string, finishedAt time.Time) error {
	const q = `
		UPDATE backtest_runs
		SET status = $2::backtest_run_status,
		    completed_stocks = GREATEST(completed_stocks, LEAST($3, total_stocks)),
		    failed_stocks    = GREATEST(failed_stocks, LEAST($4, total_stocks)),
		    error            = CASE WHEN $5 <> '' THEN $5 ELSE error END,
		    finished_at      = COALESCE(finished_at, $6),
		    last_heartbeat_at = $6
		WHERE id = $1::uuid
		  AND status IN ('QUEUED', 'RUNNING')
	`
	_, err := s.db.Exec(ctx, q, runID, string(status), completed, failed, errMsg, finishedAt.UTC())
	return err
}

// RequestCancel marks cancel_requested=true and transitions non-terminal runs to CANCELLED if still QUEUED.
func (s *PostgresStore) RequestCancel(ctx context.Context, runID string) (*Run, error) {
	const q = `
		UPDATE backtest_runs
		SET cancel_requested = TRUE,
		    status = CASE WHEN status = 'QUEUED' THEN 'CANCELLED'::backtest_run_status ELSE status END,
		    finished_at = CASE WHEN status = 'QUEUED' THEN now() ELSE finished_at END
		WHERE id = $1::uuid
		RETURNING ` + runSelectCols

	r, err := scanRun(s.db.QueryRow(ctx, q, runID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("request cancel backtest_run %q: %w", runID, err)
	}
	return r, nil
}

// DeleteRun hard-deletes a backtest run row (and cascades to results/results_v2).
// Returns ErrNotFound if the run does not exist.
func (s *PostgresStore) DeleteRun(ctx context.Context, runID string) error {
	const q = `DELETE FROM backtest_runs WHERE id = $1::uuid`
	tag, err := s.db.Exec(ctx, q, runID)
	if err != nil {
		return fmt.Errorf("delete backtest_run %q: %w", runID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// RecoverStaleRuns marks RUNNING runs with stale or missing heartbeats as FAILED.
func (s *PostgresStore) RecoverStaleRuns(ctx context.Context, staleBefore time.Time, now time.Time) ([]string, error) {
	const q = `
		UPDATE backtest_runs
		SET status = 'FAILED',
		    error = CASE WHEN error = '' THEN 'recovered on boot: stale worker heartbeat' ELSE error END,
		    finished_at = $2
		WHERE status = 'RUNNING'
		  AND COALESCE(last_heartbeat_at, started_at, created_at) < $1
		RETURNING id::text
	`
	rows, err := s.db.Query(ctx, q, staleBefore.UTC(), now.UTC())
	if err != nil {
		return nil, fmt.Errorf("recover stale backtest_runs: %w", err)
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan recovered run id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate recovered run ids: %w", err)
	}
	return ids, nil
}
