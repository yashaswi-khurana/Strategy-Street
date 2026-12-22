package backtestresults_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/store/backtestresults"
	"github.com/strategy-street/api/internal/store/backtests"
	"github.com/strategy-street/api/internal/store/strategies"
)

func setupPostgres(t *testing.T) (*pgxpool.Pool, string, []int, func()) {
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

	schema := fmt.Sprintf("test_ss023_%d", time.Now().UnixNano())
	_, err = localPool.Exec(ctx, fmt.Sprintf("CREATE SCHEMA %s", schema))
	require.NoError(t, err)
	localPool.Close()

	cfg, err := pgxpool.ParseConfig(dsn)
	require.NoError(t, err)
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)

	for _, name := range []string{"0001_metadata.up.sql", "0009_strategies.up.sql", "0010_backtest_runs.up.sql", "0011_backtest_results.up.sql", "0020_data_provenance.up.sql", "0029_backtest_metric_partial.up.sql"} {
		rawSQL, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "db", "migrations", name))
		require.NoError(t, err)
		_, err = pool.Exec(ctx, string(rawSQL))
		require.NoError(t, err)
	}

	// Seed 2 sectors and 10 stocks
	_, err = pool.Exec(ctx, `INSERT INTO sectors (id, name) VALUES (1, 'IT'), (2, 'Energy')`)
	require.NoError(t, err)

	stockIDs := make([]int, 0, 10)
	for i := 1; i <= 10; i++ {
		secID := 1
		if i > 5 {
			secID = 2
		}
		var sid int
		err := pool.QueryRow(ctx,
			`INSERT INTO stocks (instrument_key, symbol, company_name, sector_id) VALUES ($1, $2, $3, $4) RETURNING id`,
			fmt.Sprintf("NSE_EQ|INE%06d", i), fmt.Sprintf("SYM%02d", i), fmt.Sprintf("Company %d", i), secID,
		).Scan(&sid)
		require.NoError(t, err)
		stockIDs = append(stockIDs, sid)
	}

	stratStore := strategies.NewPostgresStore(pool)
	created, err := stratStore.CreateStrategy(ctx, strategies.CreateStrategyInput{
		UserID:       "dev-user",
		Name:         "test-strat-" + uuid.NewString()[:8],
		PythonCode:   "pass",
		ASTHash:      uuid.NewString(),
		RulesVersion: "v1",
	})
	require.NoError(t, err)

	cleanup := func() {
		_, _ = pool.Exec(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE", schema))
		pool.Close()
	}
	return pool, created.VersionID, stockIDs, cleanup
}

