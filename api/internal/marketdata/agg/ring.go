package agg

import (
	"sync"

	"github.com/strategy-street/api/internal/store/candles"
)

type seriesKey struct {
	stockID int32
	tf      candles.Timeframe
}

type ringSeries struct {
	buf   []candles.Candle
	head  int
	count int
}

func newRingSeries(capacity int) *ringSeries {
	return &ringSeries{
		buf: make([]candles.Candle, capacity),
	}
}

func (r *ringSeries) push(c candles.Candle) {
	capLen := len(r.buf)
	if capLen == 0 {
		return
	}
	if r.count < capLen {
		idx := (r.head + r.count) % capLen
		r.buf[idx] = c
		r.count++
		return
	}
	r.buf[r.head] = c
	r.head = (r.head + 1) % capLen
}

func (r *ringSeries) snapshot() []candles.Candle {
	if r.count == 0 {
		return nil
	}
	out := make([]candles.Candle, r.count)
	capLen := len(r.buf)
	for i := 0; i < r.count; i++ {
		out[i] = r.buf[(r.head+i)%capLen]
	}
	return out
}

// RingBuffer stores the last N closed candles per (stockID, timeframe) in memory.
type RingBuffer struct {
	mu       sync.RWMutex
	capacity int
	series   map[seriesKey]*ringSeries
}

// NewRingBuffer creates a concurrency-safe RingBuffer with per-series capacity.
func NewRingBuffer(capacity int) *RingBuffer {
	if capacity <= 0 {
		capacity = defaultRingCapacity
	}
	return &RingBuffer{
		capacity: capacity,
		series:   make(map[seriesKey]*ringSeries),
	}
}

// Push appends a closed candle to the ring buffer for (stockID, tf).
func (rb *RingBuffer) Push(stockID int32, tf candles.Timeframe, c candles.Candle) {
	key := seriesKey{stockID: stockID, tf: tf}
	rb.mu.Lock()
	s, ok := rb.series[key]
	if !ok {
		s = newRingSeries(rb.capacity)
		rb.series[key] = s
	}
	s.push(c)
	rb.mu.Unlock()
}

// Snapshot returns a chronological copy of buffered candles for (stockID, tf).
func (rb *RingBuffer) Snapshot(stockID int32, tf candles.Timeframe) []candles.Candle {
	key := seriesKey{stockID: stockID, tf: tf}
	rb.mu.RLock()
	s, ok := rb.series[key]
	if !ok {
		rb.mu.RUnlock()
		return nil
	}
	out := s.snapshot()
	rb.mu.RUnlock()
	return out
}
