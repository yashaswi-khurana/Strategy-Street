package agg

import (
	"bytes"
	"context"
	"flag"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/strategy-street/api/internal/store/candles"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

var updateGolden = flag.Bool("update-golden", false, "regenerate testdata/bars.golden.jsonl")

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func istTime(year int, month time.Month, day, hour, min, sec, nsec int) time.Time {
	return time.Date(year, month, day, hour, min, sec, nsec, candles.LocationIST).UTC()
}

func assertCandleOHLC(t *testing.T, c candles.Candle, open, high, low, closeP float64, vol, oi int64) {
	t.Helper()
	o, err := candles.NumericToFloat64(c.Open)
	require.NoError(t, err)
	h, err := candles.NumericToFloat64(c.High)
	require.NoError(t, err)
	l, err := candles.NumericToFloat64(c.Low)
	require.NoError(t, err)
	cl, err := candles.NumericToFloat64(c.Close)
	require.NoError(t, err)

	assert.InDelta(t, open, o, 1e-4)
	assert.InDelta(t, high, h, 1e-4)
	assert.InDelta(t, low, l, 1e-4)
	assert.InDelta(t, closeP, cl, 1e-4)
	assert.LessOrEqual(t, l, o)
	assert.LessOrEqual(t, l, cl)
	assert.GreaterOrEqual(t, h, o)
	assert.GreaterOrEqual(t, h, cl)
	assert.Equal(t, vol, c.Volume)
	assert.Equal(t, oi, c.OI)
}

func TestAggregator_BoundariesAndOHLC(t *testing.T) {
	bus := NewEventBus()
	ch, unsub := bus.Subscribe(32)
	defer unsub()

	clk := NewSimClock(istTime(2026, 11, 27, 9, 15, 0, 0))
	a := NewAggregator(Config{
		Clock: clk,
		Bus:   bus,
	})

	// Ticks within 09:15 minute: 09:15:00.100, 09:15:59.999, then closing tick at 09:16:00.000.
	c1 := a.OnTick(Tick{StockID: 1, TS: istTime(2026, 11, 27, 9, 15, 0, 100_000_000), LTP: 100.0, Volume: 10, OI: 500})
	assert.Empty(t, c1)

	c2 := a.OnTick(Tick{StockID: 1, TS: istTime(2026, 11, 27, 9, 15, 59, 999_000_000), LTP: 105.5, Volume: 25, OI: 520})
	// 1s bar for 09:15:00 closes; 1m bar for 09:15:00 stays open.
	require.Len(t, c2, 1)
	assert.Equal(t, candles.Timeframe1s, c2[0].TF)
	assert.Equal(t, istTime(2026, 11, 27, 9, 15, 0, 0), c2[0].Candle.BucketTime)
	assertCandleOHLC(t, c2[0].Candle, 100.0, 100.0, 100.0, 100.0, 10, 500)

	// Tick at exactly 09:16:00.000 closes both 09:15:59 (1s) and 09:15:00 (1m), and opens 09:16:00 (not closed yet).
	c3 := a.OnTick(Tick{StockID: 1, TS: istTime(2026, 11, 27, 9, 16, 0, 0), LTP: 102.0, Volume: 5, OI: 530})
	require.Len(t, c3, 2)

	// Verify 1m bar for 09:15:00 has exact tick-derived values (100.0 .. 105.5, vol=35).
	var bar1m *BarClosed
	for i := range c3 {
		if c3[i].TF == candles.Timeframe1m {
			bar1m = &c3[i]
		}
	}
	require.NotNil(t, bar1m)
	assert.Equal(t, istTime(2026, 11, 27, 9, 15, 0, 0), bar1m.Candle.BucketTime)
	assertCandleOHLC(t, bar1m.Candle, 100.0, 105.5, 100.0, 105.5, 35, 520)

	// Tick at 09:16:00.001 belongs to the 09:16:00 bucket (no 09:16 1m bar closed yet).
	c4 := a.OnTick(Tick{StockID: 1, TS: istTime(2026, 11, 27, 9, 16, 0, 1_000_000), LTP: 103.0, Volume: 7, OI: 535})
	assert.Empty(t, c4)

	// Snapshot should contain exactly one 1m bar (09:15) and no 09:16 1m bar.
	snap1m := a.Snapshot(1, candles.Timeframe1m)
	require.Len(t, snap1m, 1)
	assert.Equal(t, istTime(2026, 11, 27, 9, 15, 0, 0), snap1m[0].BucketTime)

	// EventBus received the 3 closed bars (2 x 1s, 1 x 1m).
	for range 3 {
		select {
		case <-ch:
		case <-time.After(time.Second):
			t.Fatal("expected BarClosed on bus")
		}
	}
}

func TestAggregator_LateTickDoesNotMutateClosedBar(t *testing.T) {
	a := NewAggregator(Config{Clock: NewSimClock(istTime(2026, 11, 27, 9, 15, 0, 0))})

	a.OnTick(Tick{StockID: 1, TS: istTime(2026, 11, 27, 9, 15, 10, 0), LTP: 100.0, Volume: 10, OI: 1})
	closed := a.OnTick(Tick{StockID: 1, TS: istTime(2026, 11, 27, 9, 16, 5, 0), LTP: 101.0, Volume: 5, OI: 2})
	require.Len(t, closed, 2) // 09:15:10 (1s) and 09:15:00 (1m)

	// Late tick for 09:15:10 (already closed for both 1s and 1m).
	lateClosed := a.OnTick(Tick{StockID: 1, TS: istTime(2026, 11, 27, 9, 15, 10, 500_000_000), LTP: 999.0, Volume: 999, OI: 99})
	assert.Empty(t, lateClosed)
	assert.Equal(t, int64(2), a.Metrics().LateDropped.Load()) // 1 for 1s, 1 for 1m

	snap1m := a.Snapshot(1, candles.Timeframe1m)
	require.Len(t, snap1m, 1)
	assertCandleOHLC(t, snap1m[0], 100.0, 100.0, 100.0, 100.0, 10, 1)
}

func TestAggregator_SessionGatingAndForceCloseAt1530(t *testing.T) {
	a := NewAggregator(Config{Clock: NewSimClock(istTime(2026, 11, 27, 9, 14, 59, 0))})

	// Before open (09:14:59 IST) -> dropped.
	assert.Empty(t, a.OnTick(Tick{StockID: 1, TS: istTime(2026, 11, 27, 9, 14, 59, 0), LTP: 100, Volume: 1}))
	// At or after close (15:30:00 IST) -> dropped.
	assert.Empty(t, a.OnTick(Tick{StockID: 1, TS: istTime(2026, 11, 27, 15, 30, 0, 0), LTP: 100, Volume: 1}))
	assert.Equal(t, int64(2), a.Metrics().DroppedTicks.Load())

	// Valid tick at 15:29:45 IST opens 15:29 1m bar and 15:29:45 1s bar.
	assert.Empty(t, a.OnTick(Tick{StockID: 1, TS: istTime(2026, 11, 27, 15, 29, 45, 0), LTP: 200.0, Volume: 42, OI: 10}))

	// ForceClose at 15:30:00 IST closes open bars exactly once.
	closeAt := istTime(2026, 11, 27, 15, 30, 0, 0)
	bc1m, ok := a.ForceClose(1, candles.Timeframe1m, closeAt)
	require.True(t, ok)
	assert.Equal(t, istTime(2026, 11, 27, 15, 29, 0, 0), bc1m.Candle.BucketTime)
	assert.True(t, bc1m.Candle.BucketTime.Before(closeAt))

	// Calling ForceClose a second time is a no-op.
	_, ok2 := a.ForceClose(1, candles.Timeframe1m, closeAt)
	assert.False(t, ok2)

	// No bar has bucket_time >= 15:30 IST.
	for _, c := range a.Snapshot(1, candles.Timeframe1m) {
		assert.True(t, c.BucketTime.Before(closeAt))
	}
}

func TestRingBuffer_CapacityAndConcurrency(t *testing.T) {
	a := NewAggregator(Config{
		Clock:        NewSimClock(istTime(2026, 11, 27, 9, 15, 0, 0)),
		RingCapacity: 900,
	})

	base := istTime(2026, 11, 27, 9, 15, 0, 0)
	for i := range 950 {
		ts := base.Add(time.Duration(i) * time.Second)
		a.OnTick(Tick{StockID: 1, TS: ts, LTP: float64(100 + i), Volume: 1})
	}
	// 949 1s bars closed; ring capacity is 900.
	snap := a.Snapshot(1, candles.Timeframe1s)
	require.Len(t, snap, 900)
	assert.Equal(t, base.Add(49*time.Second), snap[0].BucketTime)
	assert.Equal(t, base.Add(948*time.Second), snap[899].BucketTime)

	// Concurrent Snapshot reads while OnTick writes.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 950; i < 1000; i++ {
			a.OnTick(Tick{StockID: 1, TS: base.Add(time.Duration(i) * time.Second), LTP: 105, Volume: 1})
		}
	}()
	go func() {
		defer wg.Done()
		for range 50 {
			_ = a.Snapshot(1, candles.Timeframe1s)
		}
	}()
	wg.Wait()
}

