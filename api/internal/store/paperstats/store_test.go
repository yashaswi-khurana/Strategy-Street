package paperstats_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/paper/sizing"
	paperstore "github.com/strategy-street/api/internal/store/paper"
	"github.com/strategy-street/api/internal/store/paperledger"
	"github.com/strategy-street/api/internal/store/paperstats"
	"github.com/strategy-street/api/internal/store/strategies"
)

func setupStatsPostgres(t *testing.T) (*pgxpool.Pool, int64, string, func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		dsn = "postgres://postgres:2810@localhost:5433/strategystreet?sslmode=disable"
	}

	localPool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Skipf("Postgres unavailable: %v", err)
	}
	if pingErr := localPool.Ping(ctx); pingErr != nil {
		localPool.Close()
		t.Skipf("Postgres ping failed: %v", pingErr)
	}

	schema := fmt.Sprintf("test_ss028_%d", time.Now().UnixNano())
	_, err = localPool.Exec(ctx, fmt.Sprintf("CREATE SCHEMA %s", schema))
	require.NoError(t, err)
	localPool.Close()

	cfg, err := pgxpool.ParseConfig(dsn)
	require.NoError(t, err)
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)

	for _, mig := range []string{
		"0001_metadata.up.sql",
		"0009_strategies.up.sql",
		"0013_paper_deployments.up.sql",
		"0014_paper_ledger.up.sql",
		"0016_paper_deployment_stats.up.sql",
		"0017_strategy_soft_delete.up.sql",
	} {
		path := filepath.Join("..", "..", "..", "..", "db", "migrations", mig)
		rawSQL, readErr := os.ReadFile(path)
		require.NoError(t, readErr)
		_, execErr := pool.Exec(ctx, string(rawSQL))
		require.NoError(t, execErr, "migration %s failed", mig)
	}

	var stockID int64
	err = pool.QueryRow(ctx, `
		INSERT INTO stocks (instrument_key, symbol, company_name, exchange, lot_size, tick_size, is_active)
		VALUES ('NSE_EQ|INE002A01018', 'RELIANCE', 'Reliance Industries', 'NSE', 1, 0.05, TRUE)
		RETURNING id
	`).Scan(&stockID)
	require.NoError(t, err)

	st := strategies.NewPostgresStore(pool)
	sRes, err := st.CreateStrategy(ctx, strategies.CreateStrategyInput{
		UserID:       "user-1",
		Name:         "stats-strat",
		PythonCode:   "class S: pass",
		ASTHash:      "hash-stats",
		RulesVersion: "1.0.0",
	})
	require.NoError(t, err)

	return pool, stockID, sRes.VersionID, func() {
		_, _ = pool.Exec(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE", schema))
		pool.Close()
	}
}

