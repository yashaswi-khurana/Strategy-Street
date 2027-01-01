package main

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math"
	"math/rand"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/strategy-street/api/internal/paper/sizing"
	"github.com/strategy-street/api/internal/store/backtestresults"
	"github.com/strategy-street/api/internal/store/backtests"
	"github.com/strategy-street/api/internal/store/candles"
	paperstore "github.com/strategy-street/api/internal/store/paper"
	"github.com/strategy-street/api/internal/store/paperledger"
	"github.com/strategy-street/api/internal/store/strategies"
)

const (
	demoUserID = "dev-user"
	demoSeed   = int64(20261129)
)

// Keep in sync with engine/examples/vwap_crossover_intraday.py (checked by main_test.go).
//
//go:embed vwap_crossover_intraday.py
var vwapCrossoverIntradayCode string

// Keep in sync with engine/examples/bollinger_squeeze_intraday.py (checked by main_test.go).
//
//go:embed bollinger_squeeze_intraday.py
var bollingerSqueezeIntradayCode string

type stockRow struct {
	ID       int
	Symbol   string
	SectorID *int
}

type regimeParams struct {
	drift float64
	vol   float64
}

var regimes = []regimeParams{
	{drift: 0.00001, vol: 0.0008},  // quiet range
	{drift: 0.00004, vol: 0.0012},  // bull trend
	{drift: -0.00003, vol: 0.0018}, // volatile pullback
}

func main() {
	stocksFlag := flag.Int("stocks", 20, "Number of stocks to seed")
	daysFlag := flag.Int("days", 365, "Calendar days of history to seed (1 year)")
	endDateFlag := flag.String("end-date", "2025-11-28", "Fixed end date (YYYY-MM-DD IST) for deterministic output")
	dbURLFlag := flag.String("db", "", "Database URL (defaults to DATABASE_URL or localhost:5433)")
	strategiesOnlyFlag := flag.Bool("strategies-only", false, "Seed sample strategies only (skip candles, backtest and paper data)")
	flag.Parse()

	dbURL := *dbURLFlag
	if dbURL == "" {
		dbURL = os.Getenv("DATABASE_URL")
	}
	if dbURL == "" {
		dbURL = "postgres://postgres:postgres@localhost:5433/strategystreet?sslmode=disable"
	}

	endDate, err := time.ParseInLocation("2006-01-02", *endDateFlag, candles.LocationIST)
	if err != nil {
		log.Fatalf("invalid --end-date %q: %v", *endDateFlag, err)
	}
	startDate := endDate.AddDate(0, 0, -*daysFlag)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		log.Fatalf("connect db: %v", err)
	}
	defer pool.Close()

	if err := pool.Ping(ctx); err != nil {
		log.Fatalf("ping db: %v", err)
	}

	started := time.Now()

	if *strategiesOnlyFlag {
		ids := seedStrategies(ctx, strategies.NewPostgresStore(pool))
		fmt.Printf("==> seed-demo strategies=%d in %s\n", len(ids), time.Since(started).Round(time.Millisecond))
		return
	}

	// 1. Load exchange holidays and stocks
	holidays := loadHolidays(ctx, pool)
	stocks := loadStocks(ctx, pool, *stocksFlag)
	if len(stocks) == 0 {
		log.Fatalf("no active stocks found; run `make seed` first")
	}

	// 2. Seed 1m candles through production CopyBatch repository
	candleStore := candles.NewStore(pool)
	totalBars := 0
	for _, st := range stocks {
		bars := generateDeterministicBars(st.ID, startDate, endDate, holidays)
		if err := candleStore.CopyBatch(ctx, candles.Timeframe1m, bars); err != nil {
			log.Fatalf("CopyBatch stock %s (%d): %v", st.Symbol, st.ID, err)
		}
		totalBars += len(bars)
	}

	// Refresh continuous aggregates for the seeded window (bounded range avoids full-table scans)
	caggs := []string{
		"candles_3m", "candles_5m", "candles_10m", "candles_15m", "candles_30m",
		"candles_1h", "candles_3h", "candles_1d",
		"candles_15d", "candles_1mo", "candles_6mo", "candles_1y",
	}
	// Align refresh bounds to full year boundaries so coarse caggs (candles_1y) do not reject narrow windows.
	winFrom := time.Date(startDate.Year(), 1, 1, 0, 0, 0, 0, candles.LocationIST).UTC().Format(time.RFC3339)
	winTo := time.Date(endDate.Year()+1, 1, 1, 0, 0, 0, 0, candles.LocationIST).UTC().Format(time.RFC3339)
	for _, cagg := range caggs {
		if _, err := pool.Exec(ctx, fmt.Sprintf("CALL refresh_continuous_aggregate('%s', '%s', '%s');", cagg, winFrom, winTo)); err != nil {
			log.Fatalf("refresh %s: %v", cagg, err)
		}
	}

	// 3. Seed sample strategies via strategies.PostgresStore
	stratStore := strategies.NewPostgresStore(pool)
	versionIDs := seedStrategies(ctx, stratStore)

	// 4. Seed 1 completed backtest run via backtests + backtestresults stores
	btStore := backtests.NewPostgresStore(pool)
	resStore := backtestresults.NewPostgresStore(pool)
	runID, summary := seedBacktestRun(ctx, btStore, resStore, versionIDs[0], stocks, startDate, endDate)

	// 5. Seed 2 paper deployments with trade history via paper + paperledger stores
	pStore := paperstore.NewPostgresStore(pool)
	lStore := paperledger.NewPostgresStore(pool)
	depCount := seedPaperDeployments(ctx, pStore, lStore, versionIDs, stocks, endDate)

	fmt.Printf("==> seed-demo complete in %s\n", time.Since(started).Round(time.Millisecond))
	fmt.Printf("    stocks=%d total_1m_bars=%d strategies=%d backtest_run=%s avg_return_pct=%.2f median_sharpe=%.2f paper_deployments=%d\n",
		len(stocks), totalBars, len(versionIDs), runID, summary.AvgReturnPct, summary.MedianSharpe, depCount)
}