func TestReplayGoldenDeterminism(t *testing.T) {
	ticksPath := filepath.Join("testdata", "ticks.jsonl")
	goldenPath := filepath.Join("testdata", "bars.golden.jsonl")

	runReplay := func() ([]byte, []BarClosed) {
		f, err := os.Open(ticksPath)
		require.NoError(t, err)
		defer f.Close()

		a := NewAggregator(Config{Clock: NewSimClock(istTime(2026, 11, 27, 9, 15, 0, 0))})
		bars, err := ReplayJSONL(f, a, istTime(2026, 11, 27, 15, 30, 0, 0))
		require.NoError(t, err)

		var buf bytes.Buffer
		require.NoError(t, EncodeBarsJSONL(&buf, bars))
		return buf.Bytes(), bars
	}

	out1, bars1 := runReplay()
	if *updateGolden {
		require.NoError(t, os.WriteFile(goldenPath, out1, 0644))
	}

	golden, err := os.ReadFile(goldenPath)
	require.NoError(t, err)
	assert.Equal(t, string(golden), string(out1))

	// Double replay must be byte-identical and produce identical MemoryStore DB rows.
	out2, bars2 := runReplay()
	assert.Equal(t, out1, out2)

	store1 := candles.NewMemoryStore()
	store2 := candles.NewMemoryStore()
	ctx := context.Background()
	for _, b := range bars1 {
		require.NoError(t, store1.UpsertBatch(ctx, b.TF, []candles.Candle{b.Candle}))
	}
	for _, b := range bars2 {
		require.NoError(t, store2.UpsertBatch(ctx, b.TF, []candles.Candle{b.Candle}))
	}

	from := istTime(2026, 11, 27, 9, 15, 0, 0)
	to := istTime(2026, 11, 27, 15, 30, 0, 0)
	for _, stockID := range []int{1, 2} {
		for _, tf := range []candles.Timeframe{candles.Timeframe1s, candles.Timeframe1m} {
			r1, err1 := store1.Range(ctx, stockID, tf, from, to)
			r2, err2 := store2.Range(ctx, stockID, tf, from, to)
			require.NoError(t, err1)
			require.NoError(t, err2)
			assert.Equal(t, r1, r2)
		}
	}
}

func TestAggregator_CustomTimeframesIncludes15m(t *testing.T) {
	a := NewAggregator(Config{
		Clock:      NewSimClock(istTime(2026, 12, 23, 9, 15, 0, 0)),
		Timeframes: []candles.Timeframe{candles.Timeframe15m},
	})

	assert.Empty(t, a.OnTick(Tick{StockID: 1, TS: istTime(2026, 12, 23, 9, 16, 0, 0), LTP: 100, Volume: 1}))
	closed := a.OnTick(Tick{StockID: 1, TS: istTime(2026, 12, 23, 9, 30, 0, 0), LTP: 101, Volume: 1})
	require.Len(t, closed, 1)
	assert.Equal(t, candles.Timeframe15m, closed[0].TF)
	assert.Equal(t, istTime(2026, 12, 23, 9, 15, 0, 0), closed[0].Candle.BucketTime)

	snap := a.Snapshot(1, candles.Timeframe15m)
	require.Len(t, snap, 1)
	assertCandleOHLC(t, snap[0], 100, 100, 100, 100, 1, 0)
	assert.Empty(t, a.Snapshot(1, candles.Timeframe1m))
}
