package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/marketdata/agg"
	"github.com/strategy-street/api/internal/paper"
	"github.com/strategy-street/api/internal/paper/engine"
	"github.com/strategy-street/api/internal/paper/sizing"
	"github.com/strategy-street/api/internal/risk"
	"github.com/strategy-street/api/internal/store/candles"
	paperstore "github.com/strategy-street/api/internal/store/paper"
	"github.com/strategy-street/api/internal/store/paperledger"
	"github.com/strategy-street/api/internal/store/strategies"
)

func setupRiskE2EPostgres(t *testing.T) (*pgxpool.Pool, int64, func()) {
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

	schema := fmt.Sprintf("test_ss027_%d", time.Now().UnixNano())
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
		"0015_risk_events.up.sql",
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

	return pool, stockID, func() {
		_, _ = pool.Exec(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE", schema))
		pool.Close()
	}
}

func TestEngine_SS027_DailyMaxLossKillSwitchE2E(t *testing.T) {
	pool, stockID, cleanup := setupRiskE2EPostgres(t)
	defer cleanup()

	ctx := context.Background()
	ps := paperstore.NewPostgresStore(pool)
	ls := paperledger.NewPostgresStore(pool)
	rs := risk.NewPostgresEventStore(pool)
	bus := paper.NewInMemoryBus()
	ch, unsub := bus.Subscribe(32)
	defer unsub()

	st := strategies.NewPostgresStore(pool)
	sRes, err := st.CreateStrategy(ctx, strategies.CreateStrategyInput{
		UserID:       "user-1",
		Name:         "losing-strat",
		PythonCode:   "class S: pass",
		ASTHash:      "hash-loss",
		RulesVersion: "1.0.0",
	})
	require.NoError(t, err)

	dep, err := ps.CreateDeployment(ctx, paperstore.CreateDeploymentInput{
		UserID:            "user-1",
		StrategyVersionID: sRes.VersionID,
		StockID:           stockID,
		Timeframe:         "1m",
		InitialCapital:    100000,
		SizingMode:        sizing.ModeFixedQty,
		SizingValue:       500, // 500 shares @ 100 = 50,000 position
		RiskConfig:        json.RawMessage(`{"max_daily_loss_pct":3,"max_position_value_pct":100,"max_open_positions":5}`),
	})
	require.NoError(t, err)
	_, err = ps.Activate(ctx, dep.ID, "user-1")
	require.NoError(t, err)

	// Bar 1: BUY 500 @ 100. Bar 2: price drops to 92 (-4,000 unrealized = -4% < -3% limit) -> Kill switch!
	eval := evalFunc(func(_ context.Context, req engine.EvaluateRequest) (engine.Decision, error) {
		if len(req.Bars) == 1 {
			return engine.Decision{Signal: 1}, nil
		}
		return engine.Decision{Signal: 0}, nil
	})

	eng := engine.NewPaperEngine(engine.Config{
		Ledger:     ls,
		PaperStore: ps,
		RiskStore:  rs,
		Evaluator:  eval,
		Bus:        bus,
		WarmupBars: 0,
	})
	require.NoError(t, eng.OnDeploy(ctx, paper.DeploymentActivated{DeploymentID: dep.ID, UserID: "user-1"}))
	defer eng.StopAll()

	base := time.Date(2026, 11, 2, 9, 15, 0, 0, time.UTC)
	bar1 := agg.BarClosed{StockID: int32(stockID), TF: candles.Timeframe1m, Candle: makeCandle(int(stockID), base, 100, 101, 99, 100, 100000)}
	bar2 := agg.BarClosed{StockID: int32(stockID), TF: candles.Timeframe1m, Candle: makeCandle(int(stockID), base.Add(time.Minute), 99, 99, 91, 92, 100000)}

	require.NoError(t, eng.OnBarClosed(ctx, bar1))
	ev1 := <-ch
	require.Equal(t, engine.EventTradeExecuted, ev1.EventType())

	require.NoError(t, eng.OnBarClosed(ctx, bar2))
	// Flattened trade + RiskBreach event
	var gotFlatten, gotBreach bool
	for !(gotFlatten && gotBreach) {
		ev := <-ch
		if ev.EventType() == engine.EventTradeExecuted {
			te := ev.(engine.TradeExecuted)
			require.Equal(t, "SELL", te.Side)
			require.Greater(t, te.Charges, 0.0) // AC2: kill-switch flattening charges costs!
			gotFlatten = true
		}
		if ev.EventType() == risk.EventRiskBreach {
			rb := ev.(risk.RiskBreach)
			require.Equal(t, "daily_max_loss", rb.Rule)
			gotBreach = true
		}
	}

	// Deployment transitioned ACTIVE -> PAUSED with kill_reason = DAILY_MAX_LOSS
	gotDep, err := ps.GetDeployment(ctx, dep.ID, "user-1")
	require.NoError(t, err)
	require.Equal(t, paperstore.StatusPaused, gotDep.Status)
	require.Equal(t, "DAILY_MAX_LOSS", gotDep.KillReason)
	require.Empty(t, gotDep.Positions)

	// risk_events row recorded
	eventsToday, err := rs.ListRiskEventsForDay(ctx, dep.ID, base)
	require.NoError(t, err)
	require.NotEmpty(t, eventsToday)
	require.Equal(t, "daily_max_loss", eventsToday[0].Rule)
	require.Equal(t, risk.ActionKillSwitch, eventsToday[0].Action)
}
