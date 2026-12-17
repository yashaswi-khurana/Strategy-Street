package provider

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/shopspring/decimal"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/strategy-street/api/internal/metrics"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/store/corporate"
)

func TestRollupAndAdjustmentParity(t *testing.T) {
	pool, cleanup := setupParityDB(t)
	defer cleanup()

	ctx := context.Background()
	reg := metrics.NewRegistry()
	onMismatch := func() { reg.CandlesRollupMismatchTotal.Inc() }

	t.Run("Rollup1m matches every 1m-derived CAGG", func(t *testing.T) {
		stockID := insertParityStock(t, ctx, pool, "ROLLUP")
		start := time.Date(2024, time.June, 3, 9, 15, 0, 0, candles.LocationIST)
		raw := generateParityMonth(t, stockID, start, 20)
		insertParityBars(t, ctx, pool, raw)

		from := raw[0].BucketTime
		to := raw[len(raw)-1].BucketTime.Add(time.Minute)
		refreshParityCAGGs(t, ctx, pool, from, to)

		store := candles.NewStore(pool)
		for _, tf := range []candles.Timeframe{
			candles.Timeframe3m,
			candles.Timeframe5m,
			candles.Timeframe10m,
			candles.Timeframe15m,
			candles.Timeframe30m,
			candles.Timeframe1h,
			candles.Timeframe3h,
			candles.Timeframe1d,
		} {
			got, err := Rollup1m(raw, tf)
			if err != nil {
				t.Fatalf("Rollup1m(%s): %v", tf, err)
			}
			want, err := store.Range(ctx, stockID, tf, from, to)
			if err != nil {
				t.Fatalf("query %s: %v", tf, err)
			}
			if issues := compareParityCandles(got, want, onMismatch); len(issues) > 0 {
				t.Errorf("%s mismatch:\n%s", tf, strings.Join(issues, "\n"))
			}
			t.Logf("%s: %d Go bars vs %d DB bars", tf, len(got), len(want))
		}
	})

	t.Run("AdjustBars matches adjusted_candles for split, bonus, and dividend", func(t *testing.T) {
		fixtures := []struct {
			name       string
			exDate     time.Time
			actionType corporate.ActionType
			ratioFrom  *float64
			ratioTo    *float64
			dividend   *float64
			bars       []fixtureBar
		}{
			{
				name:       "split 1:5",
				exDate:     parityDate(2024, time.June, 14),
				actionType: corporate.ActionSplit,
				ratioFrom:  parityFloat(1),
				ratioTo:    parityFloat(5),
				bars: []fixtureBar{
					{at: parityIST(2024, time.June, 13), close: 2500},
					{at: parityIST(2024, time.June, 14), close: 500},
					{at: parityIST(2024, time.June, 17), close: 505},
				},
			},
			{
				name:       "bonus 1:1",
				exDate:     parityDate(2024, time.July, 15),
				actionType: corporate.ActionBonus,
				ratioFrom:  parityFloat(1),
				ratioTo:    parityFloat(1),
				bars: []fixtureBar{
					{at: parityIST(2024, time.July, 12), close: 1000},
					{at: parityIST(2024, time.July, 15), close: 500},
					{at: parityIST(2024, time.July, 16), close: 510},
				},
			},
			{
				name:       "dividend 50 on prev close 1000",
				exDate:     parityDate(2024, time.August, 14),
				actionType: corporate.ActionDividend,
				dividend:   parityFloat(50),
				bars: []fixtureBar{
					{at: parityIST(2024, time.August, 13), close: 1000},
					{at: parityIST(2024, time.August, 14), close: 950},
					{at: parityIST(2024, time.August, 16), close: 960},
				},
			},
		}

		corpStore := corporate.NewStore(pool)
		for _, fixture := range fixtures {
			fixture := fixture
			t.Run(fixture.name, func(t *testing.T) {
				stockID := insertParityStock(t, ctx, pool, "ADJUST")
				raw := make([]candles.Candle, 0, len(fixture.bars))
				for _, bar := range fixture.bars {
					c, err := candles.NewCandleFromFloats(
						stockID, bar.at, bar.close, bar.close+1, bar.close-1, bar.close, 1000, 0,
					)
					if err != nil {
						t.Fatalf("create fixture bar: %v", err)
					}
					raw = append(raw, c)
				}
				insertParityBars(t, ctx, pool, raw)

				action := corporate.CorporateAction{
					StockID:     stockID,
					ActionType:  fixture.actionType,
					ExDate:      fixture.exDate,
					RatioFrom:   fixture.ratioFrom,
					RatioTo:     fixture.ratioTo,
					DividendAmt: fixture.dividend,
					Source:      "PARITY_TEST",
					Verified:    true,
				}
				if _, err := corpStore.InsertAction(ctx, action); err != nil {
					t.Fatalf("insert action: %v", err)
				}
				if _, err := corpStore.RecomputeStockFactors(ctx, stockID); err != nil {
					t.Fatalf("recompute factors: %v", err)
				}
				factors, err := corpStore.GetFactors(ctx, stockID)
				if err != nil {
					t.Fatalf("get factors: %v", err)
				}

				got, err := AdjustBars(raw, factors)
				if err != nil {
					t.Fatalf("AdjustBars: %v", err)
				}
				from := raw[0].BucketTime
				to := raw[len(raw)-1].BucketTime
				want, err := corpStore.AdjustedCandles(ctx, stockID, "1m", from, to)
				if err != nil {
					t.Fatalf("AdjustedCandles: %v", err)
				}
				if issues := compareParityAdjusted(got, want, onMismatch); len(issues) > 0 {
					t.Errorf("%s mismatch:\n%s", fixture.name, strings.Join(issues, "\n"))
				}
				for i := range got {
					if !got[i].IsAdjusted {
						t.Errorf("bar %d: IsAdjusted=false, want true", i)
					}
				}
			})
		}
	})

	if mismatches := parityCounterValue(t, reg.CandlesRollupMismatchTotal); mismatches != 0 {
		t.Fatalf("candles_rollup_mismatch_total = %v, want 0", mismatches)
	}
}

