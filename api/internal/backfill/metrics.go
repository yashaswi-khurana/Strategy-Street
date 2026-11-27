package backfill

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// Metrics tracks backfill job outcomes, gaps filled, bars written, and circuit breaker openings.
type Metrics struct {
	GapsFilledTotal  atomic.Int64
	BarsWrittenTotal atomic.Int64
	CircuitOpenTotal atomic.Int64

	jobsMu sync.Mutex
	jobs   map[JobStatus]*atomic.Int64
}

// NewMetrics initializes a Metrics instance with zeroed counters.
func NewMetrics() *Metrics {
	m := &Metrics{
		jobs: make(map[JobStatus]*atomic.Int64, 4),
	}
	for _, st := range []JobStatus{JobStatusPending, JobStatusRunning, JobStatusCompleted, JobStatusFailed} {
		m.jobs[st] = &atomic.Int64{}
	}
	return m
}

// IncJobStatus increments backfill_jobs_total for the given status.
func (m *Metrics) IncJobStatus(status JobStatus) {
	if m == nil {
		return
	}
	m.jobsMu.Lock()
	ctr, ok := m.jobs[status]
	if !ok {
		ctr = &atomic.Int64{}
		m.jobs[status] = ctr
	}
	m.jobsMu.Unlock()
	ctr.Add(1)
}

// JobCount returns the recorded count for a job status.
func (m *Metrics) JobCount(status JobStatus) int64 {
	if m == nil {
		return 0
	}
	m.jobsMu.Lock()
	ctr := m.jobs[status]
	m.jobsMu.Unlock()
	if ctr == nil {
		return 0
	}
	return ctr.Load()
}

// AddGapsFilled increments backfill_gaps_filled_total.
func (m *Metrics) AddGapsFilled(n int64) {
	if m == nil || n <= 0 {
		return
	}
	m.GapsFilledTotal.Add(n)
}

// AddBarsWritten increments backfill_bars_written_total.
func (m *Metrics) AddBarsWritten(n int64) {
	if m == nil || n <= 0 {
		return
	}
	m.BarsWrittenTotal.Add(n)
}

// IncCircuitOpen increments backfill_circuit_open_total.
func (m *Metrics) IncCircuitOpen() {
	if m == nil {
		return
	}
	m.CircuitOpenTotal.Add(1)
}

// PrometheusText renders backfill metrics in Prometheus text exposition format.
func (m *Metrics) PrometheusText() string {
	var b strings.Builder

	b.WriteString("# HELP backfill_jobs_total Total backfill jobs by status.\n")
	b.WriteString("# TYPE backfill_jobs_total counter\n")

	m.jobsMu.Lock()
	statuses := make([]JobStatus, 0, len(m.jobs))
	vals := make(map[JobStatus]int64, len(m.jobs))
	for st, ctr := range m.jobs {
		statuses = append(statuses, st)
		vals[st] = ctr.Load()
	}
	m.jobsMu.Unlock()

	sort.Slice(statuses, func(i, j int) bool {
		return statuses[i] < statuses[j]
	})
	for _, st := range statuses {
		fmt.Fprintf(&b, "backfill_jobs_total{status=%q} %d\n", string(st), vals[st])
	}

	b.WriteString("# HELP backfill_gaps_filled_total Total backfill gaps filled.\n")
	b.WriteString("# TYPE backfill_gaps_filled_total counter\n")
	fmt.Fprintf(&b, "backfill_gaps_filled_total %d\n", m.GapsFilledTotal.Load())

	b.WriteString("# HELP backfill_bars_written_total Total candle bars written by backfill.\n")
	b.WriteString("# TYPE backfill_bars_written_total counter\n")
	fmt.Fprintf(&b, "backfill_bars_written_total %d\n", m.BarsWrittenTotal.Load())

	b.WriteString("# HELP backfill_circuit_open_total Total times the backfill circuit breaker opened.\n")
	b.WriteString("# TYPE backfill_circuit_open_total counter\n")
	fmt.Fprintf(&b, "backfill_circuit_open_total %d\n", m.CircuitOpenTotal.Load())

	return b.String()
}
