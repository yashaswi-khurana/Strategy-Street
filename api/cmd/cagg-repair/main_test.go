package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/strategy-street/api/internal/store/candles"
)

func TestResolveViews(t *testing.T) {
	t.Run("default is the full canonical hierarchy", func(t *testing.T) {
		views, err := resolveViews("")
		if err != nil {
			t.Fatalf("resolveViews: %v", err)
		}
		want := []string{
			"candles_3m", "candles_5m", "candles_10m", "candles_15m", "candles_30m",
			"candles_1h", "candles_3h", "candles_1d",
			"candles_15d", "candles_1mo", "candles_6mo", "candles_1y",
		}
		if got := viewNames(views); !reflect.DeepEqual(got, want) {
			t.Fatalf("unexpected order:\n got: %v\nwant: %v", got, want)
		}
	})

	t.Run("macro selection adds candles_1d parent", func(t *testing.T) {
		views, err := resolveViews("1y")
		if err != nil {
			t.Fatalf("resolveViews: %v", err)
		}
		want := []string{"candles_1d", "candles_1y"}
		if got := viewNames(views); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("accepts names with prefix and preserves hierarchy order", func(t *testing.T) {
		views, err := resolveViews("candles_15d,candles_5m")
		if err != nil {
			t.Fatalf("resolveViews: %v", err)
		}
		want := []string{"candles_5m", "candles_1d", "candles_15d"}
		if got := viewNames(views); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("rejects raw timeframes", func(t *testing.T) {
		if _, err := resolveViews("1m"); err == nil {
			t.Fatal("expected an error for raw timeframe 1m")
		}
		if _, err := resolveViews("1s"); err == nil {
			t.Fatal("expected an error for raw timeframe 1s")
		}
	})
}

func TestBuildChunks(t *testing.T) {
	from := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(65 * 24 * time.Hour)

	chunks, err := buildChunks(from, to, 30)
	if err != nil {
		t.Fatalf("buildChunks: %v", err)
	}
	if len(chunks) != 3 {
		t.Fatalf("expected 3 chunks, got %d", len(chunks))
	}
	if !chunks[0].Start.Equal(from) {
		t.Fatalf("first chunk start = %s, want %s", chunks[0].Start, from)
	}
	for i := 1; i < len(chunks); i++ {
		if !chunks[i-1].End.Equal(chunks[i].Start) {
			t.Fatalf("chunk %d end %s != chunk %d start %s", i-1, chunks[i-1].End, i, chunks[i].Start)
		}
	}
	if !chunks[len(chunks)-1].End.Equal(to) {
		t.Fatalf("last chunk end = %s, want %s", chunks[len(chunks)-1].End, to)
	}
}

func TestStepRangePadsWholeBuckets(t *testing.T) {
	chunk := TimeRange{
		Start: time.Date(2026, time.November, 20, 0, 0, 0, 0, time.UTC),
		End:   time.Date(2026, time.November, 21, 0, 0, 0, 0, time.UTC),
	}
	for _, view := range caggHierarchy {
		window := stepRange(chunk, view)
		if !window.Start.Equal(chunk.Start.Add(-view.Pad)) {
			t.Fatalf("%s window start = %s, want %s", view.Name, window.Start, chunk.Start.Add(-view.Pad))
		}
		if !window.End.Equal(chunk.End.Add(view.Pad)) {
			t.Fatalf("%s window end = %s, want %s", view.Name, window.End, chunk.End.Add(view.Pad))
		}
		if window.End.Sub(window.Start) < 2*view.Pad {
			t.Fatalf("%s window %s is not at least two buckets wide", view.Name, window.End.Sub(window.Start))
		}
	}
}

func TestParseBoundary(t *testing.T) {
	start, set, err := parseBoundary("2026-01-01", false)
	if err != nil || !set {
		t.Fatalf("parse start: set=%v err=%v", set, err)
	}
	wantStart := time.Date(2025, time.December, 31, 18, 30, 0, 0, time.UTC)
	if !start.Equal(wantStart) {
		t.Fatalf("start = %s, want %s", start, wantStart)
	}

	end, set, err := parseBoundary("2026-01-01", true)
	if err != nil || !set {
		t.Fatalf("parse end: set=%v err=%v", set, err)
	}
	wantEnd := time.Date(2026, time.January, 1, 18, 30, 0, 0, time.UTC)
	if !end.Equal(wantEnd) {
		t.Fatalf("date-only end = %s, want %s", end, wantEnd)
	}

	exact, set, err := parseBoundary("2026-01-01T00:00:00Z", true)
	if err != nil || !set {
		t.Fatalf("parse RFC3339: set=%v err=%v", set, err)
	}
	if !exact.Equal(time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("RFC3339 end = %s, want exact", exact)
	}

	if _, _, err := parseBoundary("not-a-date", false); err == nil {
		t.Fatal("expected an error for an invalid timestamp")
	}
}

type fakeMetaStore struct {
	stocks     []Stock
	from       time.Time
	to         time.Time
	ok         bool
	err        error
	gotSymbol  string
	gotStockID int
}

func (f *fakeMetaStore) ActiveStocks(_ context.Context, symbol string) ([]Stock, error) {
	f.gotSymbol = symbol
	return f.stocks, f.err
}

func (f *fakeMetaStore) DataRange(_ context.Context, stockID int) (time.Time, time.Time, bool, error) {
	f.gotStockID = stockID
	return f.from, f.to, f.ok, f.err
}

type refreshCall struct {
	View string
	From time.Time
	To   time.Time
}

type fakeExecutor struct {
	calls      []refreshCall
	countCalls int
	refreshErr error
}

func (f *fakeExecutor) Refresh(_ context.Context, view string, from, to time.Time) error {
	f.calls = append(f.calls, refreshCall{View: view, From: from, To: to})
	return f.refreshErr
}

func (f *fakeExecutor) CountRows(_ context.Context, _ string, _, _ time.Time, _ int) (int64, error) {
	f.countCalls++
	return 0, nil
}

func TestRunDryRunDoesNotRefresh(t *testing.T) {
	from := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	meta := &fakeMetaStore{
		stocks: []Stock{{ID: 7, Symbol: "TCS"}},
		from:   from,
		to:     from.Add(24 * time.Hour),
		ok:     true,
	}
	ex := &fakeExecutor{}
	var out bytes.Buffer

	err := Run(context.Background(), RunConfig{
		From:      "2026-01-01",
		To:        "2026-01-01",
		Symbol:    "TCS",
		DryRun:    true,
		ChunkDays: 1,
	}, meta, ex, &out)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(ex.calls) != 0 {
		t.Fatalf("dry-run made %d refresh calls", len(ex.calls))
	}
	if !strings.Contains(out.String(), "DRY RUN") {
		t.Fatalf("dry-run output missing header:\n%s", out.String())
	}
	if got := strings.Count(out.String(), "CALL refresh_continuous_aggregate"); got != len(caggHierarchy) {
		t.Fatalf("dry-run printed %d CALLs, want %d", got, len(caggHierarchy))
	}
}

func TestRunRefreshesInHierarchyPerChunk(t *testing.T) {
	from := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	meta := &fakeMetaStore{
		stocks: []Stock{{ID: 7, Symbol: "TCS"}},
		from:   from,
		to:     from.Add(48 * time.Hour),
		ok:     true,
	}
	ex := &fakeExecutor{}
	var out bytes.Buffer

	err := Run(context.Background(), RunConfig{
		ChunkDays: 1,
	}, meta, ex, &out)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	wantCalls := 2 * len(caggHierarchy)
	if len(ex.calls) != wantCalls {
		t.Fatalf("got %d refresh calls, want %d", len(ex.calls), wantCalls)
	}
	wantViews := viewNames(caggHierarchy)
	for i, call := range ex.calls {
		wantView := wantViews[i%len(wantViews)]
		if call.View != wantView {
			t.Fatalf("call %d view = %s, want %s (hierarchy order per chunk)", i, call.View, wantView)
		}
	}
	if ex.countCalls != wantCalls*2 {
		t.Fatalf("got %d count calls, want %d", ex.countCalls, wantCalls*2)
	}
}

func TestRunRejectsEmptyRange(t *testing.T) {
	meta := &fakeMetaStore{
		stocks: []Stock{{ID: 7, Symbol: "TCS"}},
		from:   time.Date(2026, time.January, 2, 0, 0, 0, 0, time.UTC),
		to:     time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC),
		ok:     true,
	}
	if err := Run(context.Background(), RunConfig{ChunkDays: 1}, meta, &fakeExecutor{}, &bytes.Buffer{}); err == nil {
		t.Fatal("expected an error for an inverted range")
	}
}

// ---------------------------------------------------------------------------
// Integration tests (testcontainer or TEST_DATABASE_URL)
// ---------------------------------------------------------------------------

func TestCaggRepairIntegration(t *testing.T) {
	pool, cleanup := setupRepairTestDB(t)
	defer cleanup()

	ctx := context.Background()
	store := candles.NewStore(pool)
	meta := &pgMetaStore{pool: pool}
	ex := &pgExecutor{pool: pool}

	stocks := firstActiveStocks(t, ctx, pool, 2)
	stockA, stockB := stocks[0], stocks[1]

	dayA := time.Date(2026, time.November, 20, 9, 15, 0, 0, candles.LocationIST)
	dayB := time.Date(2026, time.November, 23, 9, 15, 0, 0, candles.LocationIST)
	insertTradingDay(t, ctx, store, stockA.ID, dayA, 1000)
	insertTradingDay(t, ctx, store, stockB.ID, dayB, 2000)

	cfgA := RunConfig{
		From:      "2026-11-20",
		To:        "2026-11-20",
		Symbol:    stockA.Symbol,
		ChunkDays: 1,
	}

	t.Run("dry-run does not materialize aggregates", func(t *testing.T) {
		var out bytes.Buffer
		cfg := cfgA
		cfg.DryRun = true
		if err := Run(ctx, cfg, meta, ex, &out); err != nil {
			t.Fatalf("Run dry-run: %v", err)
		}
		if !strings.Contains(out.String(), "DRY RUN") {
			t.Fatalf("missing dry-run header:\n%s", out.String())
		}
		for _, view := range caggHierarchy {
			if n := countStockRows(t, ctx, pool, view.Name, stockA.ID); n != 0 {
				t.Fatalf("%s already has %d rows after dry-run", view.Name, n)
			}
		}
	})

	t.Run("repair materializes non-zero aggregate rows", func(t *testing.T) {
		var out bytes.Buffer
		if err := Run(ctx, cfgA, meta, ex, &out); err != nil {
			t.Fatalf("Run repair: %v", err)
		}
		for _, view := range caggHierarchy {
			if n := countStockRows(t, ctx, pool, view.Name, stockA.ID); n == 0 {
				t.Fatalf("%s has zero rows after repair\noutput:\n%s", view.Name, out.String())
			}
		}
	})

	t.Run("second run is idempotent", func(t *testing.T) {
		before := snapshotCounts(t, ctx, pool, stockA.ID)
		beforeVolume := dailyVolume(t, ctx, pool, stockA.ID)

		var out bytes.Buffer
		if err := Run(ctx, cfgA, meta, ex, &out); err != nil {
			t.Fatalf("Run second repair: %v", err)
		}

		after := snapshotCounts(t, ctx, pool, stockA.ID)
		if !reflect.DeepEqual(before, after) {
			t.Fatalf("row counts changed on re-run:\n before: %v\n after:  %v", before, after)
		}
		if afterVolume := dailyVolume(t, ctx, pool, stockA.ID); afterVolume != beforeVolume {
			t.Fatalf("daily volume changed on re-run: before=%d after=%d", beforeVolume, afterVolume)
		}
	})

	t.Run("tf subset refreshes parent 1d but not unrelated views", func(t *testing.T) {
		cfgB := RunConfig{
			From:       "2026-11-23",
			To:         "2026-11-23",
			Symbol:     stockB.Symbol,
			Timeframes: "1y",
			ChunkDays:  1,
		}
		var out bytes.Buffer
		if err := Run(ctx, cfgB, meta, ex, &out); err != nil {
			t.Fatalf("Run subset: %v", err)
		}

		if n := countStockRows(t, ctx, pool, "candles_1d", stockB.ID); n == 0 {
			t.Fatal("candles_1d parent was not refreshed")
		}
		if n := countStockRows(t, ctx, pool, "candles_1y", stockB.ID); n == 0 {
			t.Fatal("candles_1y was not refreshed")
		}
		for _, view := range []string{"candles_5m", "candles_15d", "candles_1mo", "candles_6mo"} {
			if n := countStockRows(t, ctx, pool, view, stockB.ID); n != 0 {
				t.Fatalf("%s has %d rows but was not selected", view, n)
			}
		}
	})
}

func setupRepairTestDB(t *testing.T) (*pgxpool.Pool, func()) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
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
		if exists {
			pool.Close()
			t.Fatal("TEST_DATABASE_URL must point to a disposable empty database (public.stocks already exists)")
		}
		applyRepairSchema(t, ctx, pool)
		return pool, func() { pool.Close() }
	}

	initRepairDockerHost()

	var container *tcpostgres.PostgresContainer
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Skipf("skipping integration test: docker unavailable (%v)", r)
			}
		}()
		var err error
		container, err = tcpostgres.Run(ctx,
			"timescale/timescaledb:2.15.3-pg16",
			tcpostgres.WithDatabase("strategystreet_cagg_repair_test"),
			tcpostgres.WithUsername("postgres"),
			tcpostgres.WithPassword("postgres"),
			testcontainers.WithWaitStrategy(
				wait.ForLog("database system is ready to accept connections").
					WithOccurrence(2).
					WithStartupTimeout(90*time.Second),
			),
		)
		if err != nil {
			t.Skipf("skipping integration test: docker unavailable: %v", err)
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
	applyRepairSchema(t, ctx, pool)
	return pool, func() {
		pool.Close()
		_ = container.Terminate(context.Background())
	}
}

