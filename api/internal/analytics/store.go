package analytics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/strategy-street/api/internal/analytics/scoring"
)

// DB abstracts *pgxpool.Pool for analytics queries and scoring updates.
type DB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Begin(ctx context.Context) (pgx.Tx, error)
}

// PostgresStore implements Store on PostgreSQL.
type PostgresStore struct {
	db  DB
	cfg scoring.Config
}

// NewPostgresStore constructs a PostgresStore using cfg (or DefaultConfig if zero).
func NewPostgresStore(db DB, cfg scoring.Config) *PostgresStore {
	if cfg.MinTradesFloor <= 0 {
		cfg = scoring.DefaultConfig()
	}
	return &PostgresStore{db: db, cfg: cfg}
}

// ScoreRun computes sector composite scores, ranks, and scoring_meta for a run,
// updates stock-level composite_score, and refreshes mv_best_strategy_per_stock.
// Calling ScoreRun multiple times on the same run is deterministic and idempotent.
func (s *PostgresStore) ScoreRun(ctx context.Context, runID string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin score tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Aggregate per-sector metrics using percentile_cont(0.5) for median sharpe.
	// Stocks with < MinTradesFloor or no_trades/no_losses flags are excluded from adequate_count.
	const aggQ = `
		SELECT
			COALESCE(m.sector_id, 0) AS sec_id,
			COUNT(*)::int AS total_stocks,
			COUNT(*) FILTER (
				WHERE m.total_trades >= $2
				  AND NOT (m.total_trades = 0)
				  AND NOT (m.win_rate_pct >= 100.0 AND m.max_drawdown_pct = 0.0)
			)::int AS adequate_stocks,
			COALESCE(SUM(m.total_trades), 0)::int AS total_trades,
			COALESCE(AVG(m.win_rate_pct) FILTER (WHERE m.total_trades >= $2), AVG(m.win_rate_pct), 0) AS avg_win_rate,
			COALESCE(
				PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY m.sharpe_ratio) FILTER (WHERE m.total_trades >= $2),
				PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY m.sharpe_ratio),
				0
			) AS median_sharpe,
			COALESCE(AVG(m.profit_factor) FILTER (WHERE m.total_trades >= $2), AVG(m.profit_factor), 0) AS avg_pf,
			COALESCE(AVG(m.max_drawdown_pct) FILTER (WHERE m.total_trades >= $2), AVG(m.max_drawdown_pct), 0) AS avg_dd,
			COALESCE(AVG(m.return_pct), 0) AS avg_ret,
			COALESCE(SUM(m.net_pnl), 0) AS net_pnl,
			(ARRAY_AGG(m.stock_id ORDER BY m.net_pnl DESC, m.stock_id ASC))[1] AS best_stock_id
		FROM backtest_stock_metrics m
		WHERE m.backtest_run_id = $1::uuid
		GROUP BY COALESCE(m.sector_id, 0)
		ORDER BY sec_id ASC
	`

	rows, err := tx.Query(ctx, aggQ, runID, s.cfg.MinTradesFloor)
	if err != nil {
		return fmt.Errorf("aggregate sector inputs: %w", err)
	}

	type sectorExtra struct {
		secID       int64
		totalStocks int
		totalTrades int
		avgWin      float64
		medSharpe   float64
		avgPF       float64
		avgDD       float64
		avgRet      float64
		netPnL      float64
		bestStockID *int
	}
	var inputs []scoring.SectorInput
	extras := make(map[int64]sectorExtra)

	for rows.Next() {
		var (
			secID          int64
			totalStocks    int
			adequateStocks int
			totalTrades    int
			avgWin         float64
			medSharpe      float64
			avgPF          float64
			avgDD          float64
			avgRet         float64
			netPnL         float64
			bestStockID    *int
		)
		if err := rows.Scan(
			&secID, &totalStocks, &adequateStocks, &totalTrades,
			&avgWin, &medSharpe, &avgPF, &avgDD, &avgRet, &netPnL, &bestStockID,
		); err != nil {
			rows.Close()
			return fmt.Errorf("scan sector input: %w", err)
		}
		inputs = append(inputs, scoring.SectorInput{
			SectorID:           secID,
			AvgWinRatePct:      avgWin,
			MedianSharpe:       medSharpe,
			AvgProfitFactor:    avgPF,
			AvgMaxDrawdownPct:  avgDD,
			TotalTrades:        totalTrades,
			AdequateStockCount: adequateStocks,
			TotalStockCount:    totalStocks,
		})
		extras[secID] = sectorExtra{
			secID: secID, totalStocks: totalStocks, totalTrades: totalTrades,
			avgWin: avgWin, medSharpe: medSharpe, avgPF: avgPF, avgDD: avgDD,
			avgRet: avgRet, netPnL: netPnL, bestStockID: bestStockID,
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("iterate sector inputs: %w", err)
	}
	rows.Close()

	if len(inputs) == 0 {
		return tx.Commit(ctx)
	}

	scored, meta := scoring.ScoreSectors(inputs, s.cfg)
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return fmt.Errorf("marshal scoring_meta: %w", err)
	}

	for _, res := range scored {
		ex := extras[res.SectorID]
		bdJSON, err := json.Marshal(res.Breakdown)
		if err != nil {
			return fmt.Errorf("marshal score_breakdown: %w", err)
		}

		var dbSecID *int64
		if res.SectorID > 0 {
			id := res.SectorID
			dbSecID = &id
		}

		const upsertSector = `
			INSERT INTO backtest_sector_summary (
				backtest_run_id, sector_id, stock_count, trade_count,
				avg_win_rate_pct, avg_return_pct, median_sharpe, best_stock_id,
				composite_score, rank, insufficient_data, avg_profit_factor,
				avg_max_drawdown_pct, net_pnl, scoring_meta, score_breakdown
			) VALUES (
				$1::uuid, $2, $3, $4,
				$5, $6, $7, $8,
				$9, $10, $11, $12,
				$13, $14, $15::jsonb, $16::jsonb
			)
			ON CONFLICT (backtest_run_id, sector_id) DO UPDATE SET
				stock_count          = EXCLUDED.stock_count,
				trade_count          = EXCLUDED.trade_count,
				avg_win_rate_pct     = EXCLUDED.avg_win_rate_pct,
				avg_return_pct       = EXCLUDED.avg_return_pct,
				median_sharpe        = EXCLUDED.median_sharpe,
				best_stock_id        = EXCLUDED.best_stock_id,
				composite_score      = EXCLUDED.composite_score,
				rank                 = EXCLUDED.rank,
				insufficient_data    = EXCLUDED.insufficient_data,
				avg_profit_factor    = EXCLUDED.avg_profit_factor,
				avg_max_drawdown_pct = EXCLUDED.avg_max_drawdown_pct,
				net_pnl              = EXCLUDED.net_pnl,
				scoring_meta         = EXCLUDED.scoring_meta,
				score_breakdown      = EXCLUDED.score_breakdown
		`
		if _, err := tx.Exec(
			ctx, upsertSector,
			runID, dbSecID, ex.totalStocks, ex.totalTrades,
			ex.avgWin, ex.avgRet, ex.medSharpe, ex.bestStockID,
			res.CompositeScore, res.Rank, res.InsufficientData, ex.avgPF,
			ex.avgDD, ex.netPnL, string(metaJSON), string(bdJSON),
		); err != nil {
			return fmt.Errorf("upsert scored sector summary: %w", err)
		}
	}

	// Score individual stocks using the same bounds so mv_best_strategy_per_stock ranks accurately.
	const updateStocks = `
		UPDATE backtest_stock_metrics m
		SET insufficient_data = (m.total_trades < $2 OR (m.win_rate_pct >= 100.0 AND m.max_drawdown_pct = 0.0)),
		    composite_score = GREATEST(0.0, LEAST(100.0,
		        $3::double precision * CASE WHEN $5::double precision <= $4::double precision THEN 50.0 ELSE ((LEAST(GREATEST(m.win_rate_pct, $4::double precision), $5::double precision) - $4::double precision) / ($5::double precision - $4::double precision)) * 100.0 END
		      + $6::double precision * CASE WHEN $8::double precision <= $7::double precision THEN 50.0 ELSE ((LEAST(GREATEST(m.sharpe_ratio, $7::double precision), $8::double precision) - $7::double precision) / ($8::double precision - $7::double precision)) * 100.0 END
		      + $9::double precision * CASE WHEN $11::double precision <= $10::double precision THEN 50.0 ELSE ((LEAST(GREATEST(m.profit_factor, $10::double precision), $11::double precision) - $10::double precision) / ($11::double precision - $10::double precision)) * 100.0 END
		      - $12::double precision * CASE WHEN $14::double precision <= $13::double precision THEN 50.0 ELSE ((LEAST(GREATEST(GREATEST(0.0, m.max_drawdown_pct), $13::double precision), $14::double precision) - $13::double precision) / ($14::double precision - $13::double precision)) * 100.0 END
		    ))
		WHERE m.backtest_run_id = $1::uuid
	`
	b := meta.BoundsUsed
	if _, err := tx.Exec(
		ctx, updateStocks,
		runID, s.cfg.MinTradesFloor,
		s.cfg.WinRateWeight, b.WinRate.Low, b.WinRate.High,
		s.cfg.SharpeWeight, b.Sharpe.Low, b.Sharpe.High,
		s.cfg.ProfitFactorWeight, b.ProfitFactor.Low, b.ProfitFactor.High,
		s.cfg.DrawdownPenaltyWeight, b.MaxDrawdown.Low, b.MaxDrawdown.High,
	); err != nil {
		return fmt.Errorf("update stock composite_score: %w", err)
	}

	if _, err := tx.Exec(ctx, `REFRESH MATERIALIZED VIEW mv_best_strategy_per_stock`); err != nil {
		return fmt.Errorf("refresh mv_best_strategy_per_stock: %w", err)
	}

	return tx.Commit(ctx)
}

