// Package fetchflight coalesces concurrent vendor fetches for the same
// (stock_id, timeframe, from, to) window. The backfill scheduler and the
// read-through provider share one Group so a chart scroll and a running
// backfill job never issue duplicate upstream requests.
package fetchflight

import (
	"context"
	"sync"
	"time"

	"github.com/strategy-street/api/internal/store/candles"
)

// Key identifies one vendor fetch window.
type Key struct {
	StockID   int
	Timeframe candles.Timeframe
	FromUnix  int64
	ToUnix    int64
}

// NewKey builds a normalized key from a candle window.
func NewKey(stockID int, tf candles.Timeframe, from, to time.Time) Key {
	return Key{
		StockID:   stockID,
		Timeframe: tf,
		FromUnix:  from.UTC().UnixNano(),
		ToUnix:    to.UTC().UnixNano(),
	}
}

type call struct {
	done chan struct{}
	bars []candles.Candle
	err  error
}

// Group is a keyed single-flight for candle fetches.
type Group struct {
	mu    sync.Mutex
	calls map[Key]*call
}

// New constructs an empty fetch group.
func New() *Group {
	return &Group{calls: make(map[Key]*call)}
}

// Do runs fetch once per key. Concurrent callers with the same key wait for the
// leader and receive a copy of its bars/error.
func (g *Group) Do(ctx context.Context, key Key, fetch func() ([]candles.Candle, error)) ([]candles.Candle, error) {
	if g == nil {
		return fetch()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	g.mu.Lock()
	if existing, ok := g.calls[key]; ok {
		g.mu.Unlock()
		select {
		case <-existing.done:
			return cloneBars(existing.bars), existing.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	current := &call{done: make(chan struct{})}
	g.calls[key] = current
	g.mu.Unlock()

	defer func() {
		g.mu.Lock()
		delete(g.calls, key)
		g.mu.Unlock()
		close(current.done)
	}()

	current.bars, current.err = fetch()
	return cloneBars(current.bars), current.err
}

func cloneBars(bars []candles.Candle) []candles.Candle {
	if bars == nil {
		return nil
	}
	out := make([]candles.Candle, len(bars))
	copy(out, bars)
	return out
}