func applyRepairSchema(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	repoRoot := findRepairRepoRoot(t)
	files := []string{
		filepath.Join(repoRoot, "db", "migrations", "0001_metadata.up.sql"),
		filepath.Join(repoRoot, "db", "seeds", "01_sectors.sql"),
		filepath.Join(repoRoot, "db", "seeds", "02_stocks.sql"),
		filepath.Join(repoRoot, "db", "seeds", "03_exchange_holidays.sql"),
		filepath.Join(repoRoot, "db", "seeds", "04_market_sessions.sql"),
		filepath.Join(repoRoot, "db", "migrations", "0002_candles.up.sql"),
		filepath.Join(repoRoot, "db", "migrations", "0003_continuous_aggregates.up.sql"),
		filepath.Join(repoRoot, "db", "migrations", "0005_is_filled.up.sql"),
		filepath.Join(repoRoot, "db", "migrations", "0025_add_3m_timeframe.up.sql"),
	}
	for _, file := range files {
		sql, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		if _, err := pool.Exec(ctx, string(sql)); err != nil {
			t.Fatalf("apply %s: %v", file, err)
		}
	}

	// Disable scheduled refresh jobs so the test observes only explicit repairs.
	for _, view := range caggHierarchy {
		if _, err := pool.Exec(ctx, fmt.Sprintf("SELECT remove_continuous_aggregate_policy('%s', if_exists => true)", view.Name)); err != nil {
			t.Fatalf("remove refresh policy for %s: %v", view.Name, err)
		}
	}
}

