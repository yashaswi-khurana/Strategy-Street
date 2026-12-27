package paper_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/paper"
	"github.com/strategy-street/api/internal/paper/sizing"
	paperstore "github.com/strategy-street/api/internal/store/paper"
	"github.com/strategy-street/api/internal/store/strategies"
)

func setupPaperPostgres(t *testing.T) (*pgxpool.Pool, int64, int64, func()) {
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

	schema := fmt.Sprintf("test_ss025_%d", time.Now().UnixNano())
	_, err = localPool.Exec(ctx, fmt.Sprintf("CREATE SCHEMA %s", schema))
	require.NoError(t, err)
	localPool.Close()

	cfg, err := pgxpool.ParseConfig(dsn)
	require.NoError(t, err)
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)

	// Apply prerequisite tables (stocks, strategies, paper_deployments).
	for _, mig := range []string{
		"0001_metadata.up.sql",
		"0009_strategies.up.sql",
		"0013_paper_deployments.up.sql",
		"0017_strategy_soft_delete.up.sql",
	} {
		path := filepath.Join("..", "..", "..", "..", "db", "migrations", mig)
		rawSQL, readErr := os.ReadFile(path)
		require.NoError(t, readErr)
		_, execErr := pool.Exec(ctx, string(rawSQL))
		require.NoError(t, execErr, "migration %s failed", mig)
	}

	var activeStockID, inactiveStockID int64
	err = pool.QueryRow(ctx, `
		INSERT INTO stocks (instrument_key, symbol, company_name, exchange, lot_size, tick_size, is_active)
		VALUES ('NSE_EQ|INE002A01018', 'RELIANCE', 'Reliance Industries', 'NSE', 1, 0.05, TRUE)
		RETURNING id
	`).Scan(&activeStockID)
	require.NoError(t, err)

	err = pool.QueryRow(ctx, `
		INSERT INTO stocks (instrument_key, symbol, company_name, exchange, lot_size, tick_size, is_active)
		VALUES ('NSE_EQ|INE999Z99999', 'DELISTED', 'Delisted Corp', 'NSE', 1, 0.05, FALSE)
		RETURNING id
	`).Scan(&inactiveStockID)
	require.NoError(t, err)

	return pool, activeStockID, inactiveStockID, func() {
		_, _ = pool.Exec(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE", schema))
		pool.Close()
	}
}

func seedStrategyVersion(t *testing.T, pool *pgxpool.Pool, userID, name string) string {
	t.Helper()
	st := strategies.NewPostgresStore(pool)
	res, err := st.CreateStrategy(context.Background(), strategies.CreateStrategyInput{
		UserID:       userID,
		Name:         name,
		PythonCode:   "class S: pass",
		Parameters:   map[string]any{"p": 1},
		ASTHash:      "hash-" + name,
		RulesVersion: "1.0.0",
	})
	require.NoError(t, err)
	return res.VersionID
}

func TestStateMachine_All16Pairs(t *testing.T) {
	expected := map[[2]paperstore.Status]bool{
		{paperstore.StatusDraft, paperstore.StatusDraft}:   false,
		{paperstore.StatusDraft, paperstore.StatusActive}:  true,
		{paperstore.StatusDraft, paperstore.StatusPaused}:  false,
		{paperstore.StatusDraft, paperstore.StatusKilled}:  true,
		{paperstore.StatusActive, paperstore.StatusDraft}:  false,
		{paperstore.StatusActive, paperstore.StatusActive}: false,
		{paperstore.StatusActive, paperstore.StatusPaused}: true,
		{paperstore.StatusActive, paperstore.StatusKilled}: true,
		{paperstore.StatusPaused, paperstore.StatusDraft}:  false,
		{paperstore.StatusPaused, paperstore.StatusActive}: true,
		{paperstore.StatusPaused, paperstore.StatusPaused}: false,
		{paperstore.StatusPaused, paperstore.StatusKilled}: true,
		{paperstore.StatusKilled, paperstore.StatusDraft}:  false,
		{paperstore.StatusKilled, paperstore.StatusActive}: false,
		{paperstore.StatusKilled, paperstore.StatusPaused}: false,
		{paperstore.StatusKilled, paperstore.StatusKilled}: false,
	}

	require.Len(t, expected, 16)
	for _, from := range paperstore.AllStatuses {
		for _, to := range paperstore.AllStatuses {
			want := expected[[2]paperstore.Status{from, to}]
			require.Equal(t, want, paperstore.CanTransition(from, to), "transition %s -> %s", from, to)
		}
	}
}

