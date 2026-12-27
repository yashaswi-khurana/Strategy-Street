package agg

import (
	"sync"
	"time"

	"github.com/strategy-street/api/internal/marketcal"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/upstox/feed"
)

const defaultRingCapacity = 900

// Clock provides current time without calling time.Now directly inside aggregation logic.
type Clock interface {
	Now() time.Time
}

// RealClock delegates to time.Now().
type RealClock struct{}

// Now returns the current UTC time.
func (RealClock) Now() time.Time { return time.Now().UTC() }

// SimClock is a deterministic, thread-safe simulated clock for tests and replay.
type SimClock struct {
	mu  sync.RWMutex
	now time.Time
}

// NewSimClock creates a SimClock initialized to t.
func NewSimClock(t time.Time) *SimClock {
	return &SimClock{now: t.UTC()}
}

// Now returns the current simulated time.
func (c *SimClock) Now() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.now
}

// Set updates the simulated time to t.
func (c *SimClock) Set(t time.Time) {
	c.mu.Lock()
	c.now = t.UTC()
	c.mu.Unlock()
}

// Advance moves the simulated time forward by d.
func (c *SimClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	c.now = c.now.Add(d)
	t := c.now
	c.mu.Unlock()
	return t
}

// Tick represents a normalized market tick for aggregation.
type Tick struct {
	StockID int32
	TS      time.Time
	LTP     float64
	Volume  int64
	OI      float64
	BuyQty  int64
	SellQty int64
}

// FromFeedTick converts a feed.Tick into an agg.Tick for the given stockID.
func FromFeedTick(stockID int32, ft feed.Tick) Tick {
	ts := ft.ExchangeTS
	if ts.IsZero() {
		ts = ft.RecvTS
	}
	return Tick{
		StockID: stockID,
		TS:      ts.UTC(),
		LTP:     ft.LTP,
		Volume:  ft.Volume,
		OI:      ft.OI,
		BuyQty:  ft.BuyQty,
		SellQty: ft.SellQty,
	}
}

// BarClosed is emitted exactly once when a bucket closes.
type BarClosed struct {
	StockID int32
	TF      candles.Timeframe
	Candle  candles.Candle
}

// Aggregator aggregates ticks into 1s/1m bars, buffers recent bars, and emits BarClosed events.
type Aggregator interface {
	OnTick(t Tick) []BarClosed
	Snapshot(stockID int32, tf candles.Timeframe) []candles.Candle
	ForceClose(stockID int32, tf candles.Timeframe, at time.Time) (BarClosed, bool)
}

// Config configures a BarAggregator.
type Config struct {
	Calendar     *marketcal.Calendar
	Clock        Clock
	RingCapacity int
	Bus          *EventBus
	Metrics      *Metrics
	// Timeframes overrides the aggregated series. When empty, 1s and 1m are
	// aggregated (plus 5m when EnableLive5m is set).
	Timeframes []candles.Timeframe
	// EnableLive5m enables optional in-memory 5m bar aggregation for chart-latency optimization only.
	// Higher timeframes are derived by TimescaleDB CAGGs (SS-004); never persist 5m bars from here.
	EnableLive5m bool
}

// EventBus fans out BarClosed events to in-process subscribers in deterministic order.
type EventBus struct {
	mu     sync.RWMutex
	nextID int
	subs   map[int]chan BarClosed
}

// NewEventBus creates an empty EventBus.
func NewEventBus() *EventBus {
	return &EventBus{subs: make(map[int]chan BarClosed)}
}

// Subscribe registers a buffered listener and returns its channel and an unsubscribe function.
func (b *EventBus) Subscribe(buffer int) (<-chan BarClosed, func()) {
	if buffer <= 0 {
		buffer = 256
	}
	ch := make(chan BarClosed, buffer)
	b.mu.Lock()
	id := b.nextID
	b.nextID++
	b.subs[id] = ch
	b.mu.Unlock()

	unsub := func() {
		b.mu.Lock()
		if c, ok := b.subs[id]; ok {
			delete(b.subs, id)
			close(c)
		}
		b.mu.Unlock()
	}
	return ch, unsub
}

// Publish sends events to all active subscribers.
func (b *EventBus) Publish(events ...BarClosed) {
	if b == nil || len(events) == 0 {
		return
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, ev := range events {
		for _, ch := range b.subs {
			select {
			case ch <- ev:
			default:
			}
		}
	}
}