func firstActiveStocks(t *testing.T, ctx context.Context, pool *pgxpool.Pool, n int) []Stock {
	t.Helper()
	rows, err := pool.Query(ctx, `SELECT id, symbol FROM stocks WHERE is_active ORDER BY id LIMIT $1`, n)
	if err != nil {
		t.Fatalf("query active stocks: %v", err)
	}
	defer rows.Close()

	var stocks []Stock
	for rows.Next() {
		var stock Stock
		if err := rows.Scan(&stock.ID, &stock.Symbol); err != nil {
			t.Fatalf("scan active stock: %v", err)
		}
		stocks = append(stocks, stock)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read active stocks: %v", err)
	}
	if len(stocks) < n {
		t.Fatalf("expected at least %d active stocks, got %d", n, len(stocks))
	}
	return stocks
}

func insertTradingDay(t *testing.T, ctx context.Context, store *candles.Store, stockID int, startIST time.Time, base float64) {
	t.Helper()
	bars := make([]candles.Candle, 375)
	for i := 0; i < 375; i++ {
		open := base + float64(i)*0.1
		closePrice := open + 0.05
		high := closePrice + 0.5
		low := open - 0.5
		bar, err := candles.NewCandleFromFloats(
			stockID,
			startIST.Add(time.Duration(i)*time.Minute).UTC(),
			open, high, low, closePrice,
			int64(100+i), 50,
		)
		if err != nil {
			t.Fatalf("create bar %d: %v", i, err)
		}
		bars[i] = bar
	}
	if err := store.CopyBatch(ctx, candles.Timeframe1m, bars); err != nil {
		t.Fatalf("insert bars for stock %d: %v", stockID, err)
	}
}

func countStockRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool, view string, stockID int) int64 {
	t.Helper()
	var count int64
	query := fmt.Sprintf(`SELECT count(*) FROM %s WHERE stock_id = $1`, view)
	if err := pool.QueryRow(ctx, query, stockID).Scan(&count); err != nil {
		t.Fatalf("count %s rows: %v", view, err)
	}
	return count
}

func snapshotCounts(t *testing.T, ctx context.Context, pool *pgxpool.Pool, stockID int) map[string]int64 {
	t.Helper()
	counts := make(map[string]int64, len(caggHierarchy))
	for _, view := range caggHierarchy {
		counts[view.Name] = countStockRows(t, ctx, pool, view.Name, stockID)
	}
	return counts
}

func dailyVolume(t *testing.T, ctx context.Context, pool *pgxpool.Pool, stockID int) int64 {
	t.Helper()
	var volume int64
	if err := pool.QueryRow(ctx,
		`SELECT volume FROM candles_1d WHERE stock_id = $1 ORDER BY bucket_time LIMIT 1`,
		stockID,
	).Scan(&volume); err != nil {
		t.Fatalf("read daily volume: %v", err)
	}
	return volume
}

func initRepairDockerHost() {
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

func findRepairRepoRoot(t testing.TB) string {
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