func generateDeterministicBars(stockID int, startDate, endDate time.Time, holidays map[string]bool) []candles.Candle {
	rng := rand.New(rand.NewSource(demoSeed + int64(stockID)*7919))
	price := 800.0 + float64((stockID%15)*175)
	bars := make([]candles.Candle, 0, 260*375)

	dayIdx := 0
	for d := startDate; !d.After(endDate); d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		if holidays[d.Format("2006-01-02")] {
			continue
		}
		reg := regimes[(dayIdx/20+stockID)%len(regimes)]
		dayIdx++

		for minute := 0; minute < 375; minute++ {
			barTimeUTC := time.Date(d.Year(), d.Month(), d.Day(), 9, 15+minute, 0, 0, candles.LocationIST).UTC()
			shock := (reg.drift + rng.NormFloat64()*reg.vol) * price
			openP := price
			closeP := math.Max(10.0, math.Round((openP+shock)*100)/100)
			wick := math.Abs(closeP-openP) + price*0.0004*rng.Float64()
			highP := math.Round((math.Max(openP, closeP)+wick*rng.Float64())*100) / 100
			lowP := math.Max(1.0, math.Round((math.Min(openP, closeP)-wick*rng.Float64())*100)/100)
			vol := int64(250 + rng.Intn(8000))
			oi := int64(40000 + rng.Intn(15000))

			bar, err := candles.NewCandleFromFloats(stockID, barTimeUTC, openP, highP, lowP, closeP, vol, oi)
			if err != nil {
				log.Fatalf("NewCandleFromFloats: %v", err)
			}
			bars = append(bars, bar)
			price = closeP
		}
	}
	return bars
}

func loadHolidays(ctx context.Context, pool *pgxpool.Pool) map[string]bool {
	out := make(map[string]bool)
	rows, err := pool.Query(ctx, "SELECT holiday_date FROM exchange_holidays;")
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var d time.Time
		if rows.Scan(&d) == nil {
			out[d.Format("2006-01-02")] = true
		}
	}
	return out
}

func loadStocks(ctx context.Context, pool *pgxpool.Pool, limit int) []stockRow {
	rows, err := pool.Query(ctx, "SELECT id, symbol, sector_id FROM stocks WHERE is_active = true ORDER BY id LIMIT $1;", limit)
	if err != nil {
		log.Fatalf("query stocks: %v", err)
	}
	defer rows.Close()
	var out []stockRow
	for rows.Next() {
		var s stockRow
		if err := rows.Scan(&s.ID, &s.Symbol, &s.SectorID); err != nil {
			log.Fatalf("scan stock: %v", err)
		}
		out = append(out, s)
	}
	return out
}

