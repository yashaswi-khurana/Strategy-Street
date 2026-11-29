package backtests_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/store/backtests"
	"github.com/strategy-street/api/internal/store/strategies"
)

func setupPostgres(t *testing.T) (*pgxpool.Pool, string, func()) {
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

	schema := fmt.Sprintf("test_ss022_%d", time.Now().UnixNano())
	_, err = localPool.Exec(ctx, fmt.Sprintf("CREATE SCHEMA %s", schema))
	require.NoError(t, err)
	localPool.Close()

	cfg, err := pgxpool.ParseConfig(dsn)
	require.NoError(t, err)
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)

	for _, name := range []string{"0009_strategies.up.sql", "0010_backtest_runs.up.sql"} {
		rawSQL, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "db", "migrations", name))
		require.NoError(t, err)
		_, err = pool.Exec(ctx, string(rawSQL))
		require.NoError(t, err)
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
	return pool, created.VersionID, cleanup
}

func TestPostgresStore_LifecycleAndRecovery(t *testing.T) {
	pool, versionID, cleanup := setupPostgres(t)
	defer cleanup()

	ctx := context.Background()
	store := backtests.NewPostgresStore(pool)

	from := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	run, err := store.CreateRun(ctx, &backtests.Run{
		UserID:            "dev-user",
		StrategyVersionID: versionID,
		Timeframe:         "5m",
		From:              from,
		To:                to,
		UniverseFilter:    backtests.UniverseFilter{Symbols: []string{"RELIANCE", "TCS"}},
		TotalStocks:       10,
		Params:            map[string]any{"ema_fast": 9},
		RulesVersion:      "v1",
	})
	require.NoError(t, err)
	require.Equal(t, backtests.StatusQueued, run.Status)
	require.Equal(t, 10, run.TotalStocks)

	require.NoError(t, store.MarkRunning(ctx, run.ID, time.Now().UTC()))
	require.NoError(t, store.FlushCounters(ctx, run.ID, 6, 1, time.Now().UTC()))

	got, err := store.GetRun(ctx, run.ID)
	require.NoError(t, err)
	require.Equal(t, backtests.StatusRunning, got.Status)
	require.Equal(t, 6, got.CompletedStocks)
	require.Equal(t, 1, got.FailedStocks)

	// Mark terminal and verify idempotent lookup
	require.NoError(t, store.MarkTerminal(ctx, run.ID, backtests.StatusCompleted, 10, 0, "", time.Now().UTC()))
	found, err := store.FindCompletedRun(ctx, versionID, "5m", from, to)
	require.NoError(t, err)
	require.Equal(t, run.ID, found.ID)

	// Seed a stale RUNNING row and verify boot-time crash recovery
	staleRun, err := store.CreateRun(ctx, &backtests.Run{
		UserID:            "dev-user",
		StrategyVersionID: versionID,
		Timeframe:         "15m",
		From:              from,
		To:                to,
		TotalStocks:       5,
		RulesVersion:      "v1",
	})
	require.NoError(t, err)
	staleTime := time.Now().UTC().Add(-2 * time.Minute)
	require.NoError(t, store.MarkRunning(ctx, staleRun.ID, staleTime))

	recovered, err := store.RecoverStaleRuns(ctx, time.Now().UTC().Add(-30*time.Second), time.Now().UTC())
	require.NoError(t, err)
	require.Contains(t, recovered, staleRun.ID)

	afterRec, err := store.GetRun(ctx, staleRun.ID)
	require.NoError(t, err)
	require.Equal(t, backtests.StatusFailed, afterRec.Status)
	require.NotEmpty(t, afterRec.Error)

	// ListRuns filter check
	listed, err := store.ListRuns(ctx, backtests.ListFilter{StrategyVersionID: versionID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, listed, 2)
}