func parityCounterValue(t *testing.T, counter prometheus.Counter) float64 {
	t.Helper()
	var metric dto.Metric
	if err := counter.Write(&metric); err != nil {
		t.Fatalf("read mismatch counter: %v", err)
	}
	return metric.GetCounter().GetValue()
}

type fixtureBar struct {
	at    time.Time
	close float64
}

func parityFloat(v float64) *float64 { return &v }

func parityDate(year int, month time.Month, day int) time.Time {
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

func parityIST(year int, month time.Month, day int) time.Time {
	return time.Date(year, month, day, 9, 15, 0, 0, candles.LocationIST).UTC()
}

func generateParityMonth(t *testing.T, stockID int, start time.Time, sessions int) []candles.Candle {
	t.Helper()
	var bars []candles.Candle
	session := 0
	for day := start; session < sessions; day = day.AddDate(0, 0, 1) {
		if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
			continue
		}
		dayStart := time.Date(day.Year(), day.Month(), day.Day(), 9, 15, 0, 0, candles.LocationIST)
		for minute := 0; minute < 375; minute++ {
			base := 1000 + float64(session*10) + float64(minute)*0.01
			open := base
			closePrice := base + 0.05
			high := closePrice + 0.5
			low := open - 0.5
			bar, err := candles.NewCandleFromFloats(
				stockID,
				dayStart.Add(time.Duration(minute)*time.Minute).UTC(),
				open, high, low, closePrice,
				int64(100+minute), int64(50+session),
			)
			if err != nil {
				t.Fatalf("create month bar: %v", err)
			}
			// Exercise bool_and both ways: whole-day adjusted flag, mixed filled flag.
			bar.IsAdjusted = session%2 == 0
			bar.IsFilled = minute < 200
			bars = append(bars, bar)
		}
		session++
	}
	return bars
}

func insertParityStock(t *testing.T, ctx context.Context, pool *pgxpool.Pool, label string) int {
	t.Helper()
	suffix := time.Now().UnixNano()
	symbol := fmt.Sprintf("PARITY_%s_%d", label, suffix)
	key := "NSE_EQ|" + symbol
	var id int
	err := pool.QueryRow(ctx, `
		INSERT INTO stocks (instrument_key, symbol, company_name, exchange, is_active)
		VALUES ($1, $2, $3, 'NSE', TRUE)
		RETURNING id
	`, key, symbol, "Parity Test "+label).Scan(&id)
	if err != nil {
		t.Fatalf("insert parity stock: %v", err)
	}
	return id
}

func insertParityBars(t *testing.T, ctx context.Context, pool *pgxpool.Pool, bars []candles.Candle) {
	t.Helper()
	if len(bars) == 0 {
		return
	}
	rows := make([][]any, len(bars))
	for i, bar := range bars {
		rows[i] = []any{
			bar.StockID,
			bar.BucketTime.UTC(),
			candles.NumericToText(bar.Open),
			candles.NumericToText(bar.High),
			candles.NumericToText(bar.Low),
			candles.NumericToText(bar.Close),
			bar.Volume,
			bar.OI,
			bar.IsAdjusted,
			bar.IsFilled,
		}
	}
	_, err := pool.CopyFrom(ctx,
		pgx.Identifier{"candles_1m"},
		[]string{"stock_id", "bucket_time", "open", "high", "low", "close", "volume", "oi", "is_adjusted", "is_filled"},
		pgx.CopyFromRows(rows),
	)
	if err != nil {
		t.Fatalf("copy parity bars: %v", err)
	}
}