// GetSectorLeaderboard returns persisted sector scores, ranks, breakdowns, and run metadata.
func (s *PostgresStore) GetSectorLeaderboard(ctx context.Context, strategyID, timeframe, runID string) (*SectorLeaderboardResponse, error) {
	var rc RunContext
	if strings.TrimSpace(runID) != "" {
		const q = `
			SELECT r.id::text, sv.strategy_id::text, r.strategy_version_id::text, sv.version_number, r.timeframe, r.range_from, r.range_to
			FROM backtest_runs r
			JOIN strategy_versions sv ON sv.id = r.strategy_version_id
			WHERE r.id = $1::uuid AND sv.strategy_id = $2::uuid
		`
		err := s.db.QueryRow(ctx, q, runID, strategyID).Scan(
			&rc.RunID, &rc.StrategyID, &rc.StrategyVersionID, &rc.VersionNumber, &rc.Timeframe, &rc.From, &rc.To,
		)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("lookup run context: %w", err)
		}
	} else {
		const q = `
			SELECT r.id::text, sv.strategy_id::text, r.strategy_version_id::text, sv.version_number, r.timeframe, r.range_from, r.range_to
			FROM backtest_runs r
			JOIN strategy_versions sv ON sv.id = r.strategy_version_id
			WHERE sv.strategy_id = $1::uuid
			  AND ($2 = '' OR r.timeframe = $2)
			  AND r.finalised_at IS NOT NULL
			ORDER BY r.created_at DESC
			LIMIT 1
		`
		err := s.db.QueryRow(ctx, q, strategyID, strings.TrimSpace(timeframe)).Scan(
			&rc.RunID, &rc.StrategyID, &rc.StrategyVersionID, &rc.VersionNumber, &rc.Timeframe, &rc.From, &rc.To,
		)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("lookup latest finalised run: %w", err)
		}
	}
	rc.From = rc.From.UTC()
	rc.To = rc.To.UTC()

	const secQ = `
		SELECT
			b.sector_id,
			COALESCE(sec.name, 'Uncategorized') AS sector_name,
			b.rank,
			b.composite_score,
			b.insufficient_data,
			b.stock_count,
			b.trade_count,
			b.avg_win_rate_pct,
			b.avg_return_pct,
			b.median_sharpe,
			b.avg_profit_factor,
			b.avg_max_drawdown_pct,
			b.net_pnl,
			b.best_stock_id,
			st.symbol,
			b.scoring_meta,
			b.score_breakdown
		FROM backtest_sector_summary b
		LEFT JOIN sectors sec ON sec.id = b.sector_id
		LEFT JOIN stocks st ON st.id = b.best_stock_id
		WHERE b.backtest_run_id = $1::uuid
		ORDER BY b.rank ASC, b.sector_id ASC NULLS LAST
	`
	rows, err := s.db.Query(ctx, secQ, rc.RunID)
	if err != nil {
		return nil, fmt.Errorf("query sector leaderboard: %w", err)
	}
	defer rows.Close()

	resp := &SectorLeaderboardResponse{
		Run:     rc,
		Sectors: make([]SectorLeaderboardRow, 0),
	}
	var metaCaptured bool

	for rows.Next() {
		var (
			row    SectorLeaderboardRow
			metaB  []byte
			bdB    []byte
		)
		if err := rows.Scan(
			&row.SectorID, &row.SectorName, &row.Rank, &row.CompositeScore, &row.InsufficientData,
			&row.StockCount, &row.TradeCount, &row.AvgWinRatePct, &row.AvgReturnPct,
			&row.MedianSharpe, &row.AvgProfitFactor, &row.AvgMaxDrawdown, &row.NetPnL,
			&row.BestStockID, &row.BestSymbol, &metaB, &bdB,
		); err != nil {
			return nil, fmt.Errorf("scan sector leaderboard row: %w", err)
		}
		if !metaCaptured && len(metaB) > 0 {
			_ = json.Unmarshal(metaB, &resp.ScoringMeta)
			metaCaptured = true
		}
		if len(bdB) > 0 {
			_ = json.Unmarshal(bdB, &row.ScoreBreakdown)
		}
		resp.Sectors = append(resp.Sectors, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate sector leaderboard: %w", err)
	}
	return resp, nil
}

