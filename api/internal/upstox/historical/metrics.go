package historical

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	outcomeSuccess      = "success"
	outcomeRateLimited  = "rate_limited"
	outcomeUnauthorized = "unauthorized"
	outcomeUpstreamErr  = "upstream_error"
	outcomeInvalidReq   = "invalid_request"
	outcomeCanceled     = "canceled"
)

// Metrics tracks Upstox historical client counters, queue depths, and wait durations.
type Metrics struct {
	DuplicateBarsTotal atomic.Int64

	queueDepth [3]atomic.Int64

	waitCount atomic.Int64
	waitNanos atomic.Int64

	reqMu    sync.Mutex
	requests map[reqKey]*atomic.Int64
}

type reqKey struct {
	priority string
	outcome  string
}

// NewMetrics initializes a Metrics instance.
func NewMetrics() *Metrics {
	return &Metrics{
		requests: make(map[reqKey]*atomic.Int64),
	}
}

func (m *Metrics) incRequest(p Priority, outcome string) {
	if m == nil {
		return
	}
	k := reqKey{priority: p.String(), outcome: outcome}
	m.reqMu.Lock()
	ctr, ok := m.requests[k]
	if !ok {
		ctr = &atomic.Int64{}
		m.requests[k] = ctr
	}
	m.reqMu.Unlock()
	ctr.Add(1)
}

func (m *Metrics) incQueueDepth(p Priority) {
	if m == nil || !p.valid() {
		return
	}
	m.queueDepth[p].Add(1)
}

func (m *Metrics) decQueueDepth(p Priority) {
	if m == nil || !p.valid() {
		return
	}
	m.queueDepth[p].Add(-1)
}

func (m *Metrics) observeWait(d time.Duration) {
	if m == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	m.waitCount.Add(1)
	m.waitNanos.Add(d.Nanoseconds())
}

// QueueDepth returns the current queued job count for priority p.
func (m *Metrics) QueueDepth(p Priority) int64 {
	if m == nil || !p.valid() {
		return 0
	}
	return m.queueDepth[p].Load()
}

// RequestCount returns the recorded request count for the given priority and outcome.
func (m *Metrics) RequestCount(p Priority, outcome string) int64 {
	if m == nil {
		return 0
	}
	k := reqKey{priority: p.String(), outcome: outcome}
	m.reqMu.Lock()
	ctr := m.requests[k]
	m.reqMu.Unlock()
	if ctr == nil {
		return 0
	}
	return ctr.Load()
}

// PrometheusText renders metrics in Prometheus text exposition format.
func (m *Metrics) PrometheusText() string {
	var b strings.Builder

	b.WriteString("# HELP upstox_requests_total Total Upstox historical requests by priority and outcome.\n")
	b.WriteString("# TYPE upstox_requests_total counter\n")

	m.reqMu.Lock()
	keys := make([]reqKey, 0, len(m.requests))
	vals := make(map[reqKey]int64, len(m.requests))
	for k, ctr := range m.requests {
		keys = append(keys, k)
		vals[k] = ctr.Load()
	}
	m.reqMu.Unlock()

	sort.Slice(keys, func(i, j int) bool {
		if keys[i].priority != keys[j].priority {
			return keys[i].priority < keys[j].priority
		}
		return keys[i].outcome < keys[j].outcome
	})
	for _, k := range keys {
		fmt.Fprintf(&b, "upstox_requests_total{priority=%q,outcome=%q} %d\n", k.priority, k.outcome, vals[k])
	}

	b.WriteString("# HELP upstox_queue_depth Current queued jobs by priority.\n")
	b.WriteString("# TYPE upstox_queue_depth gauge\n")
	for _, p := range []Priority{P1UI, P2PaperWarmup, P3Background} {
		fmt.Fprintf(&b, "upstox_queue_depth{priority=%q} %d\n", p.String(), m.queueDepth[p].Load())
	}

	b.WriteString("# HELP upstox_wait_duration_seconds Queue and rate-limit wait duration in seconds.\n")
	b.WriteString("# TYPE upstox_wait_duration_seconds summary\n")
	sumSec := float64(m.waitNanos.Load()) / float64(time.Second)
	fmt.Fprintf(&b, "upstox_wait_duration_seconds_sum %.6f\n", sumSec)
	fmt.Fprintf(&b, "upstox_wait_duration_seconds_count %d\n", m.waitCount.Load())

	b.WriteString("# HELP upstox_duplicate_bars_total Total duplicate candle bars dropped during normalization.\n")
	b.WriteString("# TYPE upstox_duplicate_bars_total counter\n")
	fmt.Fprintf(&b, "upstox_duplicate_bars_total %d\n", m.DuplicateBarsTotal.Load())

	return b.String()
}
