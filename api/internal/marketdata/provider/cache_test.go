package provider

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/store/candles"
)

type countingRouter struct {
	calls  atomic.Int64
	result Result
	err    error
	delay  time.Duration
}

func (c *countingRouter) Route(ctx context.Context, _ Source, _ Request) (Result, error) {
	c.calls.Add(1)
	if c.delay > 0 {
		select {
		case <-time.After(c.delay):
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}
	return cloneResult(c.result), c.err
}

func (c *countingRouter) CoverageComplete(context.Context, Request) bool { return true }

func cacheRequest() Request {
	return Request{
		StockID:   7,
		Symbol:    "TCS",
		Timeframe: candles.Timeframe5m,
		From:      time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC),
		To:        time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC),
	}
}

func kline(t *testing.T, at time.Time) candles.Candle {
	t.Helper()
	bar, err := candles.NewCandleFromFloats(7, at, 100, 101, 99, 100, 10, 0)
	require.NoError(t, err)
	return bar
}

func TestCachedRouterHitsAndClones(t *testing.T) {
	base := &countingRouter{result: Result{Candles: []candles.Candle{kline(t, cacheRequest().From)}}}
	cache := NewCachedRouter(base, CacheConfig{TTL: time.Minute})

	first, err := cache.Route(context.Background(), SourceAuto, cacheRequest())
	require.NoError(t, err)
	require.Len(t, first.Candles, 1)

	// Mutating the caller's copy must not poison the cached entry.
	first.Candles[0] = candles.Candle{}

	second, err := cache.Route(context.Background(), SourceAuto, cacheRequest())
	require.NoError(t, err)
	require.Len(t, second.Candles, 1)
	require.Equal(t, int64(1), base.calls.Load())
}

func TestCachedRouterKeyIncludesSourceAndAdjust(t *testing.T) {
	base := &countingRouter{}
	cache := NewCachedRouter(base, CacheConfig{TTL: time.Minute})
	req := cacheRequest()

	_, _ = cache.Route(context.Background(), SourceAuto, req)
	_, _ = cache.Route(context.Background(), SourceDB, req)
	adjusted := req
	adjusted.Adjust = true
	_, _ = cache.Route(context.Background(), SourceAuto, adjusted)

	require.Equal(t, int64(3), base.calls.Load())
}

func TestCachedRouterSingleFlight(t *testing.T) {
	base := &countingRouter{delay: 50 * time.Millisecond}
	cache := NewCachedRouter(base, CacheConfig{TTL: time.Minute})

	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = cache.Route(context.Background(), SourceAuto, cacheRequest())
		}()
	}
	wg.Wait()

	require.Equal(t, int64(1), base.calls.Load())
}

func TestCachedRouterExpires(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	base := &countingRouter{}
	cache := NewCachedRouter(base, CacheConfig{
		TTL: 30 * time.Second,
		Now: func() time.Time { return now },
	})

	_, _ = cache.Route(context.Background(), SourceAuto, cacheRequest())
	now = now.Add(31 * time.Second)
	_, _ = cache.Route(context.Background(), SourceAuto, cacheRequest())

	require.Equal(t, int64(2), base.calls.Load())
}
