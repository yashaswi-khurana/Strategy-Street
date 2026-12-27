package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/marketdata/agg"
	"github.com/strategy-street/api/internal/paper"
	"github.com/strategy-street/api/internal/paper/costs"
	"github.com/strategy-street/api/internal/paper/engine"
	"github.com/strategy-street/api/internal/paper/sizing"
	"github.com/strategy-street/api/internal/store/candles"
	paperstore "github.com/strategy-street/api/internal/store/paper"
	"github.com/strategy-street/api/internal/store/paperledger"
	"github.com/strategy-street/api/internal/store/strategies"
)

func setupEnginePostgres(t *testing.T) (*pgxpool.Pool, int64, func()) {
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

	schema := fmt.Sprintf("test_ss026_%d", time.Now().UnixNano())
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

func seedActiveDeployment(t *testing.T, pool *pgxpool.Pool, ps *paperstore.PostgresStore, stockID int64, name string, mode sizing.Mode, val float64) string {
	t.Helper()
	ctx := context.Background()
	st := strategies.NewPostgresStore(pool)
	sRes, err := st.CreateStrategy(ctx, strategies.CreateStrategyInput{
		UserID:       "user-1",
		Name:         name,
		PythonCode:   "class S: pass",
		Parameters:   map[string]any{},
		ASTHash:      "hash-" + name,
		RulesVersion: "1.0.0",
	})
	require.NoError(t, err)

	dep, err := ps.CreateDeployment(ctx, paperstore.CreateDeploymentInput{
		UserID:            "user-1",
		StrategyVersionID: sRes.VersionID,
		StockID:           stockID,
		Timeframe:         "1m",
		InitialCapital:    100000,
		SizingMode:        mode,
		SizingValue:       val,
		SlippageConfig:    json.RawMessage(`{"mode":"bps","bps":5}`),
	})
	require.NoError(t, err)
	_, err = ps.Activate(ctx, dep.ID, "user-1")
	require.NoError(t, err)
	return dep.ID
}

func num(v float64) (n pgtype.Numeric) {
	n, _ = candles.Float64ToNumeric(v)
	return n
}

func makeCandle(stockID int, bt time.Time, o, h, l, c float64, vol int64) candles.Candle {
	return candles.Candle{
		StockID:    stockID,
		BucketTime: bt,
		Open:       num(o),
		High:       num(h),
		Low:        num(l),
		Close:      num(c),
		Volume:     vol,
	}
}

func makeBarsFixture(stockID int64, n int) []agg.BarClosed {
	base := time.Date(2026, 11, 2, 9, 15, 0, 0, time.UTC)
	bars := make([]agg.BarClosed, n)
	for i := 0; i < n; i++ {
		price := 100.0 + float64(i%10)
		bars[i] = agg.BarClosed{
			StockID: int32(stockID),
			TF:      candles.Timeframe1m,
			Candle:  makeCandle(int(stockID), base.Add(time.Duration(i)*time.Minute), price, price+2, price-1, price+1, 10000),
		}
	}
	return bars
}

type deterministicEval struct{}

func (deterministicEval) EvaluateBar(_ context.Context, req engine.EvaluateRequest) (engine.Decision, error) {
	idx := len(req.Bars)
	switch {
	case idx%10 == 2:
		return engine.Decision{Signal: 1}, nil
	case idx%10 == 7:
		return engine.Decision{Signal: -1}, nil
	default:
		return engine.Decision{Signal: 0}, nil
	}
}

func TestEngine_AC1_Determinism100Bars(t *testing.T) {
	pool, stockID, cleanup := setupEnginePostgres(t)
	defer cleanup()

	ctx := context.Background()
	ps := paperstore.NewPostgresStore(pool)
	ls := paperledger.NewPostgresStore(pool)
	bars := makeBarsFixture(stockID, 100)

	dep1 := seedActiveDeployment(t, pool, ps, stockID, "det-1", sizing.ModeFixedCapital, 25000)
	// Deactivate dep1 before activating dep2 on the same (version, stock, tf) — different strategy_version_id so both active is fine!
	dep2 := seedActiveDeployment(t, pool, ps, stockID, "det-2", sizing.ModeFixedCapital, 25000)

	eng1 := engine.NewPaperEngine(engine.Config{
		Ledger:     ls,
		PaperStore: ps,
		Evaluator:  deterministicEval{},
		WarmupBars: 0,
	})
	diff1, err := eng1.Replay(ctx, dep1, bars)
	require.NoError(t, err)
	require.Greater(t, diff1.TradeCount, 0)

	eng2 := engine.NewPaperEngine(engine.Config{
		Ledger:     ls,
		PaperStore: ps,
		Evaluator:  deterministicEval{},
		WarmupBars: 0,
	})
	diff2, err := eng2.Replay(ctx, dep2, bars)
	require.NoError(t, err)

	require.Equal(t, diff1.TradeCount, diff2.TradeCount)
	require.InDelta(t, diff1.FinalEquity, diff2.FinalEquity, 1e-6)
	require.Equal(t, diff1.LedgerHash, diff2.LedgerHash)
	for i := range diff1.Trades {
		require.Equal(t, diff1.Trades[i].EntryTime, diff2.Trades[i].EntryTime)
		require.Equal(t, diff1.Trades[i].ExitTime, diff2.Trades[i].ExitTime)
		require.Equal(t, diff1.Trades[i].Qty, diff2.Trades[i].Qty)
		require.InDelta(t, diff1.Trades[i].NetPnl, diff2.Trades[i].NetPnl, 1e-6)
	}
}

func TestEngine_AC2_DuplicateBarClosedIdempotency(t *testing.T) {
	pool, stockID, cleanup := setupEnginePostgres(t)
	defer cleanup()

	ctx := context.Background()
	ps := paperstore.NewPostgresStore(pool)
	ls := paperledger.NewPostgresStore(pool)
	depID := seedActiveDeployment(t, pool, ps, stockID, "dup-bar", sizing.ModeFixedQty, 10)

	var evalCalls atomic.Int32
	eval := evalFunc(func(_ context.Context, _ engine.EvaluateRequest) (engine.Decision, error) {
		evalCalls.Add(1)
		return engine.Decision{Signal: 1}, nil
	})

	eng := engine.NewPaperEngine(engine.Config{
		Ledger:     ls,
		PaperStore: ps,
		Evaluator:  eval,
		WarmupBars: 0,
	})

	bars := makeBarsFixture(stockID, 1)
	require.NoError(t, eng.OnDeploy(ctx, paper.DeploymentActivated{DeploymentID: depID, UserID: "user-1"}))
	defer eng.StopAll()

	// Deliver exact same BarClosed twice.
	require.NoError(t, eng.OnBarClosed(ctx, bars[0]))
	require.NoError(t, eng.OnBarClosed(ctx, bars[0]))

	require.Eventually(t, func() bool {
		evs, err := ls.ListLedgerEvents(ctx, depID)
		return err == nil && len(evs) == 1
	}, 3*time.Second, 20*time.Millisecond)

	// Give worker a moment to process any duplicate if it hadn't deduped.
	time.Sleep(50 * time.Millisecond)
	require.Equal(t, int32(1), evalCalls.Load())
	evs, err := ls.ListLedgerEvents(ctx, depID)
	require.NoError(t, err)
	require.Len(t, evs, 1)
}

func TestEngine_AC3_WarmupEnforced(t *testing.T) {
	pool, stockID, cleanup := setupEnginePostgres(t)
	defer cleanup()

	ctx := context.Background()
	ps := paperstore.NewPostgresStore(pool)
	ls := paperledger.NewPostgresStore(pool)
	bus := paper.NewInMemoryBus()
	ch, unsub := bus.Subscribe(32)
	defer unsub()

	depID := seedActiveDeployment(t, pool, ps, stockID, "warmup-test", sizing.ModeFixedQty, 10)

	eng := engine.NewPaperEngine(engine.Config{
		Ledger:     ls,
		PaperStore: ps,
		Evaluator: evalFunc(func(_ context.Context, _ engine.EvaluateRequest) (engine.Decision, error) {
			return engine.Decision{Signal: 1}, nil
		}),
		Bus:        bus,
		WarmupBars: 3,
	})
	require.NoError(t, eng.OnDeploy(ctx, paper.DeploymentActivated{DeploymentID: depID, UserID: "user-1"}))
	defer eng.StopAll()

	bars := makeBarsFixture(stockID, 3)
	// First 2 bars < WarmupBars(3) -> BarSkipped{warmup_incomplete}
	require.NoError(t, eng.OnBarClosed(ctx, bars[0]))
	require.NoError(t, eng.OnBarClosed(ctx, bars[1]))

	ev1 := <-ch
	require.Equal(t, engine.EventBarSkipped, ev1.EventType())
	require.Equal(t, "warmup_incomplete", ev1.(engine.BarSkipped).Reason)

	ev2 := <-ch
	require.Equal(t, engine.EventBarSkipped, ev2.EventType())

	// 3rd bar completes warmup and executes BUY
	require.NoError(t, eng.OnBarClosed(ctx, bars[2]))
	ev3 := <-ch
	require.Equal(t, engine.EventTradeExecuted, ev3.EventType())
}

func TestEngine_AC4_ParticipationCapAndCharges(t *testing.T) {
	bar := makeCandle(1, time.Time{}, 100, 101, 99, 100, 200)
	tick := decimal.RequireFromString("0.05")
	cap10 := decimal.RequireFromString("0.10")
	slip := costs.PercentSlippage{Rate: decimal.RequireFromString("0.0005")}

	out, err := engine.ExecuteMarketOrder(costs.SideBuy, 100, bar, tick, slip, cap10, costs.SegmentIntraday)
	require.NoError(t, err)
	require.True(t, out.Filled)
	require.LessOrEqual(t, out.FilledQty, 20)
	require.Equal(t, 20, out.FilledQty)

	expectedTurnover := out.FillPrice.Mul(decimal.NewFromInt(20))
	expectedCh, err := costs.ChargesFor(costs.SideBuy, costs.SegmentIntraday, expectedTurnover, nil)
	require.NoError(t, err)
	require.True(t, out.Charges.Equal(expectedCh.Total()))
}

func TestEngine_AC5_AC6_LimitAndStopLossRules(t *testing.T) {
	tick := decimal.RequireFromString("0.05")
	cap10 := decimal.RequireFromString("0.10")
	slip := costs.PercentSlippage{Rate: decimal.RequireFromString("0.0005")}

	limitPrice := 100.0
	limitOrd := paperledger.Order{
		ID:         "ord-limit",
		Side:       "BUY",
		OrderType:  paperledger.OrderTypeLimit,
		TIF:        paperledger.TIFDay,
		Qty:        10,
		LimitPrice: &limitPrice,
		Status:     paperledger.OrderStatusPending,
	}

	// Bar that never traded through 100 (low = 101) -> must NOT fill
	outNo, err := engine.EvaluateRestingOrder(limitOrd, makeCandle(1, time.Time{}, 102, 105, 101, 103, 1000), tick, slip, cap10, costs.SegmentIntraday)
	require.NoError(t, err)
	require.False(t, outNo.Filled)

	// Bar with low <= 100 -> fills at 100 + slippage (100.05)
	outYes, err := engine.EvaluateRestingOrder(limitOrd, makeCandle(1, time.Time{}, 101, 102, 99, 100, 1000), tick, slip, cap10, costs.SegmentIntraday)
	require.NoError(t, err)
	require.True(t, outYes.Filled)
	require.True(t, outYes.FillPrice.Equal(decimal.RequireFromString("100.05")), "got %s", outYes.FillPrice)

	// AC6: SL SELL at 95 on bar with low 92
	trig := 95.0
	slOrd := paperledger.Order{
		ID:           "ord-sl",
		Side:         "SELL",
		OrderType:    paperledger.OrderTypeSLM,
		TIF:          paperledger.TIFDay,
		Qty:          10,
		TriggerPrice: &trig,
		Status:       paperledger.OrderStatusPending,
	}
	// Intraday cross: Open 97, Low 92 -> triggers on this bar
	outTrig, err := engine.EvaluateRestingOrder(slOrd, makeCandle(1, time.Time{}, 97, 98, 92, 93, 1000), tick, slip, cap10, costs.SegmentIntraday)
	require.NoError(t, err)
	require.True(t, outTrig.Triggered)
	require.False(t, outTrig.Filled)

	// Next bar opens at 91 -> fills at worse-of(95, 91) = 91 - slippage = 90.95 (never 95.00!)
	slOrd.Status = paperledger.OrderStatusTriggered
	outSLFill, err := engine.EvaluateRestingOrder(slOrd, makeCandle(1, time.Time{}, 91, 93, 90, 92, 1000), tick, slip, cap10, costs.SegmentIntraday)
	require.NoError(t, err)
	require.True(t, outSLFill.Filled)
	require.False(t, outSLFill.FillPrice.Equal(decimal.RequireFromString("95.00")))
	require.True(t, outSLFill.FillPrice.Equal(decimal.RequireFromString("90.95")), "got %s", outSLFill.FillPrice)
}

func TestEngine_AC7_EvaluatorTimeoutNonBlocking(t *testing.T) {
	ctx := context.Background()
	bus := paper.NewInMemoryBus()
	ch, unsub := bus.Subscribe(16)
	defer unsub()

	var callNum atomic.Int32
	eval := evalFunc(func(callCtx context.Context, _ engine.EvaluateRequest) (engine.Decision, error) {
		n := callNum.Add(1)
		if n == 1 {
			select {
			case <-time.After(3 * time.Second):
				return engine.Decision{Signal: 0}, nil
			case <-callCtx.Done():
				return engine.Decision{}, callCtx.Err()
			}
		}
		return engine.Decision{Signal: 1}, nil
	})

	eng := engine.NewPaperEngine(engine.Config{
		Evaluator:   eval,
		Bus:         bus,
		WarmupBars:  0,
		EvalTimeout: 100 * time.Millisecond,
	})
	require.NoError(t, eng.StartWorker(ctx, paperledger.ActiveDeploymentRuntime{
		Deployment: paperstore.Deployment{
			ID:             "dep-timeout",
			StockID:        1,
			Symbol:         "RELIANCE",
			Timeframe:      "1m",
			InitialCapital: 100000,
			CurrentEquity:  100000,
			SizingMode:     sizing.ModeFixedQty,
			SizingValue:    10,
			Status:         paperstore.StatusActive,
		},
		LotSize:  1,
		TickSize: 0.05,
	}))
	defer eng.StopAll()

	bars := makeBarsFixture(1, 2)
	require.NoError(t, eng.OnBarClosed(ctx, bars[0]))

	ev1 := <-ch
	require.Equal(t, engine.EventEvaluationTimeout, ev1.EventType())

	start := time.Now()
	require.NoError(t, eng.OnBarClosed(ctx, bars[1]))
	ev2 := <-ch
	elapsed := time.Since(start)
	require.Equal(t, engine.EventTradeExecuted, ev2.EventType())
	require.Less(t, elapsed, 100*time.Millisecond)
}

func TestEngine_AC8_RestartMidSessionParity(t *testing.T) {
	pool, stockID, cleanup := setupEnginePostgres(t)
	defer cleanup()

	ctx := context.Background()
	ps := paperstore.NewPostgresStore(pool)
	ls := paperledger.NewPostgresStore(pool)
	bars := makeBarsFixture(stockID, 40)

	// Continuous baseline run
	depBase := seedActiveDeployment(t, pool, ps, stockID, "restart-base", sizing.ModeFixedCapital, 25000)
	engBase := engine.NewPaperEngine(engine.Config{
		Ledger:     ls,
		PaperStore: ps,
		Evaluator:  deterministicEval{},
		WarmupBars: 0,
	})
	diffBase, err := engBase.Replay(ctx, depBase, bars)
	require.NoError(t, err)

	// Split run: process bars[0:20], stop engine, Recover into a fresh engine, process bars[20:40]
	depSplit := seedActiveDeployment(t, pool, ps, stockID, "restart-split", sizing.ModeFixedCapital, 25000)
	eng1 := engine.NewPaperEngine(engine.Config{
		Ledger:     ls,
		PaperStore: ps,
		Evaluator:  deterministicEval{},
		WarmupBars: 0,
	})
	require.NoError(t, eng1.OnDeploy(ctx, paper.DeploymentActivated{DeploymentID: depSplit, UserID: "user-1"}))
	for _, b := range bars[:20] {
		require.NoError(t, eng1.OnBarClosed(ctx, b))
	}
	require.Eventually(t, func() bool {
		evs, e := ls.ListLedgerEvents(ctx, depSplit)
		return e == nil && len(evs) == 4 // bars 2, 7, 12, 17 produce 4 fills in bars[:20]
	}, 15*time.Second, 50*time.Millisecond)
	eng1.StopAll()

	// Fresh engine recovers ACTIVE deployment + open position + persisted warmup history and processes remaining bars.
	memCandles := candles.NewMemoryStore()
	preBars := make([]candles.Candle, 20)
	for i := range bars[:20] {
		preBars[i] = bars[i].Candle
	}
	require.NoError(t, memCandles.UpsertBatch(ctx, candles.Timeframe1m, preBars))

	eng2 := engine.NewPaperEngine(engine.Config{
		Ledger:     ls,
		PaperStore: ps,
		Candles:    memCandles,
		Evaluator:  deterministicEval{},
		WarmupBars: 20,
	})
	require.NoError(t, eng2.Recover(ctx))
	defer eng2.StopAll()
	for _, b := range bars[20:] {
		require.NoError(t, eng2.OnBarClosed(ctx, b))
	}

	require.Eventually(t, func() bool {
		tr, e := ls.ListTrades(ctx, depSplit)
		return e == nil && len(tr) == diffBase.TradeCount
	}, 15*time.Second, 50*time.Millisecond)

	tradesSplit, err := ls.ListTrades(ctx, depSplit)
	require.NoError(t, err)
	require.Len(t, tradesSplit, diffBase.TradeCount)
	for i := range diffBase.Trades {
		require.Equal(t, diffBase.Trades[i].EntryTime, tradesSplit[i].EntryTime)
		require.Equal(t, diffBase.Trades[i].ExitTime, tradesSplit[i].ExitTime)
		require.InDelta(t, diffBase.Trades[i].NetPnl, tradesSplit[i].NetPnl, 1e-6)
	}
}

type evalFunc func(ctx context.Context, req engine.EvaluateRequest) (engine.Decision, error)

func (f evalFunc) EvaluateBar(ctx context.Context, req engine.EvaluateRequest) (engine.Decision, error) {
	return f(ctx, req)
}

func TestEngine_ShortWithATRRiskRewardBracket(t *testing.T) {
	pool, stockID, cleanup := setupEnginePostgres(t)
	defer cleanup()

	ctx := context.Background()
	ps := paperstore.NewPostgresStore(pool)
	ls := paperledger.NewPostgresStore(pool)
	bus := paper.NewInMemoryBus()
	ch, unsub := bus.Subscribe(32)
	defer unsub()

	st := strategies.NewPostgresStore(pool)
	sRes, err := st.CreateStrategy(ctx, strategies.CreateStrategyInput{
		UserID:       "user-1",
		Name:         "short-rrr",
		PythonCode:   "class S: pass",
		Parameters:   map[string]any{},
		ASTHash:      "hash-short-rrr",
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
		SizingValue:       10,
		AllowShort:        true,
		RiskConfig:        json.RawMessage(`{"risk_reward":"0.5:3"}`),
	})
	require.NoError(t, err)
	_, err = ps.Activate(ctx, dep.ID, "user-1")
	require.NoError(t, err)

	eng := engine.NewPaperEngine(engine.Config{
		Ledger:     ls,
		PaperStore: ps,
		Evaluator: evalFunc(func(_ context.Context, req engine.EvaluateRequest) (engine.Decision, error) {
			if len(req.Bars) == 14 {
				return engine.Decision{Signal: -1}, nil // SELL before any BUY -> short
			}
			return engine.Decision{Signal: 0}, nil
		}),
		Bus:        bus,
		WarmupBars: 14,
	})
	require.NoError(t, eng.OnDeploy(ctx, paper.DeploymentActivated{DeploymentID: dep.ID, UserID: "user-1"}))
	defer eng.StopAll()

	base := time.Date(2026, 11, 2, 9, 15, 0, 0, time.UTC)
	for i := 0; i < 14; i++ {
		bar := agg.BarClosed{
			StockID: int32(stockID),
			TF:      candles.Timeframe1m,
			Candle:  makeCandle(int(stockID), base.Add(time.Duration(i)*time.Minute), 100, 101, 99, 100, 100000),
		}
		require.NoError(t, eng.OnBarClosed(ctx, bar))
	}
	// Drain warmup skips until the short entry fill.
	for {
		ev := <-ch
		if te, ok := ev.(engine.TradeExecuted); ok {
			require.Equal(t, "SELL", te.Side)
			break
		}
	}

	// ATR=2, entry ~99.95, risk=0.5 ATR (~1%) -> stop ~100.95, target ~93.95; low 93 hits target.
	require.NoError(t, eng.OnBarClosed(ctx, agg.BarClosed{
		StockID: int32(stockID),
		TF:      candles.Timeframe1m,
		Candle:  makeCandle(int(stockID), base.Add(14*time.Minute), 100, 100.6, 93, 94, 100000),
	}))
	var cover engine.TradeExecuted
	for {
		ev := <-ch
		if te, ok := ev.(engine.TradeExecuted); ok {
			cover = te
			break
		}
	}
	require.Equal(t, "BUY", cover.Side)

	trades, err := ls.ListTrades(ctx, dep.ID)
	require.NoError(t, err)
	require.Len(t, trades, 1)
	require.Equal(t, "SELL", trades[0].Side)
	require.Greater(t, trades[0].NetPnl, 0.0)

	detail, err := ps.GetDeployment(ctx, dep.ID, "user-1")
	require.NoError(t, err)
	require.Empty(t, detail.Positions)
}