func refreshParityCAGGs(t *testing.T, ctx context.Context, pool *pgxpool.Pool, from, to time.Time) {
	t.Helper()
	for _, view := range []struct {
		name string
		tf   candles.Timeframe
	}{
		{name: "candles_3m", tf: candles.Timeframe3m},
		{name: "candles_5m", tf: candles.Timeframe5m},
		{name: "candles_10m", tf: candles.Timeframe10m},
		{name: "candles_15m", tf: candles.Timeframe15m},
		{name: "candles_30m", tf: candles.Timeframe30m},
		{name: "candles_1h", tf: candles.Timeframe1h},
		{name: "candles_3h", tf: candles.Timeframe3h},
		{name: "candles_1d", tf: candles.Timeframe1d},
	} {
		// Cover the whole final bucket, not just the final 1m bar; TimescaleDB
		// does not materialize a partially covered bucket.
		refreshTo := to.Add(view.tf.Duration())
		query := fmt.Sprintf("CALL refresh_continuous_aggregate('%s', $1::timestamptz, $2::timestamptz)", view.name)
		if _, err := pool.Exec(ctx, query, from, refreshTo); err != nil {
			t.Fatalf("refresh %s: %v", view.name, err)
		}
	}
}

func compareParityCandles(got, want []candles.Candle, onMismatch func()) []string {
	var issues []string
	add := func(format string, args ...any) {
		issues = append(issues, fmt.Sprintf(format, args...))
		if onMismatch != nil {
			onMismatch()
		}
	}
	if len(got) != len(want) {
		add("length: got %d, want %d", len(got), len(want))
		return issues
	}
	for i := range got {
		g, w := got[i], want[i]
		if g.StockID != w.StockID {
			add("bar %d stock_id: got %d, want %d", i, g.StockID, w.StockID)
		}
		if !g.BucketTime.Equal(w.BucketTime) {
			add("bar %d bucket_time: got %s, want %s", i, g.BucketTime, w.BucketTime)
		}
		compareParityNumeric(add, i, "open", g.Open, w.Open)
		compareParityNumeric(add, i, "high", g.High, w.High)
		compareParityNumeric(add, i, "low", g.Low, w.Low)
		compareParityNumeric(add, i, "close", g.Close, w.Close)
		if g.Volume != w.Volume {
			add("bar %d volume: got %d, want %d", i, g.Volume, w.Volume)
		}
		if g.OI != w.OI {
			add("bar %d oi: got %d, want %d", i, g.OI, w.OI)
		}
		if g.IsAdjusted != w.IsAdjusted {
			add("bar %d is_adjusted: got %v, want %v", i, g.IsAdjusted, w.IsAdjusted)
		}
		if g.IsFilled != w.IsFilled {
			add("bar %d is_filled: got %v, want %v", i, g.IsFilled, w.IsFilled)
		}
	}
	return issues
}

func compareParityNumeric(add func(string, ...any), index int, field string, got, want pgtype.Numeric) {
	gotD, gotErr := numericToDecimal(got)
	wantD, wantErr := numericToDecimal(want)
	if gotErr != nil || wantErr != nil {
		add("bar %d %s conversion: got=%v want=%v", index, field, gotErr, wantErr)
		return
	}
	if !gotD.Equal(wantD) {
		add("bar %d %s: got %s, want %s", index, field, gotD, wantD)
	}
}

func compareParityAdjusted(got []candles.Candle, want []corporate.AdjustedCandle, onMismatch func()) []string {
	var issues []string
	add := func(format string, args ...any) {
		issues = append(issues, fmt.Sprintf(format, args...))
		if onMismatch != nil {
			onMismatch()
		}
	}
	if len(got) != len(want) {
		add("length: got %d, want %d", len(got), len(want))
		return issues
	}
	for i := range got {
		g, w := got[i], want[i]
		if !g.BucketTime.Equal(w.BucketTime) {
			add("bar %d bucket_time: got %s, want %s", i, g.BucketTime, w.BucketTime)
		}
		compareParityDecimalToFloat(add, i, "open", g.Open, w.Open)
		compareParityDecimalToFloat(add, i, "high", g.High, w.High)
		compareParityDecimalToFloat(add, i, "low", g.Low, w.Low)
		compareParityDecimalToFloat(add, i, "close", g.Close, w.Close)
		if g.Volume != w.Volume {
			add("bar %d volume: got %d, want %d", i, g.Volume, w.Volume)
		}
	}
	return issues
}