func hashCode(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

func seedStrategies(ctx context.Context, store *strategies.PostgresStore) []string {
	existing, err := store.ListStrategies(ctx, demoUserID)
	if err != nil {
		log.Fatalf("list strategies: %v", err)
	}
	byName := make(map[string]string, len(existing))
	for _, s := range existing {
		vers, err := store.ListVersions(ctx, demoUserID, s.ID)
		if err == nil && len(vers) > 0 {
			byName[s.Name] = vers[0].ID
		}
	}

	specs := []struct {
		name string
		desc string
		code string
		par  map[string]any
	}{
		{
			name: "Demo EMA Crossover",
			desc: "9/21 EMA trend-following crossover on 5m bars",
			code: "from __future__ import annotations\n\nimport pandas as pd\n\nfrom sdk.base_strategy import BaseStrategy, Signal\n\n\nclass EMACrossStrategy(BaseStrategy):\n    params = {\"ema_fast\": 9, \"ema_slow\": 21, \"rsi_period\": 14}\n    plot_overlays = [\"ema_fast\", \"ema_slow\"]\n    plot_subcharts = [\"rsi\"]\n\n    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:\n        fast = int(self.params[\"ema_fast\"])\n        slow = int(self.params[\"ema_slow\"])\n        rsi_period = int(self.params[\"rsi_period\"])\n        df[\"ema_fast\"] = df[\"close\"].ewm(span=fast, adjust=False).mean()\n        df[\"ema_slow\"] = df[\"close\"].ewm(span=slow, adjust=False).mean()\n        delta = df[\"close\"].diff()\n        gain = delta.clip(lower=0.0).ewm(alpha=1.0 / rsi_period, adjust=False).mean()\n        loss = (-delta.clip(upper=0.0)).ewm(alpha=1.0 / rsi_period, adjust=False).mean()\n        rs = gain / loss.replace(0.0, float(\"nan\"))\n        df[\"rsi\"] = (100.0 - (100.0 / (1.0 + rs))).fillna(50.0)\n        df[\"signal\"] = int(Signal.HOLD)\n        buy_cond = (df[\"ema_fast\"] > df[\"ema_slow\"]) & (df[\"ema_fast\"].shift(1) <= df[\"ema_slow\"].shift(1)) & (df[\"rsi\"] > 50.0)\n        sell_cond = (df[\"ema_fast\"] < df[\"ema_slow\"]) & (df[\"ema_fast\"].shift(1) >= df[\"ema_slow\"].shift(1))\n        df.loc[buy_cond, \"signal\"] = int(Signal.BUY)\n        df.loc[sell_cond, \"signal\"] = int(Signal.SELL)\n        return df\n",
			par:  map[string]any{"ema_fast": 9, "ema_slow": 21, "rsi_period": 14},
		},
		{
			name: "Demo RSI Mean Reversion",
			desc: "14-period RSI oversold/overbought mean reversion",
			code: "from __future__ import annotations\n\nimport pandas as pd\n\nfrom sdk.base_strategy import BaseStrategy, Signal\n\n\nclass RSIMeanReversionStrategy(BaseStrategy):\n    params = {\"rsi_period\": 14, \"oversold\": 30.0, \"overbought\": 70.0}\n    plot_overlays: list[str] = []\n    plot_subcharts = [\"rsi\"]\n\n    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:\n        period = int(self.params[\"rsi_period\"])\n        oversold = float(self.params[\"oversold\"])\n        overbought = float(self.params[\"overbought\"])\n        delta = df[\"close\"].diff()\n        gain = delta.clip(lower=0.0).ewm(alpha=1.0 / period, adjust=False).mean()\n        loss = (-delta.clip(upper=0.0)).ewm(alpha=1.0 / period, adjust=False).mean()\n        rs = gain / loss.replace(0.0, float(\"nan\"))\n        df[\"rsi\"] = (100.0 - (100.0 / (1.0 + rs))).fillna(50.0)\n        df[\"signal\"] = int(Signal.HOLD)\n        df.loc[df[\"rsi\"] < oversold, \"signal\"] = int(Signal.BUY)\n        df.loc[df[\"rsi\"] > overbought, \"signal\"] = int(Signal.SELL)\n        return df\n",
			par:  map[string]any{"rsi_period": 14, "oversold": 30.0, "overbought": 70.0},
		},
		{
			name: "Demo Buy and Hold",
			desc: "Baseline buy-and-hold benchmark strategy",
			code: "from __future__ import annotations\n\nimport pandas as pd\n\nfrom sdk.base_strategy import BaseStrategy, Signal\n\n\nclass BuyAndHoldStrategy(BaseStrategy):\n    params: dict[str, object] = {}\n    plot_overlays: list[str] = []\n    plot_subcharts: list[str] = []\n\n    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:\n        df[\"signal\"] = int(Signal.HOLD)\n        if not df.empty:\n            df.loc[df.index[0], \"signal\"] = int(Signal.BUY)\n        return df\n",
			par:  map[string]any{},
		},
		{
			name: "Demo VWAP Crossover Intraday",
			desc: "Intraday: buy when close is above session VWAP, sell when below",
			code: vwapCrossoverIntradayCode,
			par:  map[string]any{"product": "intraday"},
		},
		{
			name: "Bollinger Squeeze Intraday",
			desc: "Intraday: buy/sell on basis cross with band-width expansion from a squeeze; exit at band touch or basis",
			code: bollingerSqueezeIntradayCode,
			par: map[string]any{
				"bb_period":          20,
				"bb_std":             2.0,
				"squeeze_lookback":   60,
				"squeeze_percentile": 0.25,
				"warmup_bars":        80,
				"product":            "intraday",
			},
		},
	}

	versionIDs := make([]string, 0, len(specs))
	for _, sp := range specs {
		if vid, ok := byName[sp.name]; ok {
			versionIDs = append(versionIDs, vid)
			continue
		}
		out, err := store.CreateStrategy(ctx, strategies.CreateStrategyInput{
			UserID:          demoUserID,
			Name:            sp.name,
			Description:     sp.desc,
			PythonCode:      sp.code,
			Parameters:      sp.par,
			ASTHash:         hashCode(sp.code),
			RulesVersion:    "v1",
			DiagnosticsJSON: json.RawMessage(`[]`),
			StatsJSON:       json.RawMessage(`{}`),
		})
		if err != nil {
			log.Fatalf("create strategy %s: %v", sp.name, err)
		}
		versionIDs = append(versionIDs, out.VersionID)
	}
	return versionIDs
}

func seedBacktestRun(
	ctx context.Context,
	btStore *backtests.PostgresStore,
	resStore *backtestresults.PostgresStore,
	versionID string,
	stocks []stockRow,
	from, to time.Time,
) (string, *backtestresults.RunSummary) {
	existing, err := btStore.FindCompletedRun(ctx, versionID, "5m", from.UTC(), to.UTC())
	if err == nil && existing != nil {
		sum, err := resStore.GetSummary(ctx, existing.ID)
		if err == nil {
			return existing.ID, sum
		}
	}

	symbols := make([]string, 0, len(stocks))
	for _, s := range stocks {
		symbols = append(symbols, s.Symbol)
	}
	run, err := btStore.CreateRun(ctx, &backtests.Run{
		UserID:            demoUserID,
		StrategyVersionID: versionID,
		Timeframe:         "5m",
		From:              from.UTC(),
		To:                to.UTC(),
		UniverseFilter:    backtests.UniverseFilter{Symbols: symbols},
		TotalStocks:       len(stocks),
		Params:            map[string]any{"fast": 9, "slow": 21},
		RulesVersion:      "v1",
		CostConfigVersion: "v1",
	})
	if err != nil {
		log.Fatalf("create backtest run: %v", err)
	}
	_ = btStore.MarkRunning(ctx, run.ID, to.UTC())

	rng := rand.New(rand.NewSource(demoSeed + 999))
	for _, st := range stocks {
		retPct := math.Round((-5.0+rng.Float64()*30.0)*100) / 100
		sharpe := math.Round((0.2+rng.Float64()*2.1)*100) / 100
		winRate := math.Round((40.0+rng.Float64()*25.0)*100) / 100
		m := &backtestresults.StockMetric{
			BacktestRunID:     run.ID,
			StockID:           st.ID,
			Symbol:            st.Symbol,
			SectorID:          st.SectorID,
			Timeframe:         "5m",
			Params:            map[string]any{"fast": 9, "slow": 21},
			RulesVersion:      "v1",
			CostConfigVersion: "v1",
			TotalTrades:       20 + rng.Intn(40),
			WinRatePct:        winRate,
			NetPnL:            math.Round(retPct*1000*100) / 100,
			ReturnPct:         retPct,
			ProfitFactor:      math.Round((0.9+rng.Float64()*1.5)*100) / 100,
			SharpeRatio:       sharpe,
			SortinoRatio:      math.Round(sharpe*1.2*100) / 100,
			CalmarRatio:       math.Round(sharpe*0.8*100) / 100,
			MaxDrawdownPct:    math.Round((3.0+rng.Float64()*12.0)*100) / 100,
			Expectancy:        math.Round((retPct*15)*100) / 100,
			CAGR:              retPct,
			AvgHoldingPeriod:  float64(4 + rng.Intn(16)),
		}
		if err := resStore.UpsertStockMetric(ctx, m); err != nil {
			log.Fatalf("upsert metric %s: %v", st.Symbol, err)
		}
	}

	if _, err := resStore.FinaliseRun(ctx, run.ID); err != nil {
		log.Fatalf("finalise backtest run: %v", err)
	}
	if err := btStore.MarkTerminal(ctx, run.ID, backtests.StatusCompleted, len(stocks), 0, "", to.UTC()); err != nil {
		log.Fatalf("mark terminal: %v", err)
	}
	sum, err := resStore.GetSummary(ctx, run.ID)
	if err != nil {
		log.Fatalf("get summary: %v", err)
	}
	return run.ID, sum
}

func seedPaperDeployments(
	ctx context.Context,
	pStore *paperstore.PostgresStore,
	lStore *paperledger.PostgresStore,
	versionIDs []string,
	stocks []stockRow,
	endDate time.Time,
) int {
	existing, err := pStore.ListDeployments(ctx, paperstore.ListFilter{UserID: demoUserID})
	if err == nil && len(existing) >= 2 {
		return len(existing)
	}

	count := len(existing)
	for i := count; i < 2 && i < len(stocks) && i < len(versionIDs); i++ {
		st := stocks[i]
		det, err := pStore.CreateDeployment(ctx, paperstore.CreateDeploymentInput{
			UserID:            demoUserID,
			StrategyVersionID: versionIDs[i],
			StockID:           int64(st.ID),
			Timeframe:         "5m",
			InitialCapital:    100000,
			SizingMode:        sizing.ModeFixedQty,
			SizingValue:       10,
			MaxPositions:      1,
		})
		if err != nil {
			log.Fatalf("create paper deployment %d: %v", i, err)
		}
		if _, err := pStore.Activate(ctx, det.ID, demoUserID); err != nil {
			log.Fatalf("activate paper deployment %d: %v", i, err)
		}

		// Seed deterministic entry + exit fill
		entryTime := time.Date(endDate.Year(), endDate.Month(), endDate.Day(), 10, 0, 0, 0, candles.LocationIST).UTC()
		exitTime := entryTime.Add(30 * time.Minute)
		entryPrice := 1500.0 + float64(i*250)
		exitPrice := entryPrice + 25.0

		_, _ = pStore.ApplyFill(ctx, det.ID, paperstore.ApplyFillInput{
			FillID:  fmt.Sprintf("demo-fill-buy-%d", i),
			Side:    paperstore.FillSideBuy,
			Qty:     10,
			Price:   entryPrice,
			Charges: 6.25,
		})
		_, _ = pStore.ApplyFill(ctx, det.ID, paperstore.ApplyFillInput{
			FillID:  fmt.Sprintf("demo-fill-sell-%d", i),
			Side:    paperstore.FillSideSell,
			Qty:     10,
			Price:   exitPrice,
			Charges: 6.25,
		})
		_, _ = lStore.InsertTrade(ctx, paperledger.Trade{
			DeploymentID:    det.ID,
			Side:            "LONG",
			Qty:             10,
			EntryPrice:      entryPrice,
			ExitPrice:       exitPrice,
			GrossPnl:        250.0,
			ChargesAndTaxes: 12.5,
			NetPnl:          237.5,
			IsWin:           true,
			EntryTime:       entryTime,
			ExitTime:        exitTime,
		})
		count++
	}
	return count
}
