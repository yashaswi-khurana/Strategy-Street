package strategies_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/strategy-street/api/internal/store/strategies"
)

func setupPostgres(t *testing.T) (*pgxpool.Pool, func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	// Prefer local Postgres (with isolated schema) when available.
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		dsn = "postgres://postgres:2810@localhost:5433/strategystreet?sslmode=disable"
	}

	if localPool, err := pgxpool.New(ctx, dsn); err == nil {
		if pingErr := localPool.Ping(ctx); pingErr == nil {
			schema := fmt.Sprintf("test_ss021_%d", time.Now().UnixNano())
			_, err = localPool.Exec(ctx, fmt.Sprintf("CREATE SCHEMA %s", schema))
			require.NoError(t, err)
			localPool.Close()

			cfg, err := pgxpool.ParseConfig(dsn)
			require.NoError(t, err)
			cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
			pool, err := pgxpool.NewWithConfig(ctx, cfg)
			require.NoError(t, err)

			migrationPath := filepath.Join("..", "..", "..", "..", "db", "migrations", "0009_strategies.up.sql")
			rawSQL, err := os.ReadFile(migrationPath)
			require.NoError(t, err)
			_, err = pool.Exec(ctx, string(rawSQL))
			require.NoError(t, err)

			softDeletePath := filepath.Join("..", "..", "..", "..", "db", "migrations", "0017_strategy_soft_delete.up.sql")
			softDeleteSQL, err := os.ReadFile(softDeletePath)
			require.NoError(t, err)
			_, err = pool.Exec(ctx, string(softDeleteSQL))
			require.NoError(t, err)

			return pool, func() {
				_, _ = pool.Exec(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE", schema))
				pool.Close()
			}
		}
		localPool.Close()
	}

	if testing.Short() {
		t.Skip("skipping container integration test in short mode")
	}

	pgContainer, err := tcpostgres.Run(ctx,
		"timescale/timescaledb:2.15.3-pg16",
		tcpostgres.WithDatabase("strategystreet_test"),
		tcpostgres.WithUsername("postgres"),
		tcpostgres.WithPassword("postgres"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(60*time.Second),
		),
	)
	if err != nil {
		t.Skipf("Postgres and Docker testcontainer unavailable: %v", err)
	}

	connStr, err := pgContainer.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)

	pool, err := pgxpool.New(ctx, connStr)
	require.NoError(t, err)

	migrationPath := filepath.Join("..", "..", "..", "..", "db", "migrations", "0009_strategies.up.sql")
	rawSQL, err := os.ReadFile(migrationPath)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(rawSQL))
	require.NoError(t, err)

	softDeletePath := filepath.Join("..", "..", "..", "..", "db", "migrations", "0017_strategy_soft_delete.up.sql")
	softDeleteSQL, err := os.ReadFile(softDeletePath)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(softDeleteSQL))
	require.NoError(t, err)

	cleanup := func() {
		pool.Close()
		_ = pgContainer.Terminate(context.Background())
	}
	return pool, cleanup
}

func TestPostgresStoreImmutableVersionsAndConcurrency(t *testing.T) {
	pool, cleanup := setupPostgres(t)
	defer cleanup()

	store := strategies.NewPostgresStore(pool)
	ctx := context.Background()

	// 1. Create strategy -> version 1
	c1, err := store.CreateStrategy(ctx, strategies.CreateStrategyInput{
		UserID:       "user-1",
		Name:         "EMA Cross",
		Description:  "Initial",
		PythonCode:   "class S: pass",
		Parameters:   map[string]any{"fast": 9, "slow": 21},
		ASTHash:      "hash-v1",
		RulesVersion: "1.0.0",
	})
	require.NoError(t, err)
	require.NotEmpty(t, c1.StrategyID)
	require.NotEmpty(t, c1.VersionID)
	require.Equal(t, 1, c1.VersionNumber)

	// Duplicate strategy name for same user -> ErrDuplicateStrategyName
	_, err = store.CreateStrategy(ctx, strategies.CreateStrategyInput{
		UserID:       "user-1",
		Name:         "EMA Cross",
		PythonCode:   "class S2: pass",
		ASTHash:      "hash-other",
		RulesVersion: "1.0.0",
	})
	require.ErrorIs(t, err, strategies.ErrDuplicateStrategyName)

	// 2. Identical ast_hash resubmission -> idempotent, returns version 1
	idem, err := store.CreateVersion(ctx, strategies.CreateVersionInput{
		UserID:       "user-1",
		StrategyID:   c1.StrategyID,
		PythonCode:   "class S: pass # comment",
		Parameters:   map[string]any{"fast": 9},
		ASTHash:      "hash-v1",
		RulesVersion: "1.0.0",
	})
	require.NoError(t, err)
	require.True(t, idem.Idempotent)
	require.Equal(t, c1.VersionID, idem.VersionID)
	require.Equal(t, 1, idem.VersionNumber)

	// 3. Direct SQL UPDATE and DELETE on strategy_versions must fail at DB level
	_, err = pool.Exec(ctx, "UPDATE strategy_versions SET python_code = 'x' WHERE id = $1::uuid", c1.VersionID)
	require.Error(t, err)
	require.Contains(t, err.Error(), "append-only")

	_, err = pool.Exec(ctx, "DELETE FROM strategy_versions WHERE id = $1::uuid", c1.VersionID)
	require.Error(t, err)
	require.Contains(t, err.Error(), "append-only")

	// 4. Two concurrent CreateVersion calls -> gap-free versions 2 and 3
	var wg sync.WaitGroup
	errs := make([]error, 2)
	outs := make([]strategies.CreateVersionOutput, 2)
	hashes := []string{"hash-concurrent-a", "hash-concurrent-b"}

	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			outs[idx], errs[idx] = store.CreateVersion(ctx, strategies.CreateVersionInput{
				UserID:       "user-1",
				StrategyID:   c1.StrategyID,
				PythonCode:   "class S: val = " + hashes[idx],
				Parameters:   map[string]any{"fast": 10 + idx},
				ASTHash:      hashes[idx],
				RulesVersion: "1.0.0",
			})
		}(i)
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])

	versNums := []int{outs[0].VersionNumber, outs[1].VersionNumber}
	sort.Ints(versNums)
	require.Equal(t, []int{2, 3}, versNums)

	// 5. ListVersions returns newest-first (3, 2, 1) and v1 is untouched
	vers, err := store.ListVersions(ctx, "user-1", c1.StrategyID)
	require.NoError(t, err)
	require.Len(t, vers, 3)
	require.Equal(t, []int{3, 2, 1}, []int{vers[0].VersionNumber, vers[1].VersionNumber, vers[2].VersionNumber})
	require.Equal(t, "class S: pass", vers[2].PythonCode)
	require.Equal(t, "hash-v1", vers[2].ASTHash)

	// current_version is 3
	st, err := store.GetStrategy(ctx, "user-1", c1.StrategyID, false)
	require.NoError(t, err)
	require.Equal(t, 3, st.CurrentVersion)
}
