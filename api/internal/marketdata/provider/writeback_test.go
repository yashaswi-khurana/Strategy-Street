package provider

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	dto "github.com/prometheus/client_model/go"

	"github.com/strategy-street/api/internal/metrics"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/upstox/historical"
)

type fakeWritebackStore struct {
	mu    sync.Mutex
	calls int
	bars  []candles.Candle
	err   error
}

func (f *fakeWritebackStore) UpsertBatch(_ context.Context, tf candles.Timeframe, bars []candles.Candle) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if tf != candles.Timeframe1m {
		return errors.New("unexpected timeframe")
	}
	f.calls++
	f.bars = append(f.bars, bars...)
	return f.err
}

func (f *fakeWritebackStore) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeWritebackExecer struct {
	mu      sync.Mutex
	queries []string
	err     error
}

func (f *fakeWritebackExecer) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, sql)
	return pgconn.CommandTag{}, f.err
}

func (f *fakeWritebackExecer) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.queries))
	copy(out, f.queries)
	return out
}

func writebackTestBar(t *testing.T, stockID int, at time.Time) candles.Candle {
	t.Helper()
	bar, err := candles.NewCandleFromFloats(stockID, at, 100, 101, 99, 100, 10, 0)
	if err != nil {
		t.Fatalf("NewCandleFromFloats: %v", err)
	}
	return bar
}

