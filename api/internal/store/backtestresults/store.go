package backtestresults

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// DB abstracts *pgxpool.Pool for backtest results persistence.
type DB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Begin(ctx context.Context) (pgx.Tx, error)
}

// PostgresStore implements Store on PostgreSQL.
type PostgresStore struct {
	db DB
}

// NewPostgresStore constructs a PostgresStore backed by db.
func NewPostgresStore(db DB) *PostgresStore {
	return &PostgresStore{db: db}
}

const metricSelectCols = `
	m.id, m.backtest_run_id::text, m.stock_id, s.symbol, m.sector_id, sec.name,
	m.timeframe, m.params_json, m.rules_version, m.cost_config_version,
	m.total_trades, m.win_rate_pct, m.net_pnl, m.return_pct, m.profit_factor,
	m.sharpe_ratio, m.sortino_ratio, m.calmar_ratio, m.max_drawdown_pct,
	m.expectancy, m.cagr, m.avg_holding_period, m.trades_uri, m.equity_uri,
	m.data_source, m.data_as_of, m.data_from, m.error, m.dataset_hash, m.dataset_uri,
	m.created_at, m.updated_at
`

func scanMetric(row pgx.Row) (*StockMetric, error) {
	var (
		m         StockMetric
		paramsRaw []byte
	)
	err := row.Scan(
		&m.ID,
		&m.BacktestRunID,
		&m.StockID,
		&m.Symbol,
		&m.SectorID,
		&m.SectorName,
		&m.Timeframe,
		&paramsRaw,
		&m.RulesVersion,
		&m.CostConfigVersion,
		&m.TotalTrades,
		&m.WinRatePct,
		&m.NetPnL,
		&m.ReturnPct,
		&m.ProfitFactor,
		&m.SharpeRatio,
		&m.SortinoRatio,
		&m.CalmarRatio,
		&m.MaxDrawdownPct,
		&m.Expectancy,
		&m.CAGR,
		&m.AvgHoldingPeriod,
		&m.TradesURI,
		&m.EquityURI,
		&m.DataSource,
		&m.DataAsOf,
		&m.DataFrom,
		&m.Error,
		&m.DatasetHash,
		&m.DatasetURI,
		&m.CreatedAt,
		&m.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	m.CreatedAt = m.CreatedAt.UTC()
	m.UpdatedAt = m.UpdatedAt.UTC()
	if m.DataAsOf != nil {
		t := m.DataAsOf.UTC()
		m.DataAsOf = &t
	}
	if m.DataFrom != nil {
		t := m.DataFrom.UTC()
		m.DataFrom = &t
	}
	if len(paramsRaw) > 0 {
		_ = json.Unmarshal(paramsRaw, &m.Params)
	}
	if m.Params == nil {
		m.Params = map[string]any{}
	}
	return &m, nil
}

// UpsertStockMetric idempotently inserts or updates metrics for (backtest_run_id, stock_id).
// Refuses writes once the run is finalised.
func (s *PostgresStore) UpsertStockMetric(ctx context.Context, m *StockMetric) error {
	if m == nil || m.BacktestRunID == "" || m.StockID <= 0 {
		return fmt.Errorf("%w: backtest_run_id and positive stock_id are required", ErrInvalidInput)
	}

	params := m.Params
	if params == nil {
		params = map[string]any{}
	}
	paramsJSON, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("marshal params: %w", err)
	}
	costVer := m.CostConfigVersion
	if costVer == "" {
		costVer = "v1"
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var finalisedAt *time.Time
	err = tx.QueryRow(ctx, `SELECT finalised_at FROM backtest_runs WHERE id = $1::uuid`, m.BacktestRunID).Scan(&finalisedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("check run finalised state: %w", err)
	}
	if finalisedAt != nil {
		return ErrRunFinalised
	}

	const q = `
		INSERT INTO backtest_stock_metrics (
			backtest_run_id, stock_id, sector_id, timeframe, params_json,
			rules_version, cost_config_version, total_trades, win_rate_pct,
			net_pnl, return_pct, profit_factor, sharpe_ratio, sortino_ratio,
			calmar_ratio, max_drawdown_pct, expectancy, cagr, avg_holding_period,
			trades_uri, equity_uri,
			data_source, data_as_of, data_from, error, dataset_hash, dataset_uri
		) VALUES (
			$1::uuid, $2, COALESCE($3, (SELECT sector_id FROM stocks WHERE id = $2)), $4, $5::jsonb,
			$6, $7, $8, $9,
			$10, $11, $12, $13, $14,
			$15, $16, $17, $18, $19,
			$20, $21,
			$22, $23, $24, $25, $26, $27
		)
		ON CONFLICT (backtest_run_id, stock_id) DO UPDATE SET
			sector_id           = EXCLUDED.sector_id,
			timeframe           = EXCLUDED.timeframe,
			params_json         = EXCLUDED.params_json,
			rules_version       = EXCLUDED.rules_version,
			cost_config_version = EXCLUDED.cost_config_version,
			total_trades        = EXCLUDED.total_trades,
			win_rate_pct        = EXCLUDED.win_rate_pct,
			net_pnl             = EXCLUDED.net_pnl,
			return_pct          = EXCLUDED.return_pct,
			profit_factor       = EXCLUDED.profit_factor,
			sharpe_ratio        = EXCLUDED.sharpe_ratio,
			sortino_ratio       = EXCLUDED.sortino_ratio,
			calmar_ratio        = EXCLUDED.calmar_ratio,
			max_drawdown_pct    = EXCLUDED.max_drawdown_pct,
			expectancy          = EXCLUDED.expectancy,
			cagr                = EXCLUDED.cagr,
			avg_holding_period  = EXCLUDED.avg_holding_period,
			trades_uri          = EXCLUDED.trades_uri,
			equity_uri          = EXCLUDED.equity_uri,
			data_source         = EXCLUDED.data_source,
			data_as_of          = EXCLUDED.data_as_of,
			data_from           = EXCLUDED.data_from,
			error               = EXCLUDED.error,
			dataset_hash        = EXCLUDED.dataset_hash,
			dataset_uri         = EXCLUDED.dataset_uri,
			updated_at          = now()
	`
	if _, err := tx.Exec(
		ctx, q,
		m.BacktestRunID, m.StockID, m.SectorID, m.Timeframe, string(paramsJSON),
		m.RulesVersion, costVer, m.TotalTrades, m.WinRatePct,
		m.NetPnL, m.ReturnPct, m.ProfitFactor, m.SharpeRatio, m.SortinoRatio,
		m.CalmarRatio, m.MaxDrawdownPct, m.Expectancy, m.CAGR, m.AvgHoldingPeriod,
		m.TradesURI, m.EquityURI,
		m.DataSource, m.DataAsOf, m.DataFrom, m.Error, m.DatasetHash, m.DatasetURI,
	); err != nil {
		return fmt.Errorf("upsert backtest_stock_metrics: %w", err)
	}

	return tx.Commit(ctx)
}

// FinaliseRun idempotently aggregates per-sector stats and freezes the run.
func (s *PostgresStore) FinaliseRun(ctx context.Context, runID string) ([]*SectorSummary, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin finalise tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var finalisedAt *time.Time
	err = tx.QueryRow(ctx, `SELECT finalised_at FROM backtest_runs WHERE id = $1::uuid FOR UPDATE`, runID).Scan(&finalisedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("lock backtest_run: %w", err)
	}

	if finalisedAt == nil {
		const aggInsert = `
			INSERT INTO backtest_sector_summary (
				backtest_run_id, sector_id, stock_count, trade_count,
				avg_win_rate_pct, avg_return_pct, median_sharpe, best_stock_id
			)
			SELECT
				$1::uuid,
				m.sector_id,
				COUNT(*)::int,
				COALESCE(SUM(m.total_trades), 0)::int,
				COALESCE(AVG(m.win_rate_pct), 0),
				COALESCE(AVG(m.return_pct), 0),
				COALESCE(PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY m.sharpe_ratio), 0),
				(ARRAY_AGG(m.stock_id ORDER BY m.net_pnl DESC, m.stock_id ASC))[1]
			FROM backtest_stock_metrics m
			WHERE m.backtest_run_id = $1::uuid
			GROUP BY m.sector_id
			ON CONFLICT (backtest_run_id, sector_id) DO NOTHING
		`
		if _, err := tx.Exec(ctx, aggInsert, runID); err != nil {
			return nil, fmt.Errorf("insert backtest_sector_summary: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE backtest_runs SET finalised_at = now() WHERE id = $1::uuid`, runID); err != nil {
			return nil, fmt.Errorf("freeze backtest_run: %w", err)
		}
	}

	sectors, err := querySectorSummaries(ctx, tx, runID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit finalise tx: %w", err)
	}
	return sectors, nil
}

type rowQueryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func querySectorSummaries(ctx context.Context, q rowQueryer, runID string) ([]*SectorSummary, error) {
	const sqlQ = `
		SELECT
			b.id, b.backtest_run_id::text, b.sector_id, sec.name,
			b.stock_count, b.trade_count, b.avg_win_rate_pct, b.avg_return_pct,
			b.median_sharpe, b.best_stock_id, st.symbol, b.composite_score
		FROM backtest_sector_summary b
		LEFT JOIN sectors sec ON sec.id = b.sector_id
		LEFT JOIN stocks st ON st.id = b.best_stock_id
		WHERE b.backtest_run_id = $1::uuid
		ORDER BY b.sector_id ASC NULLS LAST
	`
	rows, err := q.Query(ctx, sqlQ, runID)
	if err != nil {
		return nil, fmt.Errorf("query backtest_sector_summary: %w", err)
	}
	defer rows.Close()

	out := make([]*SectorSummary, 0)
	for rows.Next() {
		var sec SectorSummary
		if err := rows.Scan(
			&sec.ID,
			&sec.BacktestRunID,
			&sec.SectorID,
			&sec.SectorName,
			&sec.StockCount,
			&sec.TradeCount,
			&sec.AvgWinRatePct,
			&sec.AvgReturnPct,
			&sec.MedianSharpe,
			&sec.BestStockID,
			&sec.BestSymbol,
			&sec.CompositeScore,
		); err != nil {
			return nil, fmt.Errorf("scan sector summary: %w", err)
		}
		out = append(out, &sec)
	}
	return out, rows.Err()
}

// ListResults returns keyset-paginated StockMetric rows for a run (OFFSET is never used).
func (s *PostgresStore) ListResults(ctx context.Context, runID string, q ListQuery) (*ListPage, error) {
	colExpr, ord, err := validateSort(q.Sort, q.Order)
	if err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	args := []any{runID}
	cursorClause := ""
	if strings.TrimSpace(q.Cursor) != "" {
		cVal, cStockID, err := decodeCursor(q.Cursor)
		if err != nil {
			return nil, err
		}
		op := "<"
		if ord == "ASC" {
			op = ">"
		}
		cursorClause = fmt.Sprintf("AND (%s, m.stock_id) %s ($2, $3)", colExpr, op)
		args = append(args, cVal, cStockID)
	}

	args = append(args, limit+1)
	limitPlaceholder := fmt.Sprintf("$%d", len(args))

	sqlQ := fmt.Sprintf(`
		SELECT %s
		FROM backtest_stock_metrics m
		JOIN stocks s ON s.id = m.stock_id
		LEFT JOIN sectors sec ON sec.id = m.sector_id
		WHERE m.backtest_run_id = $1::uuid
		  %s
		ORDER BY %s %s, m.stock_id %s
		LIMIT %s
	`, metricSelectCols, cursorClause, colExpr, ord, ord, limitPlaceholder)

	rows, err := s.db.Query(ctx, sqlQ, args...)
	if err != nil {
		return nil, fmt.Errorf("list backtest results: %w", err)
	}
	defer rows.Close()

	items := make([]*StockMetric, 0, limit)
	for rows.Next() {
		m, err := scanMetric(rows)
		if err != nil {
			return nil, fmt.Errorf("scan backtest metric: %w", err)
		}
		items = append(items, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate backtest results: %w", err)
	}

	hasMore := false
	nextCursor := ""
	if len(items) > limit {
		hasMore = true
		items = items[:limit]
		last := items[len(items)-1]
		nextCursor = encodeCursor(metricSortValue(last, q.Sort), last.StockID)
	}

	return &ListPage{
		Results:    items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

// GetResultBySymbol returns a single stock's metrics for a run.
func (s *PostgresStore) GetResultBySymbol(ctx context.Context, runID, symbol string) (*StockMetric, error) {
	const q = `
		SELECT ` + metricSelectCols + `
		FROM backtest_stock_metrics m
		JOIN stocks s ON s.id = m.stock_id
		LEFT JOIN sectors sec ON sec.id = m.sector_id
		WHERE m.backtest_run_id = $1::uuid AND UPPER(s.symbol) = UPPER($2)
	`
	m, err := scanMetric(s.db.QueryRow(ctx, q, runID, strings.TrimSpace(symbol)))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get result by symbol: %w", err)
	}
	return m, nil
}

// GetSummary returns run-level totals, distribution stats, best/worst stocks, and sector summaries.
func (s *PostgresStore) GetSummary(ctx context.Context, runID string) (*RunSummary, error) {
	var exists bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM backtest_runs WHERE id = $1::uuid)`, runID).Scan(&exists); err != nil {
		return nil, fmt.Errorf("check run existence: %w", err)
	}
	if !exists {
		return nil, ErrNotFound
	}

	summary := &RunSummary{BacktestRunID: runID}
	const aggQ = `
		SELECT
			COUNT(*)::int,
			COALESCE(SUM(total_trades), 0)::int,
			COUNT(*) FILTER (WHERE net_pnl > 0)::int,
			COALESCE(AVG(win_rate_pct), 0),
			COALESCE(AVG(return_pct), 0),
			COALESCE(PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY sharpe_ratio), 0)
		FROM backtest_stock_metrics
		WHERE backtest_run_id = $1::uuid
	`
	if err := s.db.QueryRow(ctx, aggQ, runID).Scan(
		&summary.StockCount,
		&summary.TotalTrades,
		&summary.ProfitableStocks,
		&summary.AvgWinRatePct,
		&summary.AvgReturnPct,
		&summary.MedianSharpe,
	); err != nil {
		return nil, fmt.Errorf("aggregate run summary: %w", err)
	}

	if summary.StockCount > 0 {
		bestQ := `SELECT ` + metricSelectCols + ` FROM backtest_stock_metrics m JOIN stocks s ON s.id = m.stock_id LEFT JOIN sectors sec ON sec.id = m.sector_id WHERE m.backtest_run_id = $1::uuid ORDER BY m.net_pnl DESC, m.stock_id DESC LIMIT 1`
		if best, err := scanMetric(s.db.QueryRow(ctx, bestQ, runID)); err == nil {
			summary.BestStock = best
		}
		worstQ := `SELECT ` + metricSelectCols + ` FROM backtest_stock_metrics m JOIN stocks s ON s.id = m.stock_id LEFT JOIN sectors sec ON sec.id = m.sector_id WHERE m.backtest_run_id = $1::uuid ORDER BY m.net_pnl ASC, m.stock_id ASC LIMIT 1`
		if worst, err := scanMetric(s.db.QueryRow(ctx, worstQ, runID)); err == nil {
			summary.WorstStock = worst
		}
	}

	sectors, err := querySectorSummaries(ctx, s.db, runID)
	if err != nil {
		return nil, err
	}
	summary.Sectors = sectors
	return summary, nil
}

// CompareRuns returns aligned metrics keyed by symbol across multiple runs, marking missing cells.
func (s *PostgresStore) CompareRuns(ctx context.Context, runIDs []string) (*CompareResult, error) {
	if len(runIDs) == 0 {
		return nil, fmt.Errorf("%w: at least one run_id is required", ErrInvalidInput)
	}
	if len(runIDs) > 10 {
		return nil, fmt.Errorf("%w: at most 10 runs can be compared at once", ErrInvalidInput)
	}

	const q = `
		SELECT ` + metricSelectCols + `
		FROM backtest_stock_metrics m
		JOIN stocks s ON s.id = m.stock_id
		LEFT JOIN sectors sec ON sec.id = m.sector_id
		WHERE m.backtest_run_id = ANY($1::uuid[])
		ORDER BY s.symbol ASC, m.backtest_run_id ASC
	`
	rows, err := s.db.Query(ctx, q, runIDs)
	if err != nil {
		return nil, fmt.Errorf("compare runs: %w", err)
	}
	defer rows.Close()

	bySymbol := make(map[string]map[string]*StockMetric)
	for rows.Next() {
		m, err := scanMetric(rows)
		if err != nil {
			return nil, fmt.Errorf("scan compare metric: %w", err)
		}
		perRun, ok := bySymbol[m.Symbol]
		if !ok {
			perRun = make(map[string]*StockMetric, len(runIDs))
			bySymbol[m.Symbol] = perRun
		}
		perRun[m.BacktestRunID] = m
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate compare rows: %w", err)
	}

	symbols := make([]string, 0, len(bySymbol))
	for sym := range bySymbol {
		symbols = append(symbols, sym)
	}
	sort.Strings(symbols)

	out := make([]CompareRow, 0, len(symbols))
	for _, sym := range symbols {
		perRun := bySymbol[sym]
		cells := make([]CompareCell, len(runIDs))
		for i, rid := range runIDs {
			m, ok := perRun[rid]
			if !ok {
				cells[i] = CompareCell{RunID: rid, Missing: true}
			} else {
				cells[i] = CompareCell{RunID: rid, Missing: false, Metric: m}
			}
		}
		out = append(out, CompareRow{Symbol: sym, Runs: cells})
	}

	return &CompareResult{
		RunIDs: runIDs,
		Rows:   out,
	}, nil
}