// GetBestStrategies returns ranked strategies for a symbol and timeframe from mv_best_strategy_per_stock.
func (s *PostgresStore) GetBestStrategies(ctx context.Context, symbol, timeframe string, limit int) (*BestStrategiesResponse, error) {
	sym := strings.ToUpper(strings.TrimSpace(symbol))
	tf := strings.TrimSpace(timeframe)
	if sym == "" || tf == "" {
		return nil, fmt.Errorf("%w: symbol and timeframe are required", ErrInvalidInput)
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	var stockID int
	err := s.db.QueryRow(ctx, `SELECT id FROM stocks WHERE UPPER(symbol) = $1`, sym).Scan(&stockID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("lookup stock %q: %w", sym, err)
	}

	const q = `
		SELECT
			stock_id, symbol, timeframe, strategy_id, strategy_name,
			strategy_version_id, version_number, backtest_run_id,
			composite_score, win_rate_pct, sharpe_ratio, profit_factor,
			net_pnl, return_pct, max_drawdown_pct, total_trades,
			insufficient_data, live_paper_win_rate_pct, paper_status
		FROM mv_best_strategy_per_stock
		WHERE stock_id = $1 AND timeframe = $2
		ORDER BY composite_score DESC
		LIMIT $3
	`
	rows, err := s.db.Query(ctx, q, stockID, tf, limit)
	if err != nil {
		return nil, fmt.Errorf("query best strategies: %w", err)
	}
	defer rows.Close()

	out := &BestStrategiesResponse{
		Symbol:     sym,
		Timeframe:  tf,
		Strategies: make([]BestStrategyRow, 0),
	}
	for rows.Next() {
		var r BestStrategyRow
		if err := rows.Scan(
			&r.StockID, &r.Symbol, &r.Timeframe, &r.StrategyID, &r.StrategyName,
			&r.StrategyVersionID, &r.VersionNumber, &r.BacktestRunID,
			&r.CompositeScore, &r.WinRatePct, &r.SharpeRatio, &r.ProfitFactor,
			&r.NetPnL, &r.ReturnPct, &r.MaxDrawdownPct, &r.TotalTrades,
			&r.InsufficientData, &r.LivePaperWinRate, &r.PaperStatus,
		); err != nil {
			return nil, fmt.Errorf("scan best strategy row: %w", err)
		}
		out.Strategies = append(out.Strategies, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate best strategies: %w", err)
	}
	return out, nil
}
