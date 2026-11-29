package analytics_test

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/analytics"
	"github.com/strategy-street/api/internal/analytics/scoring"
	"github.com/strategy-street/api/internal/store/backtestresults"
	"github.com/strategy-street/api/internal/store/backtests"
	"github.com/strategy-street/api/internal/store/strategies"
)

func setupPostgres(t *testing.T) (*pgxpool.Pool, func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		dsn = "postgres://postgres:postgres@localhost:5433/strategystreet?sslmode=disable"
	}

	localPool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Skipf("Postgres unavailable: %v", err)
	}
	if err := localPool.Ping(ctx); err != nil {
		localPool.Close()
		t.Skipf("Postgres ping failed: %v", err)
	}

	schema := fmt.Sprintf("test_ss024_%d", time.Now().UnixNano())
	_, err = localPool.Exec(ctx, fmt.Sprintf("CREATE SCHEMA %s", schema))
	require.NoError(t, err)
	localPool.Close()

	cfg, err := pgxpool.ParseConfig(dsn)
	require.NoError(t, err)
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)

	migrations := []string{
		"0001_metadata.up.sql",
		"0009_strategies.up.sql",
		"0010_backtest_runs.up.sql",
		"0011_backtest_results.up.sql",
		"0012_sector_scoring.up.sql",
	}
	for _, name := range migrations {
		rawSQL, err := os.ReadFile(filepath.Join("..", "..", "..", "db", "migrations", name))
		require.NoError(t, err)
		_, err = pool.Exec(ctx, string(rawSQL))
		require.NoError(t, err)
	}

	return pool, func() {
		_, _ = pool.Exec(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE", schema))
		pool.Close()
	}
}

