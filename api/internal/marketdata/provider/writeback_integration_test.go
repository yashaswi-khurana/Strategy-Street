package provider

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/strategy-street/api/internal/backfill"
	"github.com/strategy-street/api/internal/marketdata/fetchflight"
	"github.com/strategy-street/api/internal/metrics"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/upstox/historical"
)

type writebackVendor struct {
	mu      sync.Mutex
	calls   int
	once    sync.Once
	started chan struct{}
	release chan struct{}
	bars    []candles.Candle
}

func (v *writebackVendor) Fetch(ctx context.Context, _ string, _ candles.Timeframe, _, _ time.Time, _ historical.Priority) ([]candles.Candle, error) {
	v.mu.Lock()
	v.calls++
	v.mu.Unlock()
	v.once.Do(func() { close(v.started) })
	select {
	case <-v.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	out := make([]candles.Candle, len(v.bars))
	copy(out, v.bars)
	return out, nil
}

func (v *writebackVendor) Close() error { return nil }

func (v *writebackVendor) callCount() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.calls
}

func TestWriteBackIntegration(t *testing.T) {
	pool, cleanup := setupParityDB(t)
	defer cleanup()

	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	reg := metrics.NewRegistry()
	stockID := insertParityStock(t, ctx, pool, "WRITEBACK")

	from := parityIST(2024, time.September, 2)
	to := from.Add(5 * time.Minute)
	raw := make([]candles.Candle, 0, 5)
	for i := 0; i < 5; i++ {
		raw = append(raw, writebackTestBar(t, 0, from.Add(time.Duration(i)*time.Minute)))
	}
	vendor := &writebackVendor{
		started: make(chan struct{}),
		release: make(chan struct{}),
		bars:    raw,
	}
	now := time.Date(2026, time.December, 2, 12, 0, 0, 0, time.UTC)
	wb, err := NewWriteBack(WriteBackConfig{
		Store:          candles.NewStore(pool),
		DB:             pool,
		Retention:      DefaultRetention1m,
		Workers:        1,
		QueueSize:      8,
		PersistTimeout: 30 * time.Second,
		Logger:         logger,
		Metrics:        reg,
		Now:            func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewWriteBack: %v", err)
	}
	wb.Start()
	defer func() { _ = wb.Close() }()

	fetchGroup := fetchflight.New()
	provider := NewVendorProvider(vendor, VendorConfig{
		Priority:   historical.P1UI,
		FetchGroup: fetchGroup,
		WriteBack:  wb,
		Logger:     logger,
	})
	scheduler, err := backfill.NewScheduler(backfill.Config{
		DB:          pool,
		CandleStore: candles.NewStore(pool),
		Historical:  vendor,
		FetchGroup:  fetchGroup,
		Logger:      logger,
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}

	req := Request{
		StockID:       stockID,
		Symbol:        "WRITEBACK",
		InstrumentKey: "NSE_EQ|PARITY_WRITEBACK",
		Timeframe:     candles.Timeframe1m,
		From:          from,
		To:            to,
	}
	gap := backfill.Gap{From: from, To: to}

	var (
		scrollResult Result
		scrollErr    error
	)
	scrollDone := make(chan struct{})
	go func() {
		defer close(scrollDone)
		scrollResult, scrollErr = provider.Fetch(ctx, req)
	}()

	// The scroll is the fetch leader and is blocked in the vendor client.
	<-vendor.started
	backfillDone := make(chan error, 1)
	go func() {
		backfillDone <- scheduler.Run(ctx, stockID, req.InstrumentKey, candles.Timeframe1m, []backfill.Gap{gap}, historical.P1UI)
	}()

	// Give the backfill call time to join the same in-flight fetch.
	time.Sleep(100 * time.Millisecond)
	close(vendor.release)

	<-scrollDone
	if scrollErr != nil {
		t.Fatalf("scroll fetch: %v", scrollErr)
	}
	if err := <-backfillDone; err != nil {
		t.Fatalf("backfill run: %v", err)
	}
	if got := vendor.callCount(); got != 1 {
		t.Fatalf("vendor calls = %d, want 1 (scroll + backfill must coalesce)", got)
	}
	if !scrollResult.Persisted {
		t.Fatalf("scroll result persisted=false, want true (async queue accepted)")
	}
	if len(scrollResult.Candles) != len(raw) {
		t.Fatalf("scroll bars = %d, want %d", len(scrollResult.Candles), len(raw))
	}

	// Close drains queued writes; rows must be visible after it returns.
	if err := wb.Close(); err != nil {
		t.Fatalf("writeback close: %v", err)
	}

	store := candles.NewStore(pool)
	persisted, err := store.Range(ctx, stockID, candles.Timeframe1m, from, to)
	if err != nil {
		t.Fatalf("query 1m rows: %v", err)
	}
	if len(persisted) != len(raw) {
		t.Fatalf("persisted 1m rows = %d, want %d", len(persisted), len(raw))
	}

	for _, view := range []string{
		"candles_3m", "candles_5m", "candles_10m", "candles_15m", "candles_30m",
		"candles_1h", "candles_3h", "candles_1d",
		"candles_15d", "candles_1mo", "candles_6mo", "candles_1y",
	} {
		var count int
		query := "SELECT count(*) FROM " + view + " WHERE stock_id = $1"
		if err := pool.QueryRow(ctx, query, stockID).Scan(&count); err != nil {
			t.Fatalf("count %s: %v", view, err)
		}
		if count == 0 {
			t.Fatalf("%s has zero rows for stock %d after write-back", view, stockID)
		}
	}

	if got := parityCounterValue(t, reg.CandlesWritebackBarsTotal); got < float64(len(raw)) {
		t.Fatalf("candles_writeback_bars_total = %v, want >= %d", got, len(raw))
	}
	if got := parityHistogramCount(t, reg.CandlesWritebackRefreshSeconds); got == 0 {
		t.Fatal("candles_writeback_refresh_seconds has no observations")
	}

	t.Run("retention skip", func(t *testing.T) {
		oldStock := insertParityStock(t, ctx, pool, "WRITEBACK_OLD")
		oldFrom := time.Date(2020, time.January, 2, 3, 45, 0, 0, time.UTC)
		skipReg := metrics.NewRegistry()
		skipWB, err := NewWriteBack(WriteBackConfig{
			Store:     candles.NewStore(pool),
			DB:        pool,
			Retention: 24 * time.Hour,
			Workers:   1,
			QueueSize: 2,
			Logger:    logger,
			Metrics:   skipReg,
			Now:       func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("NewWriteBack skip: %v", err)
		}

		result, err := skipWB.Persist(ctx, Request{
			StockID: oldStock, Symbol: "WRITEBACK_OLD", InstrumentKey: "NSE_EQ|PARITY_WRITEBACK_OLD",
			Timeframe: candles.Timeframe1m, From: oldFrom, To: oldFrom.Add(time.Minute),
		}, []candles.Candle{writebackTestBar(t, oldStock, oldFrom)})
		if err != nil {
			t.Fatalf("Persist skip: %v", err)
		}
		if result.Persisted || !result.Skipped || result.Reason != "retention" {
			t.Fatalf("unexpected retention result: %+v", result)
		}
		if got := parityCounterValue(t, skipReg.CandlesWritebackSkippedTotal); got != 1 {
			t.Fatalf("candles_writeback_skipped_total = %v, want 1", got)
		}
		rows, err := store.Range(ctx, oldStock, candles.Timeframe1m, oldFrom, oldFrom.Add(time.Minute))
		if err != nil {
			t.Fatalf("query old rows: %v", err)
		}
		if len(rows) != 0 {
			t.Fatalf("retention-skipped rows = %d, want 0", len(rows))
		}
	})
}