func compareParityDecimalToFloat(add func(string, ...any), index int, field string, got pgtype.Numeric, want float64) {
	gotD, err := numericToDecimal(got)
	if err != nil {
		add("bar %d %s conversion: %v", index, field, err)
		return
	}
	wantD, err := decimal.NewFromString(strconv.FormatFloat(want, 'f', 4, 64))
	if err != nil {
		add("bar %d %s DB conversion: %v", index, field, err)
		return
	}
	if !gotD.Equal(wantD) {
		add("bar %d %s: got %s, want %s", index, field, gotD, wantD)
	}
}

func initParityDockerHost() {
	if os.Getenv("DOCKER_HOST") != "" {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	socket := filepath.Join(home, ".docker", "desktop", "docker.sock")
	if _, err := os.Stat(socket); err == nil {
		_ = os.Setenv("DOCKER_HOST", "unix://"+socket)
	}
}

func setupParityDB(t *testing.T) (*pgxpool.Pool, func()) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping DB-backed parity test in short mode")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()

	if url := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL")); url != "" {
		pool, err := pgxpool.New(ctx, url)
		if err != nil {
			t.Fatalf("connect TEST_DATABASE_URL: %v", err)
		}
		if err := pool.Ping(ctx); err != nil {
			pool.Close()
			t.Fatalf("ping TEST_DATABASE_URL: %v", err)
		}
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass('public.stocks') IS NOT NULL`).Scan(&exists); err != nil {
			pool.Close()
			t.Fatalf("inspect TEST_DATABASE_URL: %v", err)
		}
		if !exists {
			applyParityMigrations(t, ctx, pool)
		}
		disableParityRefreshPolicies(t, ctx, pool)
		return pool, func() { pool.Close() }
	}

	initParityDockerHost()

	var container *tcpostgres.PostgresContainer
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Skipf("skipping parity test: docker unavailable (%v)", r)
			}
		}()
		var err error
		container, err = tcpostgres.Run(ctx,
			"timescale/timescaledb:2.15.3-pg16",
			tcpostgres.WithDatabase("strategystreet_parity_test"),
			tcpostgres.WithUsername("postgres"),
			tcpostgres.WithPassword("postgres"),
			testcontainers.WithWaitStrategy(
				wait.ForLog("database system is ready to accept connections").
					WithOccurrence(2).
					WithStartupTimeout(90*time.Second),
			),
		)
		if err != nil {
			t.Skipf("skipping parity test: docker unavailable: %v", err)
		}
	}()
	if t.Skipped() || container == nil {
		return nil, func() {}
	}

	connStr, err := container.ConnectionString(context.Background(), "sslmode=disable")
	if err != nil {
		_ = container.Terminate(context.Background())
		t.Fatalf("container connection string: %v", err)
	}
	pool, err := pgxpool.New(context.Background(), connStr)
	if err != nil {
		_ = container.Terminate(context.Background())
		t.Fatalf("container pool: %v", err)
	}
	applyParityMigrations(t, ctx, pool)
	disableParityRefreshPolicies(t, ctx, pool)
	return pool, func() {
		pool.Close()
		_ = container.Terminate(context.Background())
	}
}

func applyParityMigrations(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	repoRoot := findParityRepoRoot(t)
	for _, name := range []string{
		"0001_metadata.up.sql",
		"0002_candles.up.sql",
		"0005_is_filled.up.sql",
		"0006_corporate_actions.up.sql",
		"0025_add_3m_timeframe.up.sql",
	} {
		sql, err := os.ReadFile(filepath.Join(repoRoot, "db", "migrations", name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if _, err := pool.Exec(ctx, string(sql)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}

}

// Tests refresh CAGGs explicitly; disable background policies so they cannot
// race or mask the write-back path.
func disableParityRefreshPolicies(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	for _, view := range []string{
		"candles_3m", "candles_5m", "candles_10m", "candles_15m", "candles_30m",
		"candles_1h", "candles_3h", "candles_1d",
		"candles_15d", "candles_1mo", "candles_6mo", "candles_1y",
	} {
		query := fmt.Sprintf("SELECT remove_continuous_aggregate_policy('%s', if_exists => true)", view)
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatalf("remove refresh policy for %s: %v", view, err)
		}
	}
}

func findParityRepoRoot(t testing.TB) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "Makefile")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("could not find repository root containing Makefile")
		}
		dir = parent
	}
}
