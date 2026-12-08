package provider

import (
	"container/list"
	"context"
	"sync"
	"time"

	"github.com/strategy-street/api/internal/metrics"
	"github.com/strategy-street/api/internal/store/candles"
)

// SourceRouter is the routing surface wrapped by the short-lived cache.
type SourceRouter interface {
	Route(ctx context.Context, source Source, req Request) (Result, error)
	CoverageComplete(ctx context.Context, req Request) bool
}

// CacheConfig configures the in-process candle window cache.
type CacheConfig struct {
	TTL        time.Duration
	MaxEntries int
	Metrics    *metrics.Registry
	Now        func() time.Time
}

// CachedRouter memoizes provider Results for identical windows. A zero TTL
// disables caching. Entries are short-lived and bounded by an LRU.
type CachedRouter struct {
	base    SourceRouter
	ttl     time.Duration
	max     int
	metrics *metrics.Registry
	now     func() time.Time

	mu       sync.Mutex
	order    *list.List
	entries  map[cacheKey]*list.Element
	inflight map[cacheKey]*cacheCall
}

type cacheKey struct {
	symbol   string
	tf       candles.Timeframe
	fromUnix int64
	toUnix   int64
	source   Source
	adjust   bool
	persist  bool
}

type cacheItem struct {
	key     cacheKey
	result  Result
	expires time.Time
}

type cacheCall struct {
	done   chan struct{}
	result Result
	err    error
}

var _ SourceRouter = (*CachedRouter)(nil)

// NewCachedRouter wraps base with a TTL/LRU cache and per-key single-flight.
func NewCachedRouter(base SourceRouter, cfg CacheConfig) *CachedRouter {
	if cfg.MaxEntries <= 0 {
		cfg.MaxEntries = 512
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &CachedRouter{
		base:     base,
		ttl:      cfg.TTL,
		max:      cfg.MaxEntries,
		metrics:  cfg.Metrics,
		now:      cfg.Now,
		order:    list.New(),
		entries:  make(map[cacheKey]*list.Element),
		inflight: make(map[cacheKey]*cacheCall),
	}
}

// YFinanceCovers forwards coverage checks to the wrapped router when it
// supports them; the handler uses this to skip backfill prep.
func (c *CachedRouter) YFinanceCovers(req Request) bool {
	if c == nil || c.base == nil {
		return false
	}
	if y, ok := c.base.(interface{ YFinanceCovers(Request) bool }); ok {
		return y.YFinanceCovers(req)
	}
	return false
}

// Route serves from cache when possible and single-flights misses.
func (c *CachedRouter) Route(ctx context.Context, source Source, req Request) (Result, error) {
	if c == nil || c.base == nil {
		return Result{}, ErrSourceNotConfigured
	}
	if c.ttl <= 0 {
		return c.base.Route(ctx, source, req)
	}

	key := cacheKey{
		symbol:   req.Symbol,
		tf:       req.Timeframe,
		fromUnix: req.From.UTC().UnixNano(),
		toUnix:   req.To.UTC().UnixNano(),
		source:   source,
		adjust:   req.Adjust,
		persist:  req.Persist,
	}
	now := c.now()

	c.mu.Lock()
	if el, ok := c.entries[key]; ok {
		item := el.Value.(*cacheItem)
		if now.Before(item.expires) {
			c.order.MoveToFront(el)
			result := cloneResult(item.result)
			c.mu.Unlock()
			if c.metrics != nil && c.metrics.CandlesCacheHitsTotal != nil {
				c.metrics.CandlesCacheHitsTotal.Inc()
			}
			return result, nil
		}
		c.order.Remove(el)
		delete(c.entries, key)
	}
	if call, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		select {
		case <-call.done:
			return cloneResult(call.result), call.err
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}
	call := &cacheCall{done: make(chan struct{})}
	c.inflight[key] = call
	c.mu.Unlock()

	result, err := c.base.Route(ctx, source, req)

	c.mu.Lock()
	if err == nil {
		c.storeLocked(key, result, c.now().Add(c.ttl))
	}
	delete(c.inflight, key)
	call.result = result
	call.err = err
	close(call.done)
	c.mu.Unlock()

	return result, err
}

// CoverageComplete delegates to the underlying router.
func (c *CachedRouter) CoverageComplete(ctx context.Context, req Request) bool {
	if c == nil || c.base == nil {
		return false
	}
	return c.base.CoverageComplete(ctx, req)
}

func (c *CachedRouter) storeLocked(key cacheKey, result Result, expires time.Time) {
	if el, ok := c.entries[key]; ok {
		item := el.Value.(*cacheItem)
		item.result = cloneResult(result)
		item.expires = expires
		c.order.MoveToFront(el)
		return
	}
	el := c.order.PushFront(&cacheItem{key: key, result: cloneResult(result), expires: expires})
	c.entries[key] = el
	for c.order.Len() > c.max {
		back := c.order.Back()
		if back == nil {
			return
		}
		item := back.Value.(*cacheItem)
		c.order.Remove(back)
		delete(c.entries, item.key)
	}
}

func cloneResult(in Result) Result {
	out := in
	if in.Candles != nil {
		out.Candles = append([]candles.Candle(nil), in.Candles...)
	}
	if in.PreviousBucketTime != nil {
		t := in.PreviousBucketTime.UTC()
		out.PreviousBucketTime = &t
	}
	if in.DataAsOf != nil {
		t := in.DataAsOf.UTC()
		out.DataAsOf = &t
	}
	return out
}
