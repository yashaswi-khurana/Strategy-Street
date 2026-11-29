package agg

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/strategy-street/api/internal/store/candles"
)

// Metrics tracks aggregator tick throughput, closed bars, session drops, and late drops.
type Metrics struct {
	TicksIn      atomic.Int64
	DroppedTicks atomic.Int64
	LateDropped  atomic.Int64

	barsMu     sync.Mutex
	barsClosed map[candles.Timeframe]*atomic.Int64
}

// NewMetrics creates an initialized aggregator Metrics collector.
func NewMetrics() *Metrics {
	return &Metrics{
		barsClosed: make(map[candles.Timeframe]*atomic.Int64),
	}
}

func (m *Metrics) incTicksIn() {
	if m != nil {
		m.TicksIn.Add(1)
	}
}

func (m *Metrics) incDroppedTicks() {
	if m != nil {
		m.DroppedTicks.Add(1)
	}
}

func (m *Metrics) incLateDropped() {
	if m != nil {
		m.LateDropped.Add(1)
	}
}

func (m *Metrics) incBarsClosed(tf candles.Timeframe) {
	if m == nil {
		return
	}
	m.barsMu.Lock()
	ctr, ok := m.barsClosed[tf]
	if !ok {
		ctr = &atomic.Int64{}
		m.barsClosed[tf] = ctr
	}
	m.barsMu.Unlock()
	ctr.Add(1)
}

// BarsClosed returns the total closed bars for timeframe tf.
func (m *Metrics) BarsClosed(tf candles.Timeframe) int64 {
	if m == nil {
		return 0
	}
	m.barsMu.Lock()
	ctr := m.barsClosed[tf]
	m.barsMu.Unlock()
	if ctr == nil {
		return 0
	}
	return ctr.Load()
}

// PrometheusText renders aggregator metrics in Prometheus text exposition format.
func (m *Metrics) PrometheusText() string {
	var b strings.Builder

	b.WriteString("# HELP agg_ticks_in_total Total ticks received by the aggregator.\n")
	b.WriteString("# TYPE agg_ticks_in_total counter\n")
	fmt.Fprintf(&b, "agg_ticks_in_total %d\n", m.TicksIn.Load())

	b.WriteString("# HELP agg_dropped_ticks_total Total ticks dropped outside market hours.\n")
	b.WriteString("# TYPE agg_dropped_ticks_total counter\n")
	fmt.Fprintf(&b, "agg_dropped_ticks_total %d\n", m.DroppedTicks.Load())

	b.WriteString("# HELP agg_late_dropped_total Total late ticks dropped after bucket close.\n")
	b.WriteString("# TYPE agg_late_dropped_total counter\n")
	fmt.Fprintf(&b, "agg_late_dropped_total %d\n", m.LateDropped.Load())

	b.WriteString("# HELP agg_bars_closed_total Total bars closed by timeframe.\n")
	b.WriteString("# TYPE agg_bars_closed_total counter\n")
	m.barsMu.Lock()
	tfs := make([]string, 0, len(m.barsClosed))
	vals := make(map[string]int64, len(m.barsClosed))
	for tf, ctr := range m.barsClosed {
		tfs = append(tfs, string(tf))
		vals[string(tf)] = ctr.Load()
	}
	m.barsMu.Unlock()
	sort.Strings(tfs)
	for _, tf := range tfs {
		fmt.Fprintf(&b, "agg_bars_closed_total{tf=%q} %d\n", tf, vals[tf])
	}

	return b.String()
}
