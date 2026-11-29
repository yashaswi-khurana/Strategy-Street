package queue

import (
	"github.com/prometheus/client_golang/prometheus"
)

// Metrics holds Prometheus instrumentation for the backtest job queue.
type Metrics struct {
	QueueDepth  prometheus.Gauge
	InFlight    prometheus.Gauge
	Failures    prometheus.Counter
	JobDuration prometheus.Histogram
}

// NewMetrics creates and registers queue Prometheus metrics on reg.
// If reg is nil, prometheus.DefaultRegisterer is used.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	if reg == nil {
		reg = prometheus.DefaultRegisterer
	}
	m := &Metrics{
		QueueDepth: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: "strategy_street",
			Subsystem: "queue",
			Name:      "depth",
			Help:      "Current number of pending jobs in the Redis backtest stream.",
		}),
		InFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: "strategy_street",
			Subsystem: "queue",
			Name:      "in_flight",
			Help:      "Current number of jobs in flight across workers.",
		}),
		Failures: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "strategy_street",
			Subsystem: "queue",
			Name:      "failures_total",
			Help:      "Total number of failed queue operations or dead-lettered jobs.",
		}),
		JobDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: "strategy_street",
			Subsystem: "queue",
			Name:      "job_duration_seconds",
			Help:      "Observed job execution duration in seconds.",
			Buckets:   []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30},
		}),
	}
	reg.MustRegister(m.QueueDepth, m.InFlight, m.Failures, m.JobDuration)
	return m
}