func TestAnalyticsStore_SectorScoringBestStrategiesAndExplain(t *testing.T) {
	pool, cleanup := setupPostgres(t)
	defer cleanup()

	ctx := context.Background()

	// Seed 6 sectors (5 adequate + 1 fluke) and 6 stocks
	sectors := []string{"IT", "Banking", "Energy", "Pharma", "Auto", "FlukeSector"}
	for i, name := range sectors {
		_, err := pool.Exec(ctx, `INSERT INTO sectors (id, name) VALUES ($1, $2)`, i+1, name)
		require.NoError(t, err)
	}

	symbols := []string{"TCS", "HDFCBANK", "RELIANCE", "SUNPHARMA", "TATAMOTORS", "FLUKE"}
	stockIDs := make([]int, len(symbols))
	for i, sym := range symbols {
		err := pool.QueryRow(ctx,
			`INSERT INTO stocks (instrument_key, symbol, company_name, sector_id) VALUES ($1, $2, $3, $4) RETURNING id`,
			fmt.Sprintf("NSE_EQ|INE%06d", i+1), sym, sym+" Ltd", i+1,
		).Scan(&stockIDs[i])
		require.NoError(t, err)
	}

	stratStore := strategies.NewPostgresStore(pool)
	s1, err := stratStore.CreateStrategy(ctx, strategies.CreateStrategyInput{
		UserID: "dev-user", Name: "EMA-Crossover-" + uuid.NewString()[:6],
		PythonCode: "pass", ASTHash: uuid.NewString(), RulesVersion: "v1",
	})
	require.NoError(t, err)
	s2, err := stratStore.CreateStrategy(ctx, strategies.CreateStrategyInput{
		UserID: "dev-user", Name: "Mean-Reversion-" + uuid.NewString()[:6],
		PythonCode: "pass", ASTHash: uuid.NewString(), RulesVersion: "v1",
	})
	require.NoError(t, err)

	runStore := backtests.NewPostgresStore(pool)
	resStore := backtestresults.NewPostgresStore(pool)
	anaStore := analytics.NewPostgresStore(pool, scoring.DefaultConfig())

	from := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	r1, err := runStore.CreateRun(ctx, &backtests.Run{
		UserID: "dev-user", StrategyVersionID: s1.VersionID, Timeframe: "5m",
		From: from, To: to, TotalStocks: 6, RulesVersion: "v1",
	})
	require.NoError(t, err)

	// Insert metrics for 5 adequate sectors + 1-trade fluke sector
	metrics := []backtestresults.StockMetric{
		{BacktestRunID: r1.ID, StockID: stockIDs[0], Timeframe: "5m", TotalTrades: 100, WinRatePct: 70, SharpeRatio: 2.2, ProfitFactor: 2.4, MaxDrawdownPct: 5, NetPnL: 5000, ReturnPct: 25},
		{BacktestRunID: r1.ID, StockID: stockIDs[1], Timeframe: "5m", TotalTrades: 80, WinRatePct: 60, SharpeRatio: 1.5, ProfitFactor: 1.8, MaxDrawdownPct: 10, NetPnL: 3000, ReturnPct: 15},
		{BacktestRunID: r1.ID, StockID: stockIDs[2], Timeframe: "5m", TotalTrades: 60, WinRatePct: 50, SharpeRatio: 1.0, ProfitFactor: 1.4, MaxDrawdownPct: 15, NetPnL: 1500, ReturnPct: 8},
		{BacktestRunID: r1.ID, StockID: stockIDs[3], Timeframe: "5m", TotalTrades: 50, WinRatePct: 45, SharpeRatio: 0.6, ProfitFactor: 1.1, MaxDrawdownPct: 20, NetPnL: 500, ReturnPct: 3},
		{BacktestRunID: r1.ID, StockID: stockIDs[4], Timeframe: "5m", TotalTrades: 40, WinRatePct: 35, SharpeRatio: 0.1, ProfitFactor: 0.8, MaxDrawdownPct: 30, NetPnL: -500, ReturnPct: -3},
		{BacktestRunID: r1.ID, StockID: stockIDs[5], Timeframe: "5m", TotalTrades: 1, WinRatePct: 100, SharpeRatio: 9.0, ProfitFactor: 10.0, MaxDrawdownPct: 0, NetPnL: 100, ReturnPct: 1},
	}
	for i := range metrics {
		require.NoError(t, resStore.UpsertStockMetric(ctx, &metrics[i]))
	}

	_, err = resStore.FinaliseRun(ctx, r1.ID)
	require.NoError(t, err)
	require.NoError(t, anaStore.ScoreRun(ctx, r1.ID))

	// Recompute twice -> deterministic
	lb1, err := anaStore.GetSectorLeaderboard(ctx, s1.StrategyID, "5m", r1.ID)
	require.NoError(t, err)
	require.NoError(t, anaStore.ScoreRun(ctx, r1.ID))
	lb2, err := anaStore.GetSectorLeaderboard(ctx, s1.StrategyID, "5m", r1.ID)
	require.NoError(t, err)
	require.Equal(t, lb1.ScoringMeta, lb2.ScoringMeta)
	require.Equal(t, lb1.Sectors, lb2.Sectors)

	require.Len(t, lb1.Sectors, 6)
	require.Equal(t, "IT", lb1.Sectors[0].SectorName)
	require.Equal(t, 1, lb1.Sectors[0].Rank)
	require.InDelta(t, 100.00, lb1.Sectors[0].CompositeScore, 0.01)

	// 1-trade fluke sector must be marked insufficient_data and ranked last
	last := lb1.Sectors[5]
	require.Equal(t, "FlukeSector", last.SectorName)
	require.True(t, last.InsufficientData)
	require.Equal(t, 6, last.Rank)

	// Verify score_breakdown sums to composite_score
	for _, sec := range lb1.Sectors {
		raw := sec.ScoreBreakdown.WinRateComponent + sec.ScoreBreakdown.SharpeComponent + sec.ScoreBreakdown.PFComponent - sec.ScoreBreakdown.DrawdownPenalty
		expected := math.Max(0, math.Min(100, raw))
		require.InDelta(t, expected, sec.CompositeScore, 1e-6)
	}

	// Second strategy on TCS + live paper deployment win rate
	r2, err := runStore.CreateRun(ctx, &backtests.Run{
		UserID: "dev-user", StrategyVersionID: s2.VersionID, Timeframe: "5m",
		From: from, To: to, TotalStocks: 1, RulesVersion: "v1",
	})
	require.NoError(t, err)
	require.NoError(t, resStore.UpsertStockMetric(ctx, &backtestresults.StockMetric{
		BacktestRunID: r2.ID, StockID: stockIDs[0], Timeframe: "5m",
		TotalTrades: 50, WinRatePct: 48, SharpeRatio: 0.9, ProfitFactor: 1.3, MaxDrawdownPct: 18, NetPnL: 1200,
	}))
	_, err = resStore.FinaliseRun(ctx, r2.ID)
	require.NoError(t, err)
	require.NoError(t, anaStore.ScoreRun(ctx, r2.ID))

	// Insert live paper deployment for s1 on TCS
	_, err = pool.Exec(ctx,
		`INSERT INTO paper_deployments (strategy_version_id, stock_id, timeframe, status, win_rate_pct, total_trades) VALUES ($1::uuid, $2, '5m', 'ACTIVE', 64.5, 12)`,
		s1.VersionID, stockIDs[0],
	)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `REFRESH MATERIALIZED VIEW mv_best_strategy_per_stock`)
	require.NoError(t, err)

	best, err := anaStore.GetBestStrategies(ctx, "TCS", "5m", 10)
	require.NoError(t, err)
	require.Len(t, best.Strategies, 2)
	require.Equal(t, s1.StrategyID, best.Strategies[0].StrategyID)
	require.NotNil(t, best.Strategies[0].LivePaperWinRate)
	require.InDelta(t, 64.5, *best.Strategies[0].LivePaperWinRate, 0.01)
	require.GreaterOrEqual(t, best.Strategies[0].CompositeScore, best.Strategies[1].CompositeScore)

	// EXPLAIN check for best-strategies query
	_, err = pool.Exec(ctx, `SET enable_seqscan = off`)
	require.NoError(t, err)
	rows, err := pool.Query(ctx, `
		EXPLAIN (COSTS OFF)
		SELECT strategy_id, composite_score
		FROM mv_best_strategy_per_stock
		WHERE stock_id = $1 AND timeframe = '5m'
		ORDER BY composite_score DESC
		LIMIT 10
	`, stockIDs[0])
	require.NoError(t, err)
	var lines []string
	for rows.Next() {
		var l string
		require.NoError(t, rows.Scan(&l))
		lines = append(lines, l)
	}
	rows.Close()
	plan := strings.Join(lines, "\n")
	t.Logf("EXPLAIN (best-strategies):\n%s", plan)
	require.Contains(t, plan, "idx_mv_best_strategy_lookup")
}