func TestResultsStore_UpsertPaginationSummaryCompareFinaliseAndExplain(t *testing.T) {
	pool, versionID, stockIDs, cleanup := setupPostgres(t)
	defer cleanup()

	ctx := context.Background()
	runStore := backtests.NewPostgresStore(pool)
	resStore := backtestresults.NewPostgresStore(pool)

	from := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	createRun := func(tf string) string {
		r, err := runStore.CreateRun(ctx, &backtests.Run{
			UserID:            "dev-user",
			StrategyVersionID: versionID,
			Timeframe:         tf,
			From:              from,
			To:                to,
			TotalStocks:       len(stockIDs),
			RulesVersion:      "v1",
		})
		require.NoError(t, err)
		return r.ID
	}

	run1 := createRun("5m")
	run2 := createRun("15m")
	run3 := createRun("1h")

	// 1. Triple-replay UpsertStockMetric -> single row per (run, stock)
	for replay := 0; replay < 3; replay++ {
		require.NoError(t, resStore.UpsertStockMetric(ctx, &backtestresults.StockMetric{
			BacktestRunID:  run1,
			StockID:        stockIDs[0],
			Timeframe:      "5m",
			TotalTrades:    20,
			WinRatePct:     60.0,
			NetPnL:         1500.0,
			ReturnPct:      15.0,
			ProfitFactor:   1.8,
			SharpeRatio:    2.1,
			MaxDrawdownPct: 5.0,
			TradesURI:      "local://run1/SYM01_trades.json",
		}))
	}

	var count int
	require.NoError(t, pool.QueryRow(ctx, `SELECT COUNT(*) FROM backtest_stock_metrics WHERE backtest_run_id = $1::uuid AND stock_id = $2`, run1, stockIDs[0]).Scan(&count))
	require.Equal(t, 1, count)

	// Seed stocks 1..7 in run1 (stockIDs[1..6])
	for i := 1; i < 7; i++ {
		require.NoError(t, resStore.UpsertStockMetric(ctx, &backtestresults.StockMetric{
			BacktestRunID: run1,
			StockID:       stockIDs[i],
			Timeframe:     "5m",
			TotalTrades:   10 + i,
			WinRatePct:    50.0 + float64(i),
			NetPnL:        float64(i * 100),
			ReturnPct:     float64(i),
			SharpeRatio:   float64(10-i) * 0.1,
		}))
	}

	// 2. Keyset pagination stability under concurrent inserts between page fetches
	page1, err := resStore.ListResults(ctx, run1, backtestresults.ListQuery{
		Sort:  "sharpe_ratio",
		Order: "desc",
		Limit: 3,
	})
	require.NoError(t, err)
	require.Len(t, page1.Results, 3)
	require.True(t, page1.HasMore)

	// Insert new rows with lower sharpe while paging
	for i := 7; i < 9; i++ {
		require.NoError(t, resStore.UpsertStockMetric(ctx, &backtestresults.StockMetric{
			BacktestRunID: run1,
			StockID:       stockIDs[i],
			Timeframe:     "5m",
			TotalTrades:   5,
			WinRatePct:    40.0,
			NetPnL:        -50.0,
			ReturnPct:     -0.5,
			SharpeRatio:   -0.2,
		}))
	}

	seen := make(map[int]bool)
	for _, m := range page1.Results {
		seen[m.StockID] = true
	}
	cursor := page1.NextCursor
	for cursor != "" {
		p, err := resStore.ListResults(ctx, run1, backtestresults.ListQuery{
			Sort:   "sharpe_ratio",
			Order:  "desc",
			Limit:  3,
			Cursor: cursor,
		})
		require.NoError(t, err)
		for _, m := range p.Results {
			require.False(t, seen[m.StockID], "duplicate stock_id %d across cursor pages", m.StockID)
			seen[m.StockID] = true
		}
		cursor = p.NextCursor
	}
	require.Len(t, seen, 9)

	// 3. Unknown sort column -> ErrInvalidSort
	_, err = resStore.ListResults(ctx, run1, backtestresults.ListQuery{Sort: "evil_sql;DROP TABLE", Order: "desc"})
	require.ErrorIs(t, err, backtestresults.ErrInvalidSort)

	// 4. FinaliseRun idempotency + freeze semantics
	sec1, err := resStore.FinaliseRun(ctx, run1)
	require.NoError(t, err)
	require.Len(t, sec1, 2)

	sec2, err := resStore.FinaliseRun(ctx, run1)
	require.NoError(t, err)
	require.Equal(t, sec1, sec2)

	err = resStore.UpsertStockMetric(ctx, &backtestresults.StockMetric{
		BacktestRunID: run1,
		StockID:       stockIDs[9],
		Timeframe:     "5m",
	})
	require.ErrorIs(t, err, backtestresults.ErrRunFinalised)

	// 5. Summary reconciles counts and best/worst stock
	summary, err := resStore.GetSummary(ctx, run1)
	require.NoError(t, err)
	require.Equal(t, 9, summary.StockCount)
	require.NotNil(t, summary.BestStock)
	require.Equal(t, stockIDs[0], summary.BestStock.StockID)
	require.NotNil(t, summary.WorstStock)
	require.Equal(t, -50.0, summary.WorstStock.NetPnL)
	require.Len(t, summary.Sectors, 2)

	// 6. CompareRuns across 3 runs with missing markers
	require.NoError(t, resStore.UpsertStockMetric(ctx, &backtestresults.StockMetric{BacktestRunID: run2, StockID: stockIDs[0], Timeframe: "15m", NetPnL: 900}))
	require.NoError(t, resStore.UpsertStockMetric(ctx, &backtestresults.StockMetric{BacktestRunID: run3, StockID: stockIDs[1], Timeframe: "1h", NetPnL: 400}))

	cmp, err := resStore.CompareRuns(ctx, []string{run1, run2, run3})
	require.NoError(t, err)
	require.Len(t, cmp.RunIDs, 3)
	require.NotEmpty(t, cmp.Rows)
	// SYM01 should be present in run1 and run2, missing in run3
	for _, row := range cmp.Rows {
		if row.Symbol == "SYM01" {
			require.False(t, row.Runs[0].Missing)
			require.False(t, row.Runs[1].Missing)
			require.True(t, row.Runs[2].Missing)
		}
	}

	// 7. EXPLAIN plan check for the two hottest sort queries
	_, err = pool.Exec(ctx, `SET enable_seqscan = off`)
	require.NoError(t, err)
	for _, col := range []string{"net_pnl", "sharpe_ratio"} {
		explainSQL := fmt.Sprintf(`
			EXPLAIN (COSTS OFF)
			SELECT m.id, m.stock_id, m.%s
			FROM backtest_stock_metrics m
			WHERE m.backtest_run_id = $1::uuid
			ORDER BY m.%s DESC, m.stock_id DESC
			LIMIT 50
		`, col, col)
		rows, err := pool.Query(ctx, explainSQL, run1)
		require.NoError(t, err)
		var lines []string
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			lines = append(lines, line)
		}
		rows.Close()
		plan := strings.Join(lines, "\n")
		t.Logf("EXPLAIN (%s DESC):\n%s", col, plan)
		require.Contains(t, plan, "idx_bsm_run_")
	}
}