func TestPaperStats_SummaryKeysetEquityCurveAndReconcile(t *testing.T) {
	pool, stockID, verID, cleanup := setupStatsPostgres(t)
	defer cleanup()

	ctx := context.Background()
	ps := paperstore.NewPostgresStore(pool)
	ls := paperledger.NewPostgresStore(pool)
	stats := paperstats.NewPostgresStore(pool, nil)

	// Seed 5 deployments with trades
	tfs := []string{"1m", "5m", "10m", "15m", "30m"}
	var depIDs []string
	base := time.Date(2026, 11, 2, 9, 15, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		dep, err := ps.CreateDeployment(ctx, paperstore.CreateDeploymentInput{
			UserID:            "user-1",
			StrategyVersionID: verID,
			StockID:           stockID,
			Timeframe:         tfs[i],
			InitialCapital:    100000,
			SizingMode:        sizing.ModeFixedQty,
			SizingValue:       10,
		})
		require.NoError(t, err)
		depIDs = append(depIDs, dep.ID)

		// 2 wins (+500, +300) and 1 loss (-200) -> win_rate 66.6667%, net +600
		for j, pnl := range []float64{500, -200, 300} {
			_, err = ls.InsertTrade(ctx, paperledger.Trade{
				DeploymentID:    dep.ID,
				Side:            "BUY",
				EntryTime:       base.Add(time.Duration(j*10) * time.Minute),
				EntryPrice:      100,
				ExitTime:        base.Add(time.Duration(j*10+5) * time.Minute),
				ExitPrice:       100 + pnl/10,
				Qty:             10,
				GrossPnl:        pnl + 10,
				ChargesAndTaxes: 10,
				NetPnl:          pnl,
				IsWin:           pnl > 0,
			})
			require.NoError(t, err)
		}
	}

	// AC3: Summary matches recomputation across 5 deployments
	sum, err := stats.GetSummary(ctx, "user-1")
	require.NoError(t, err)
	require.Len(t, sum.Deployments, 5)
	require.Equal(t, 15, sum.TotalTrades)
	require.Equal(t, 10, sum.Wins)
	require.Equal(t, 5, sum.Losses)
	require.InDelta(t, 66.6666, sum.WinRatePct, 0.01)

	// Keyset pagination on deployment 0
	p1, err := stats.ListTradesKeyset(ctx, depIDs[0], "user-1", "", 2)
	require.NoError(t, err)
	require.Len(t, p1.Trades, 2)
	require.NotEmpty(t, p1.NextCursor)

	p2, err := stats.ListTradesKeyset(ctx, depIDs[0], "user-1", p1.NextCursor, 2)
	require.NoError(t, err)
	require.Len(t, p2.Trades, 1)
	require.Empty(t, p2.NextCursor)

	// AC7: Equity curve IST-ordered and cumulative
	curve, err := stats.GetEquityCurve(ctx, depIDs[0], "user-1", "5m")
	require.NoError(t, err)
	require.Len(t, curve, 4) // initial + 3 trades
	require.InDelta(t, 100000.0, curve[0].Equity, 1e-6)
	require.InDelta(t, 100500.0, curve[1].Equity, 1e-6)
	require.InDelta(t, 100300.0, curve[2].Equity, 1e-6)
	require.InDelta(t, 100600.0, curve[3].Equity, 1e-6)
	require.Contains(t, curve[1].TimeIST, "+05:30")

	// AC6: ReconcileAll returns 0 deltas when clean
	deltasClean, err := stats.ReconcileAll(ctx)
	require.NoError(t, err)
	require.Empty(t, deltasClean)

	// Corrupt a stats row and verify ReconcileAll repairs it and reports the delta
	_, err = pool.Exec(ctx, `UPDATE paper_deployment_stats SET total_trades = 99, win_rate_pct = 1.0 WHERE deployment_id = $1`, depIDs[0])
	require.NoError(t, err)

	deltasCorrupt, err := stats.ReconcileAll(ctx)
	require.NoError(t, err)
	require.Len(t, deltasCorrupt, 1)
	require.Equal(t, depIDs[0], deltasCorrupt[0].DeploymentID)
	require.Equal(t, 99, deltasCorrupt[0].OldTrades)
	require.Equal(t, 3, deltasCorrupt[0].NewTrades)
}

func TestPaperStats_200DeploymentsSummaryLatencyO1(t *testing.T) {
	pool, stockID, verID, cleanup := setupStatsPostgres(t)
	defer cleanup()

	ctx := context.Background()
	stats := paperstats.NewPostgresStore(pool, nil)

	// Bulk-insert 200 deployments + wallets + stats directly to benchmark O(1) summary query.
	for i := 0; i < 200; i++ {
		var depID string
		err := pool.QueryRow(ctx, `
			INSERT INTO paper_deployments (user_id, strategy_version_id, stock_id, timeframe, initial_capital, current_equity, status)
			VALUES ('user-load', $1, $2, '1m', 100000, 101000, 'PAUSED')
			RETURNING id
		`, verID, stockID).Scan(&depID)
		require.NoError(t, err)
		_, err = pool.Exec(ctx, `
			INSERT INTO paper_wallets (deployment_id, initial_capital, cash, equity, realized_pnl, unrealized_pnl)
			VALUES ($1, 100000, 101000, 101000, 1000, 0)
		`, depID)
		require.NoError(t, err)
		_, err = pool.Exec(ctx, `
			INSERT INTO paper_deployment_stats (deployment_id, total_trades, wins, losses, win_rate_pct, profit_factor)
			VALUES ($1, 10, 6, 4, 60, 1.8)
		`, depID)
		require.NoError(t, err)
	}

	start := time.Now()
	sum, err := stats.GetSummary(ctx, "user-load")
	elapsed := time.Since(start)
	require.NoError(t, err)
	require.Len(t, sum.Deployments, 200)
	require.Less(t, elapsed, 200*time.Millisecond, "200 deployments summary took %s", elapsed)
}
