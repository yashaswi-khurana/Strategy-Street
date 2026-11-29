package writer

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/strategy-street/api/internal/marketdata/agg"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func makeCandle(stockID int, ts time.Time, price float64, vol int64) candles.Candle {
	n, _ := candles.Float64ToNumeric(price)
	return candles.Candle{
		StockID:    stockID,
		BucketTime: ts.UTC(),
		Open:       n,
		High:       n,
		Low:        n,
		Close:      n,
		Volume:     vol,
	}
}

type pausableStore struct {
	candles.CandleStore
	paused atomic.Bool
}

func (p *pausableStore) UpsertBatch(ctx context.Context, tf candles.Timeframe, bars []candles.Candle) error {
	if p.paused.Load() {
		return errors.New("simulated db pause")
	}
	return p.CandleStore.UpsertBatch(ctx, tf, bars)
}

func (p *pausableStore) CopyBatch(ctx context.Context, tf candles.Timeframe, bars []candles.Candle) error {
	if p.paused.Load() {
		return errors.New("simulated db pause")
	}
	return p.CandleStore.CopyBatch(ctx, tf, bars)
}

func TestWriter_PeriodicFlushAndShutdownDrain(t *testing.T) {
	mem := candles.NewMemoryStore()
	w, err := NewWriter(Config{
		Store:         mem,
		FlushInterval: 50 * time.Millisecond,
		BatchSize:     1000,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.Start(ctx)

	base := time.Date(2026, 11, 27, 3, 45, 0, 0, time.UTC)
	for i := range 5 {
		ts := base.Add(time.Duration(i) * time.Minute)
		require.NoError(t, w.Enqueue(agg.BarClosed{
			StockID: 1,
			TF:      candles.Timeframe1m,
			Candle:  makeCandle(1, ts, 100+float64(i), 10),
		}))
	}

	require.Eventually(t, func() bool {
		return w.Metrics().Written1m.Load() == 5
	}, time.Second, 10*time.Millisecond)

	// Enqueue one more and immediately Close to verify shutdown drain.
	require.NoError(t, w.Enqueue(agg.BarClosed{
		StockID: 1,
		TF:      candles.Timeframe1m,
		Candle:  makeCandle(1, base.Add(5*time.Minute), 105, 10),
	}))
	w.Close()

	got, err := mem.Range(context.Background(), 1, candles.Timeframe1m, base, base.Add(10*time.Minute))
	require.NoError(t, err)
	assert.Len(t, got, 6)
	assert.Equal(t, int64(6), w.Metrics().Written1m.Load())
	assert.Contains(t, w.Metrics().PrometheusText(), `writer_bars_written_total{tf="1m"} 6`)
}

func TestWriter_BackpressurePolicy(t *testing.T) {
	mem := candles.NewMemoryStore()
	w, err := NewWriter(Config{
		Store:           mem,
		FlushInterval:   time.Hour, // don't drain automatically yet
		BatchSize:       1000,
		QueueCapacity1s: 3,
		QueueCapacity1m: 3,
	})
	require.NoError(t, err)

	base := time.Date(2026, 11, 27, 3, 45, 0, 0, time.UTC)

	// 1s queue capacity is 3; pushing 5 should drop 2 oldest without blocking.
	for i := range 5 {
		require.NoError(t, w.Enqueue(agg.BarClosed{
			StockID: 1,
			TF:      candles.Timeframe1s,
			Candle:  makeCandle(1, base.Add(time.Duration(i)*time.Second), 100, 1),
		}))
	}
	assert.Equal(t, int64(2), w.Metrics().Dropped1s.Load())

	// 1m queue capacity is 3; pushing 4th must block until Start() drains it.
	for i := range 3 {
		require.NoError(t, w.Enqueue(agg.BarClosed{
			StockID: 1,
			TF:      candles.Timeframe1m,
			Candle:  makeCandle(1, base.Add(time.Duration(i)*time.Minute), 100, 1),
		}))
	}

	fourthDone := make(chan error, 1)
	go func() {
		fourthDone <- w.Enqueue(agg.BarClosed{
			StockID: 1,
			TF:      candles.Timeframe1m,
			Candle:  makeCandle(1, base.Add(3*time.Minute), 100, 1),
		})
	}()

	select {
	case err := <-fourthDone:
		t.Fatalf("4th 1m bar should have blocked while queue was full, got err=%v", err)
	case <-time.After(30 * time.Millisecond):
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.Start(ctx)
	require.NoError(t, <-fourthDone)
	w.Close()
	got1m, err := mem.Range(context.Background(), 1, candles.Timeframe1m, base, base.Add(5*time.Minute))
	require.NoError(t, err)
	assert.Len(t, got1m, 4)
}

func TestWriter_DBPauseRetainsAll1mBars(t *testing.T) {
	ps := &pausableStore{CandleStore: candles.NewMemoryStore()}
	ps.paused.Store(true)

	w, err := NewWriter(Config{
		Store:         ps,
		FlushInterval: 25 * time.Millisecond,
		BatchSize:     1000,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.Start(ctx)

	base := time.Date(2026, 11, 27, 3, 45, 0, 0, time.UTC)
	const totalBars = 20
	for i := range totalBars {
		require.NoError(t, w.Enqueue(agg.BarClosed{
			StockID: 1,
			TF:      candles.Timeframe1m,
			Candle:  makeCandle(1, base.Add(time.Duration(i)*time.Minute), 200+float64(i), 5),
		}))
	}

	// Wait for at least one failed flush attempt while DB is paused.
	require.Eventually(t, func() bool {
		return w.Metrics().FlushErrors.Load() >= 1
	}, time.Second, 10*time.Millisecond)
	assert.Equal(t, int64(0), w.Metrics().Written1m.Load())

	// Resume DB and verify all 20 1m bars land with zero loss.
	ps.paused.Store(false)
	require.Eventually(t, func() bool {
		return w.Metrics().Written1m.Load() == totalBars
	}, 2*time.Second, 10*time.Millisecond)

	w.Close()
	got, err := ps.Range(context.Background(), 1, candles.Timeframe1m, base, base.Add(30*time.Minute))
	require.NoError(t, err)
	assert.Len(t, got, totalBars)
}