func TestPostgresStore_LifecycleConcurrencyAndGuards(t *testing.T) {
	pool, stockID, inactiveStockID, cleanup := setupPaperPostgres(t)
	defer cleanup()

	bus := paper.NewInMemoryBus()
	ch, unsub := bus.Subscribe(32)
	defer unsub()

	store := paperstore.NewPostgresStore(pool, paperstore.WithEventBus(bus))
	ctx := context.Background()

	verID := seedStrategyVersion(t, pool, "user-1", "strat-1")

	// 1. Capital below minimum rejected
	_, err := store.CreateDeployment(ctx, paperstore.CreateDeploymentInput{
		UserID:            "user-1",
		StrategyVersionID: verID,
		StockID:           stockID,
		Timeframe:         "5m",
		InitialCapital:    5000,
		SizingMode:        sizing.ModePctEquity,
		SizingValue:       100,
	})
	require.ErrorIs(t, err, paperstore.ErrCapitalBelowMinimum)

	// 2. Inactive stock rejected
	_, err = store.CreateDeployment(ctx, paperstore.CreateDeploymentInput{
		UserID:            "user-1",
		StrategyVersionID: verID,
		StockID:           inactiveStockID,
		Timeframe:         "5m",
		InitialCapital:    100000,
		SizingMode:        sizing.ModePctEquity,
		SizingValue:       100,
	})
	require.ErrorIs(t, err, paperstore.ErrInactiveStock)

	// 3. Ownership check
	_, err = store.CreateDeployment(ctx, paperstore.CreateDeploymentInput{
		UserID:            "user-2",
		StrategyVersionID: verID,
		StockID:           stockID,
		Timeframe:         "5m",
		InitialCapital:    100000,
		SizingMode:        sizing.ModePctEquity,
		SizingValue:       100,
	})
	require.ErrorIs(t, err, paperstore.ErrForbidden)

	// 4. Valid creation -> DRAFT + wallet with cash=100000, equity=100000
	detail, err := store.CreateDeployment(ctx, paperstore.CreateDeploymentInput{
		UserID:            "user-1",
		StrategyVersionID: verID,
		StockID:           stockID,
		Timeframe:         "5m",
		InitialCapital:    100000,
		SizingMode:        sizing.ModePctEquity,
		SizingValue:       100,
		RiskConfig:        json.RawMessage(`{"daily_max_loss_pct":3}`),
	})
	require.NoError(t, err)
	require.Equal(t, paperstore.StatusDraft, detail.Status)
	require.Equal(t, 100000.0, detail.Wallet.Cash)
	require.Equal(t, 100000.0, detail.Wallet.Equity)

	// 5. Concurrent Activate: exactly one winner, one ErrIllegalTransition, and one DeploymentActivated event
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = store.Activate(ctx, detail.ID, "user-1")
		}(i)
	}
	wg.Wait()

	successCount := 0
	conflictCount := 0
	for _, e := range errs {
		if e == nil {
			successCount++
		} else if errors.Is(e, paperstore.ErrIllegalTransition) {
			conflictCount++
		} else {
			t.Fatalf("unexpected error: %v", e)
		}
	}
	require.Equal(t, 1, successCount)
	require.Equal(t, 1, conflictCount)

	ev := <-ch
	require.Equal(t, paper.EventDeploymentActivated, ev.EventType())
	actEv, ok := ev.(paper.DeploymentActivated)
	require.True(t, ok)
	require.Equal(t, detail.ID, actEv.DeploymentID)
	require.Equal(t, "RELIANCE", actEv.Symbol)
	require.Equal(t, "5m", actEv.Timeframe)
	require.Equal(t, verID, actEv.StrategyVersionID)

	// No extra event published
	select {
	case extra := <-ch:
		t.Fatalf("expected exactly one event, got %v", extra)
	default:
	}

	// 6. Second ACTIVE deployment for same (version, stock, tf) rejected
	dup, err := store.CreateDeployment(ctx, paperstore.CreateDeploymentInput{
		UserID:            "user-1",
		StrategyVersionID: verID,
		StockID:           stockID,
		Timeframe:         "5m",
		InitialCapital:    50000,
		SizingMode:        sizing.ModeFixedCapital,
		SizingValue:       25000,
	})
	require.NoError(t, err)
	_, err = store.Activate(ctx, dup.ID, "user-1")
	require.ErrorIs(t, err, paperstore.ErrDuplicateActiveDeployment)

	// 7. Pause -> Resume -> Kill -> illegal Killed -> Active
	paused, err := store.Pause(ctx, detail.ID, "user-1")
	require.NoError(t, err)
	require.Equal(t, paperstore.StatusPaused, paused.Status)
	require.Equal(t, paper.EventDeploymentPaused, (<-ch).EventType())

	resumed, err := store.Resume(ctx, detail.ID, "user-1")
	require.NoError(t, err)
	require.Equal(t, paperstore.StatusActive, resumed.Status)
	require.Equal(t, paper.EventDeploymentResumed, (<-ch).EventType())

	killed, err := store.Kill(ctx, detail.ID, "user-1", "manual stop")
	require.NoError(t, err)
	require.Equal(t, paperstore.StatusKilled, killed.Status)
	require.Equal(t, "manual stop", killed.KillReason)
	require.Equal(t, paper.EventDeploymentKilled, (<-ch).EventType())

	_, err = store.Activate(ctx, detail.ID, "user-1")
	require.ErrorIs(t, err, paperstore.ErrIllegalTransition)
	require.Contains(t, err.Error(), "KILLED")
	require.Contains(t, err.Error(), "ACTIVE")
}