func newWritebackForTest(t *testing.T, store CandleWriter, db Execer, now time.Time, retention time.Duration) (*WriteBack, *metrics.Registry) {
	t.Helper()
	reg := metrics.NewRegistry()
	wb, err := NewWriteBack(WriteBackConfig{
		Store:          store,
		DB:             db,
		Retention:      retention,
		Workers:        1,
		QueueSize:      8,
		PersistTimeout: 5 * time.Second,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Metrics:        reg,
		Now:            func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewWriteBack: %v", err)
	}
	return wb, reg
}

func TestWriteBackRetentionSkip(t *testing.T) {
	now := time.Date(2026, time.December, 2, 12, 0, 0, 0, time.UTC)
	store := &fakeWritebackStore{}
	db := &fakeWritebackExecer{}
	wb, reg := newWritebackForTest(t, store, db, now, 24*time.Hour)

	req := Request{StockID: 7, Symbol: "TCS", Timeframe: candles.Timeframe1m, From: now.Add(-48 * time.Hour), To: now.Add(-47 * time.Hour)}
	bars := []candles.Candle{writebackTestBar(t, 7, now.Add(-48*time.Hour))}
	result, err := wb.Persist(context.Background(), req, bars)
	if err != nil {
		t.Fatalf("Persist: %v", err)
	}
	if result.Persisted || !result.Skipped || result.Reason != "retention" {
		t.Fatalf("unexpected result: %+v", result)
	}
	if store.callCount() != 0 || len(db.snapshot()) != 0 {
		t.Fatalf("store/db should not be called on retention skip")
	}
	if got := parityCounterValue(t, reg.CandlesWritebackSkippedTotal); got != 1 {
		t.Fatalf("skipped metric = %v, want 1", got)
	}
}

func TestWriteBackPartialRetentionPersistsNewBarsAndCountsSkip(t *testing.T) {
	now := time.Date(2026, time.December, 2, 12, 0, 0, 0, time.UTC)
	store := &fakeWritebackStore{}
	db := &fakeWritebackExecer{}
	wb, reg := newWritebackForTest(t, store, db, now, 24*time.Hour)

	bars := []candles.Candle{
		writebackTestBar(t, 7, now.Add(-48*time.Hour)),
		writebackTestBar(t, 7, now.Add(-10*time.Minute)),
	}
	result, err := wb.Persist(context.Background(), Request{
		StockID: 7, Symbol: "TCS", Timeframe: candles.Timeframe1m,
		From: now.Add(-48 * time.Hour), To: now,
	}, bars)
	if err != nil {
		t.Fatalf("Persist: %v", err)
	}
	if !result.Persisted || result.Bars != 1 {
		t.Fatalf("unexpected result: %+v", result)
	}
	if got := parityCounterValue(t, reg.CandlesWritebackSkippedTotal); got != 1 {
		t.Fatalf("skipped metric = %v, want 1", got)
	}
	if store.callCount() != 1 {
		t.Fatalf("store calls = %d, want 1", store.callCount())
	}
}

func TestWriteBackPersistsAndRefreshesInHierarchyOrder(t *testing.T) {
	now := time.Date(2026, time.December, 2, 12, 0, 0, 0, time.UTC)
	store := &fakeWritebackStore{}
	db := &fakeWritebackExecer{}
	wb, reg := newWritebackForTest(t, store, db, now, 1825*24*time.Hour)

	at := now.Add(-10 * time.Minute)
	req := Request{StockID: 7, Symbol: "TCS", Timeframe: candles.Timeframe1m, From: at, To: at.Add(time.Minute)}
	bars := []candles.Candle{
		writebackTestBar(t, 7, at),
		writebackTestBar(t, 7, at.Add(time.Minute)),
	}
	result, err := wb.Persist(context.Background(), req, bars)
	if err != nil {
		t.Fatalf("Persist: %v", err)
	}
	if !result.Persisted || result.Bars != 2 {
		t.Fatalf("unexpected result: %+v", result)
	}
	if store.callCount() != 1 {
		t.Fatalf("store calls = %d, want 1", store.callCount())
	}
	if got := parityCounterValue(t, reg.CandlesWritebackBarsTotal); got != 2 {
		t.Fatalf("bars metric = %v, want 2", got)
	}
	if got := parityHistogramCount(t, reg.CandlesWritebackRefreshSeconds); got != uint64(len(writebackViews)) {
		t.Fatalf("refresh observations = %d, want %d", got, len(writebackViews))
	}

	queries := db.snapshot()
	if len(queries) != len(writebackViews) {
		t.Fatalf("refresh calls = %d, want %d", len(queries), len(writebackViews))
	}
	for i, view := range writebackViews {
		if !strings.Contains(queries[i], "'"+view.name+"'") {
			t.Fatalf("refresh %d = %q, want view %s", i, queries[i], view.name)
		}
	}
}

func TestWriteBackRefreshFailureDoesNotDropPersistedData(t *testing.T) {
	now := time.Date(2026, time.December, 2, 12, 0, 0, 0, time.UTC)
	store := &fakeWritebackStore{}
	db := &fakeWritebackExecer{err: errors.New("refresh failed")}
	wb, _ := newWritebackForTest(t, store, db, now, 1825*24*time.Hour)

	at := now.Add(-10 * time.Minute)
	result, err := wb.Persist(context.Background(), Request{
		StockID: 7, Symbol: "TCS", Timeframe: candles.Timeframe1m, From: at, To: at.Add(time.Minute),
	}, []candles.Candle{writebackTestBar(t, 7, at)})
	if err != nil {
		t.Fatalf("Persist returned error for refresh failure: %v", err)
	}
	if !result.Persisted {
		t.Fatalf("expected persisted=true despite refresh failure")
	}
	if store.callCount() != 1 {
		t.Fatalf("store calls = %d, want 1", store.callCount())
	}
	if len(db.snapshot()) != len(writebackViews) {
		t.Fatalf("expected all refresh attempts, got %d", len(db.snapshot()))
	}
}

func TestWriteBackAsyncQueueDrainsOnClose(t *testing.T) {
	now := time.Date(2026, time.December, 2, 12, 0, 0, 0, time.UTC)
	store := &fakeWritebackStore{}
	db := &fakeWritebackExecer{}
	wb, _ := newWritebackForTest(t, store, db, now, 1825*24*time.Hour)
	wb.Start()

	at := now.Add(-10 * time.Minute)
	if !wb.Enqueue(Request{
		StockID: 7, Symbol: "TCS", Timeframe: candles.Timeframe1m, From: at, To: at.Add(time.Minute),
	}, []candles.Candle{writebackTestBar(t, 7, at)}) {
		t.Fatal("Enqueue rejected a valid job")
	}
	if err := wb.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if store.callCount() != 1 {
		t.Fatalf("store calls after drain = %d, want 1", store.callCount())
	}
}

type blockingWritebackStore struct {
	once    sync.Once
	started chan struct{}
	release chan struct{}
}

func (s *blockingWritebackStore) UpsertBatch(context.Context, candles.Timeframe, []candles.Candle) error {
	s.once.Do(func() { close(s.started) })
	<-s.release
	return nil
}

func TestWriteBackEnqueueIsNonBlockingWhenQueueIsFull(t *testing.T) {
	now := time.Date(2026, time.December, 2, 12, 0, 0, 0, time.UTC)
	store := &blockingWritebackStore{started: make(chan struct{}), release: make(chan struct{})}
	db := &fakeWritebackExecer{}
	reg := metrics.NewRegistry()
	wb, err := NewWriteBack(WriteBackConfig{
		Store: store, DB: db, Retention: 1825 * 24 * time.Hour,
		Workers: 1, QueueSize: 1, PersistTimeout: 5 * time.Second,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		Metrics: reg,
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewWriteBack: %v", err)
	}
	wb.Start()
	defer func() {
		close(store.release)
		_ = wb.Close()
	}()

	at := now.Add(-10 * time.Minute)
	req := Request{StockID: 7, Symbol: "TCS", Timeframe: candles.Timeframe1m, From: at, To: at.Add(time.Minute)}
	bars := []candles.Candle{writebackTestBar(t, 7, at)}

	if !wb.Enqueue(req, bars) {
		t.Fatal("first enqueue rejected")
	}
	<-store.started // worker is now blocked inside UpsertBatch
	if !wb.Enqueue(req, bars) {
		t.Fatal("second enqueue (buffer slot) rejected")
	}

	started := time.Now()
	if wb.Enqueue(req, bars) {
		t.Fatal("third enqueue should be rejected when the bounded queue is full")
	}
	if elapsed := time.Since(started); elapsed > 100*time.Millisecond {
		t.Fatalf("full-queue enqueue blocked for %s", elapsed)
	}
	if got := parityCounterValue(t, reg.CandlesWritebackSkippedTotal); got == 0 {
		t.Fatal("expected skipped metric for full queue")
	}
}

func TestVendorProviderPersistTrueWritesSynchronously(t *testing.T) {
	now := time.Date(2026, time.December, 2, 12, 0, 0, 0, time.UTC)
	store := &fakeWritebackStore{}
	db := &fakeWritebackExecer{}
	wb, _ := newWritebackForTest(t, store, db, now, 1825*24*time.Hour)

	from := now.Add(-10 * time.Minute)
	client := &fakeHistorical{fetch: func(context.Context, string, candles.Timeframe, time.Time, time.Time, historical.Priority) ([]candles.Candle, error) {
		return []candles.Candle{writebackTestBar(t, 0, from)}, nil
	}}
	provider := NewVendorProvider(client, VendorConfig{
		Priority:  historical.P1UI,
		WriteBack: wb,
	})
	result, err := provider.Fetch(context.Background(), Request{
		StockID: 7, Symbol: "TCS", InstrumentKey: "NSE_EQ|INE467B01029",
		Timeframe: candles.Timeframe1m, From: from, To: from.Add(time.Minute), Persist: true,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if !result.Persisted || len(result.Candles) != 1 {
		t.Fatalf("unexpected result: persisted=%v bars=%d", result.Persisted, len(result.Candles))
	}
	if store.callCount() != 1 {
		t.Fatalf("synchronous persist calls = %d, want 1", store.callCount())
	}
}

func TestWriteBackUpsertFailureReturnsError(t *testing.T) {
	now := time.Date(2026, time.December, 2, 12, 0, 0, 0, time.UTC)
	store := &fakeWritebackStore{err: errors.New("db down")}
	db := &fakeWritebackExecer{}
	wb, _ := newWritebackForTest(t, store, db, now, 1825*24*time.Hour)
	at := now.Add(-10 * time.Minute)
	_, err := wb.Persist(context.Background(), Request{
		StockID: 7, Symbol: "TCS", Timeframe: candles.Timeframe1m, From: at, To: at.Add(time.Minute),
	}, []candles.Candle{writebackTestBar(t, 7, at)})
	if err == nil {
		t.Fatal("expected upsert error")
	}
	if len(db.snapshot()) != 0 {
		t.Fatal("refresh should not run when upsert fails")
	}
}

func parityHistogramCount(t *testing.T, histogram interface {
	Write(*dto.Metric) error
}) uint64 {
	t.Helper()
	var metric dto.Metric
	if err := histogram.Write(&metric); err != nil {
		t.Fatalf("read histogram: %v", err)
	}
	return metric.GetHistogram().GetSampleCount()
}
