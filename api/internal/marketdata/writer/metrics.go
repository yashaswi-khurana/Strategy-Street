package writer

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"
)

var flushBucketsMs = []float64{1, 5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000}

// Metrics tracks batched writer queue depths, dropped 1s bars, flush counts, errors, and latency.
type Metrics struct {
	QueueDepth1s atomic.Int64
	QueueDepth1m atomic.Int64
	Dropped1s    atomic.Int64
	Written1s    atomic.Int64
	Written1m    atomic.Int64
	FlushErrors  atomic.Int64

	flushBuckets []atomic.Int64
	flushInf     atomic.Int64
	flushCount   atomic.Int64
	flushSumUs   atomic.Int64
}

// NewMetrics creates an initialized writer Metrics collector.
func NewMetrics() *Metrics {
	return &Metrics{
		flushBuckets: make([]atomic.Int64, len(flushBucketsMs)),
	}
}

func (m *Metrics) observeFlush(d time.Duration) {
	if m == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	ms := float64(d) / float64(time.Millisecond)
	m.flushCount.Add(1)
	m.flushSumUs.Add(d.Microseconds())
	m.flushInf.Add(1)
	for i, bound := range flushBucketsMs {
		if ms <= bound {
			m.flushBuckets[i].Add(1)
		}
	}
}

// FlushCount returns the total number of completed flushes.
func (m *Metrics) FlushCount() int64 {
	if m == nil {
		return 0
	}
	return m.flushCount.Load()
}

// PrometheusText renders writer metrics in Prometheus text exposition format.
func (m *Metrics) PrometheusText() string {
	var b strings.Builder

	b.WriteString("# HELP writer_queue_depth Current queued closed bars by timeframe.\n")
	b.WriteString("# TYPE writer_queue_depth gauge\n")
	fmt.Fprintf(&b, "writer_queue_depth{tf=\"1s\"} %d\n", m.QueueDepth1s.Load())
	fmt.Fprintf(&b, "writer_queue_depth{tf=\"1m\"} %d\n", m.QueueDepth1m.Load())

	b.WriteString("# HELP writer_dropped_1s_total Total 1s bars dropped due to backpressure.\n")
	b.WriteString("# TYPE writer_dropped_1s_total counter\n")
	fmt.Fprintf(&b, "writer_dropped_1s_total %d\n", m.Dropped1s.Load())

	b.WriteString("# HELP writer_bars_written_total Total bars persisted by timeframe.\n")
	b.WriteString("# TYPE writer_bars_written_total counter\n")
	fmt.Fprintf(&b, "writer_bars_written_total{tf=\"1s\"} %d\n", m.Written1s.Load())
	fmt.Fprintf(&b, "writer_bars_written_total{tf=\"1m\"} %d\n", m.Written1m.Load())

	b.WriteString("# HELP writer_flush_errors_total Total failed batch flushes.\n")
	b.WriteString("# TYPE writer_flush_errors_total counter\n")
	fmt.Fprintf(&b, "writer_flush_errors_total %d\n", m.FlushErrors.Load())

	b.WriteString("# HELP writer_flush_latency_ms Batch flush latency in milliseconds.\n")
	b.WriteString("# TYPE writer_flush_latency_ms histogram\n")
	for i, bound := range flushBucketsMs {
		fmt.Fprintf(&b, "writer_flush_latency_ms_bucket{le=\"%g\"} %d\n", bound, m.flushBuckets[i].Load())
	}
	fmt.Fprintf(&b, "writer_flush_latency_ms_bucket{le=\"+Inf\"} %d\n", m.flushInf.Load())
	fmt.Fprintf(&b, "writer_flush_latency_ms_sum %.3f\n", float64(m.flushSumUs.Load())/1000.0)
	fmt.Fprintf(&b, "writer_flush_latency_ms_count %d\n", m.flushCount.Load())

	return b.String()
}