func TestPostgresStore_ApplyFillIdempotency(t *testing.T) {
	pool, stockID, _, cleanup := setupPaperPostgres(t)
	defer cleanup()

	store := paperstore.NewPostgresStore(pool)
	ctx := context.Background()
	verID := seedStrategyVersion(t, pool, "user-1", "strat-fill")

	dep, err := store.CreateDeployment(ctx, paperstore.CreateDeploymentInput{
		UserID:            "user-1",
		StrategyVersionID: verID,
		StockID:           stockID,
		Timeframe:         "1m",
		InitialCapital:    100000,
		SizingMode:        sizing.ModeFixedQty,
		SizingValue:       10,
	})
	require.NoError(t, err)

	// First BUY fill
	w1, err := store.ApplyFill(ctx, dep.ID, paperstore.ApplyFillInput{
		FillID:  "fill-1",
		Side:    paperstore.FillSideBuy,
		Qty:     10,
		Price:   100,
		Charges: 10,
	})
	require.NoError(t, err)
	require.InDelta(t, 98990.0, w1.Cash, 1e-6)
	require.InDelta(t, 99990.0, w1.Equity, 1e-6)
	require.InDelta(t, -10.0, w1.RealizedPnl, 1e-6)

	// Duplicate fill_id: wallet must remain unchanged
	wDup, err := store.ApplyFill(ctx, dep.ID, paperstore.ApplyFillInput{
		FillID:  "fill-1",
		Side:    paperstore.FillSideBuy,
		Qty:     10,
		Price:   100,
		Charges: 10,
	})
	require.NoError(t, err)
	require.InDelta(t, 98990.0, wDup.Cash, 1e-6)
	require.InDelta(t, 99990.0, wDup.Equity, 1e-6)

	// Verify open position snapshot
	got, err := store.GetDeployment(ctx, dep.ID, "user-1")
	require.NoError(t, err)
	require.Len(t, got.Positions, 1)
	require.Equal(t, 10, got.Positions[0].Qty)
	require.InDelta(t, 100.0, got.Positions[0].AvgEntryPrice, 1e-6)

	// Closing SELL fill at 110 with charges 10 -> realized +80 total, cash 100080
	w2, err := store.ApplyFill(ctx, dep.ID, paperstore.ApplyFillInput{
		FillID:  "fill-2",
		Side:    paperstore.FillSideSell,
		Qty:     10,
		Price:   110,
		Charges: 10,
	})
	require.NoError(t, err)
	require.InDelta(t, 100080.0, w2.Cash, 1e-6)
	require.InDelta(t, 100080.0, w2.Equity, 1e-6)
	require.InDelta(t, 80.0, w2.RealizedPnl, 1e-6)

	gotAfter, err := store.GetDeployment(ctx, dep.ID, "user-1")
	require.NoError(t, err)
	require.Empty(t, gotAfter.Positions)
}

func TestPostgresStore_ApplyFillShortRoundTrip(t *testing.T) {
	pool, stockID, _, cleanup := setupPaperPostgres(t)
	defer cleanup()

	store := paperstore.NewPostgresStore(pool)
	ctx := context.Background()
	verID := seedStrategyVersion(t, pool, "user-1", "strat-short")

	dep, err := store.CreateDeployment(ctx, paperstore.CreateDeploymentInput{
		UserID:            "user-1",
		StrategyVersionID: verID,
		StockID:           stockID,
		Timeframe:         "1m",
		InitialCapital:    100000,
		SizingMode:        sizing.ModeFixedQty,
		SizingValue:       10,
		AllowShort:        true,
	})
	require.NoError(t, err)

	// Open short: sell 10 @ 100 with 10 charges.
	w1, err := store.ApplyFill(ctx, dep.ID, paperstore.ApplyFillInput{
		FillID:  "short-open",
		Side:    paperstore.FillSideSell,
		Qty:     10,
		Price:   100,
		Charges: 10,
	})
	require.NoError(t, err)
	require.InDelta(t, 100990.0, w1.Cash, 1e-6)
	require.InDelta(t, 99990.0, w1.Equity, 1e-6)
	require.InDelta(t, -10.0, w1.RealizedPnl, 1e-6)

	detail, err := store.GetDeployment(ctx, dep.ID, "user-1")
	require.NoError(t, err)
	require.Len(t, detail.Positions, 1)
	require.Equal(t, "SHORT", detail.Positions[0].Side)
	require.Equal(t, 10, detail.Positions[0].Qty)

	// Cover short at 90: gross +100, charges 20 total -> net +80.
	w2, err := store.ApplyFill(ctx, dep.ID, paperstore.ApplyFillInput{
		FillID:  "short-cover",
		Side:    paperstore.FillSideBuy,
		Qty:     10,
		Price:   90,
		Charges: 10,
	})
	require.NoError(t, err)
	require.InDelta(t, 100080.0, w2.Cash, 1e-6)
	require.InDelta(t, 100080.0, w2.Equity, 1e-6)
	require.InDelta(t, 80.0, w2.RealizedPnl, 1e-6)

	after, err := store.GetDeployment(ctx, dep.ID, "user-1")
	require.NoError(t, err)
	require.Empty(t, after.Positions)
}
