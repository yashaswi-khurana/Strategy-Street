package ws

import (
	"sync"
	"sync/atomic"
)

// Metrics tracks WebSocket hub drops (ws_dropped_total{type}) and disconnect reasons.
type Metrics struct {
	mu          sync.RWMutex
	dropped     map[FrameType]*atomic.Uint64
	disconnects map[DisconnectReason]*atomic.Uint64
}

// NewMetrics creates an initialized Metrics collector.
func NewMetrics() *Metrics {
	return &Metrics{
		dropped: map[FrameType]*atomic.Uint64{
			FrameTick:             new(atomic.Uint64),
			FrameCandle:           new(atomic.Uint64),
			FrameTrade:            new(atomic.Uint64),
			FrameSnapshot:         new(atomic.Uint64),
			FrameIndicator:        new(atomic.Uint64),
			FrameBackfillProgress: new(atomic.Uint64),
			FrameError:            new(atomic.Uint64),
		},
		disconnects: make(map[DisconnectReason]*atomic.Uint64),
	}
}

// IncDropped increments ws_dropped_total for the given frame type.
func (m *Metrics) IncDropped(ft FrameType) {
	if m == nil {
		return
	}
	m.mu.RLock()
	c, ok := m.dropped[ft]
	m.mu.RUnlock()
	if ok {
		c.Add(1)
		return
	}
	m.mu.Lock()
	c, ok = m.dropped[ft]
	if !ok {
		c = new(atomic.Uint64)
		m.dropped[ft] = c
	}
	m.mu.Unlock()
	c.Add(1)
}

// IncDisconnect increments the disconnect counter for reason.
func (m *Metrics) IncDisconnect(reason DisconnectReason) {
	if m == nil {
		return
	}
	m.mu.RLock()
	c, ok := m.disconnects[reason]
	m.mu.RUnlock()
	if ok {
		c.Add(1)
		return
	}
	m.mu.Lock()
	c, ok = m.disconnects[reason]
	if !ok {
		c = new(atomic.Uint64)
		m.disconnects[reason] = c
	}
	m.mu.Unlock()
	c.Add(1)
}

// Snapshot returns a copy of all dropped and disconnect counters.
func (m *Metrics) Snapshot() (map[FrameType]uint64, map[DisconnectReason]uint64) {
	dropped := make(map[FrameType]uint64)
	disconnects := make(map[DisconnectReason]uint64)
	if m == nil {
		return dropped, disconnects
	}
	m.mu.RLock()
	for k, v := range m.dropped {
		dropped[k] = v.Load()
	}
	for k, v := range m.disconnects {
		disconnects[k] = v.Load()
	}
	m.mu.RUnlock()
	return dropped, disconnects
}
