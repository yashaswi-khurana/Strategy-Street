package metadata_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/store/metadata"
)

func setupSyncTestSchema(t *testing.T) (*pgxpool.Pool, func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		t.Skip("DATABASE_URL/TEST_DATABASE_URL not set")
	}

	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Skipf("Postgres unavailable: %v", err)
	}
	if err := admin.Ping(ctx); err != nil {
		admin.Close()
		t.Skipf("Postgres ping failed: %v", err)
	}

	schema := fmt.Sprintf("test_stock_sync_%d", time.Now().UnixNano())
	_, err = admin.Exec(ctx, fmt.Sprintf("CREATE SCHEMA %s", schema))
	require.NoError(t, err)
	admin.Close()

	cfg, err := pgxpool.ParseConfig(dsn)
	require.NoError(t, err)
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)

	rawSQL, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "db", "migrations", "0001_metadata.up.sql"))
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(rawSQL))
	require.NoError(t, err)

	_, err = pool.Exec(ctx, `
		INSERT INTO sectors (name, benchmark_index) VALUES ('IT', 'NIFTY IT'), ('Auto', 'NIFTY AUTO');
		INSERT INTO stocks (instrument_key, symbol, company_name, exchange, sector_id, lot_size, tick_size, is_active) VALUES
			('NSE_EQ|INE214T01019', 'LTIM', 'LTIMindtree Limited', 'NSE', (SELECT id FROM sectors WHERE name='IT'), 1, 0.05, TRUE),
			('NSE_EQ|INE155A01022', 'TATAMOTORS', 'Tata Motors Limited', 'NSE', (SELECT id FROM sectors WHERE name='Auto'), 1, 0.05, TRUE),
			('NSE_EQ|INE237A01028', 'KOTAKBANK', 'Kotak Mahindra Bank Limited', 'NSE', (SELECT id FROM sectors WHERE name='IT'), 1, 0.05, TRUE),
			('NSE_EQ|DELISTED01', 'OLDSTK', 'Old Delisted Stock', 'NSE', NULL, 1, 0.05, TRUE),
			('MCX_FO|999999', 'MCX_OLD_FUT_16DEC26', 'OLD FUT 16 DEC 26', 'MCX', NULL, 1, 1.00, TRUE);
	`)
	require.NoError(t, err)

	cleanup := func() {
		_, _ = pool.Exec(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE", schema))
		pool.Close()
	}
	return pool, cleanup
}

func TestSyncStockMasterRenamesFixesKeysInsertsAndPreservesSectors(t *testing.T) {
	pool, cleanup := setupSyncTestSchema(t)
	defer cleanup()
	ctx := context.Background()
	store := metadata.NewStore(pool)

	records := []metadata.StockMasterRecord{
		{InstrumentKey: "NSE_EQ|INE214T01019", Symbol: "LTM", CompanyName: "LTM LIMITED", Exchange: "NSE", LotSize: 1, TickSize: 0.05},
		{InstrumentKey: "NSE_EQ|INE155A01022", Symbol: "TMPV", CompanyName: "TATA MOTORS PASS VEH LTD", Exchange: "NSE", LotSize: 1, TickSize: 5.00},
		{InstrumentKey: "NSE_EQ|INE237A01036", Symbol: "KOTAKBANK", CompanyName: "KOTAK MAHINDRA BANK LTD", Exchange: "NSE", LotSize: 1, TickSize: 0.10},
		{InstrumentKey: "NSE_EQ|INE839G01010", Symbol: "JOCIL", CompanyName: "JOCIL LIMITED", Exchange: "NSE", LotSize: 1, TickSize: 0.05},
	}

	first, err := store.SyncStockMaster(ctx, records)
	require.NoError(t, err)
	require.Equal(t, metadata.StockSyncSummary{Inserted: 1, Updated: 3}, first)

	ltm, err := store.GetStockBySymbol(ctx, "LTM")
	require.NoError(t, err)
	require.Equal(t, int64(1), ltm.ID)
	require.NotNil(t, ltm.SectorName)
	require.Equal(t, "IT", *ltm.SectorName)
	_, err = store.GetStockBySymbol(ctx, "LTIM")
	require.ErrorIs(t, err, metadata.ErrNotFound)

	tmpv, err := store.GetStockBySymbol(ctx, "TMPV")
	require.NoError(t, err)
	require.NotNil(t, tmpv.SectorName)
	require.Equal(t, "Auto", *tmpv.SectorName)
	require.Equal(t, 5.00, tmpv.TickSize)

	kotak, err := store.GetStockBySymbol(ctx, "KOTAKBANK")
	require.NoError(t, err)
	require.Equal(t, "NSE_EQ|INE237A01036", kotak.InstrumentKey)
	require.Equal(t, 0.10, kotak.TickSize)
	require.NotNil(t, kotak.SectorName)
	require.Equal(t, "IT", *kotak.SectorName)

	jocil, err := store.GetStockBySymbol(ctx, "JOCIL")
	require.NoError(t, err)
	require.Equal(t, "JOCIL LIMITED", jocil.CompanyName)
	require.Equal(t, 0.05, jocil.TickSize)
	require.Nil(t, jocil.SectorID)
	require.True(t, jocil.IsActive)

	old, err := store.GetStockBySymbol(ctx, "OLDSTK")
	require.NoError(t, err)
	require.False(t, old.IsActive)

	second, err := store.SyncStockMaster(ctx, records)
	require.NoError(t, err)
	require.Equal(t, metadata.StockSyncSummary{Inserted: 0, Updated: 4}, second)
}

func TestSyncStockMasterAddsCommodityFuturesAndDeactivatesExpiredOnes(t *testing.T) {
	pool, cleanup := setupSyncTestSchema(t)
	defer cleanup()
	ctx := context.Background()
	store := metadata.NewStore(pool)

	records := []metadata.StockMasterRecord{
		{
			InstrumentKey: "MCX_FO|559933",
			Symbol:        "MCX_GOLD_FUT_05FEB27",
			CompanyName:   "GOLD FUT 05 FEB 27",
			Exchange:      "MCX",
			LotSize:       1,
			TickSize:      1.00,
			SectorName:    "Commodities",
		},
	}
	res, err := store.SyncStockMaster(ctx, records)
	require.NoError(t, err)
	require.Equal(t, metadata.StockSyncSummary{Inserted: 1, Updated: 0}, res)

	gold, err := store.GetStockBySymbol(ctx, "MCX_GOLD_FUT_05FEB27")
	require.NoError(t, err)
	require.Equal(t, "MCX", gold.Exchange)
	require.Equal(t, "GOLD FUT 05 FEB 27", gold.CompanyName)
	require.Equal(t, 1.00, gold.TickSize)
	require.NotNil(t, gold.SectorName)
	require.Equal(t, "Commodities", *gold.SectorName)
	require.True(t, gold.IsActive)

	old, err := store.GetStockBySymbol(ctx, "MCX_OLD_FUT_16DEC26")
	require.NoError(t, err)
	require.False(t, old.IsActive)

	// A commodities-only sync must not touch NSE rows.
	kotak, err := store.GetStockBySymbol(ctx, "KOTAKBANK")
	require.NoError(t, err)
	require.True(t, kotak.IsActive)
}
