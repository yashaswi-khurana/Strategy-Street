package feed

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var lagBucketsMs = []float64{1, 5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000}

// Metrics tracks WebSocket feed connection health, tick throughput, malformed frames, and lag.
type Metrics struct {
	connected       atomic.Bool
	reconnects      atomic.Int64
	malformedFrames atomic.Int64

	ticksMu sync.Mutex
	ticks   map[string]*atomic.Int64

	lagBuckets []atomic.Int64
	lagInf     atomic.Int64
	lagCount   atomic.Int64
	lagSumMs   atomic.Int64 // stored in microseconds for precision
}

// NewMetrics creates an initialized Metrics collector.
func NewMetrics() *Metrics {
	return &Metrics{
		ticks:      make(map[string]*atomic.Int64),
		lagBuckets: make([]atomic.Int64, len(lagBucketsMs)),
	}
}

func (m *Metrics) setConnected(v bool) {
	if m != nil {
		m.connected.Store(v)
	}
}

func (m *Metrics) incReconnects() {
	if m != nil {
		m.reconnects.Add(1)
	}
}

func (m *Metrics) incMalformed() {
	if m != nil {
		m.malformedFrames.Add(1)
	}
}

func (m *Metrics) incTicks(mode string) {
	if m == nil {
		return
	}
	if mode == "" {
		mode = "unknown"
	}
	m.ticksMu.Lock()
	ctr, ok := m.ticks[mode]
	if !ok {
		ctr = &atomic.Int64{}
		m.ticks[mode] = ctr
	}
	m.ticksMu.Unlock()
	ctr.Add(1)
}

func (m *Metrics) observeLag(d time.Duration) {
	if m == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	ms := float64(d) / float64(time.Millisecond)
	m.lagCount.Add(1)
	m.lagSumMs.Add(d.Microseconds())
	m.lagInf.Add(1)
	for i, bound := range lagBucketsMs {
		if ms <= bound {
			m.lagBuckets[i].Add(1)
		}
	}
}

// Connected reports whether the feed WebSocket is currently connected.
func (m *Metrics) Connected() bool {
	if m == nil {
		return false
	}
	return m.connected.Load()
}

// Reconnects returns the total number of reconnect attempts.
func (m *Metrics) Reconnects() int64 {
	if m == nil {
		return 0
	}
	return m.reconnects.Load()
}

// MalformedFrames returns the total number of malformed binary frames encountered.
func (m *Metrics) MalformedFrames() int64 {
	if m == nil {
		return 0
	}
	return m.malformedFrames.Load()
}

// Ticks returns the total decoded ticks for the given mode.
func (m *Metrics) Ticks(mode string) int64 {
	if m == nil {
		return 0
	}
	m.ticksMu.Lock()
	ctr := m.ticks[mode]
	m.ticksMu.Unlock()
	if ctr == nil {
		return 0
	}
	return ctr.Load()
}

// LagCount returns the number of lag observations recorded.
func (m *Metrics) LagCount() int64 {
	if m == nil {
		return 0
	}
	return m.lagCount.Load()
}

// PrometheusText renders feed metrics in Prometheus text exposition format.
func (m *Metrics) PrometheusText() string {
	var b strings.Builder

	connVal := 0
	if m.Connected() {
		connVal = 1
	}
	b.WriteString("# HELP feed_connected Whether the Upstox Market Feed WebSocket is connected (1=connected, 0=disconnected).\n")
	b.WriteString("# TYPE feed_connected gauge\n")
	fmt.Fprintf(&b, "feed_connected %d\n", connVal)

	b.WriteString("# HELP feed_reconnects_total Total WebSocket reconnect attempts.\n")
	b.WriteString("# TYPE feed_reconnects_total counter\n")
	fmt.Fprintf(&b, "feed_reconnects_total %d\n", m.Reconnects())

	b.WriteString("# HELP feed_malformed_total Total malformed binary frames skipped.\n")
	b.WriteString("# TYPE feed_malformed_total counter\n")
	fmt.Fprintf(&b, "feed_malformed_total %d\n", m.MalformedFrames())

	b.WriteString("# HELP feed_ticks_total Total decoded ticks by feed mode.\n")
	b.WriteString("# TYPE feed_ticks_total counter\n")
	m.ticksMu.Lock()
	modes := make([]string, 0, len(m.ticks))
	counts := make(map[string]int64, len(m.ticks))
	for mode, ctr := range m.ticks {
		modes = append(modes, mode)
		counts[mode] = ctr.Load()
	}
	m.ticksMu.Unlock()
	sort.Strings(modes)
	for _, mode := range modes {
		fmt.Fprintf(&b, "feed_ticks_total{mode=%q} %d\n", mode, counts[mode])
	}

	b.WriteString("# HELP tick_receive_lag_ms Tick receive lag relative to vendor exchange timestamp in milliseconds.\n")
	b.WriteString("# TYPE tick_receive_lag_ms histogram\n")
	for i, bound := range lagBucketsMs {
		fmt.Fprintf(&b, "tick_receive_lag_ms_bucket{le=\"%g\"} %d\n", bound, m.lagBuckets[i].Load())
	}
	fmt.Fprintf(&b, "tick_receive_lag_ms_bucket{le=\"+Inf\"} %d\n", m.lagInf.Load())
	fmt.Fprintf(&b, "tick_receive_lag_ms_sum %.3f\n", float64(m.lagSumMs.Load())/1000.0)
	fmt.Fprintf(&b, "tick_receive_lag_ms_count %d\n", m.lagCount.Load())

	return b.String()
}
