package metrics

import (
	"bytes"
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/strategy-street/api/internal/httpapi/ws"
	"github.com/strategy-street/api/internal/upstox/auth"
)

// TextProvider emits Prometheus text exposition lines from legacy atomic collectors.
type TextProvider interface {
	PrometheusText() string
}

// UpstoxStatusSource reports Upstox token status for metrics export.
type UpstoxStatusSource interface {
	Status() auth.Status
}

// Registry is the unified Prometheus metrics registry for the Go API and its subsystems.
type Registry struct {
	prom *prometheus.Registry

	HTTPRequestsTotal   *prometheus.CounterVec
	HTTPRequestDuration *prometheus.HistogramVec

	BarsExpectedTotal *prometheus.CounterVec
	CandlesWriteDur   prometheus.Histogram
	// CandlesRequestsTotal counts candle endpoint requests by source and outcome.
	CandlesRequestsTotal *prometheus.CounterVec
	// CandlesFetchSeconds measures provider fetch/cache latency by source and timeframe.
	CandlesFetchSeconds *prometheus.HistogramVec
	// CandlesPartialTotal counts responses served with partial=true.
	CandlesPartialTotal prometheus.Counter
	// CandlesCacheHitsTotal counts short-lived window cache hits.
	CandlesCacheHitsTotal prometheus.Counter
	// DatasetPinTotal counts successfully pinned candle datasets.
	DatasetPinTotal prometheus.Counter
	// CandlesCAGGLagSeconds reports the 1m-to-5m materialization lag.
	CandlesCAGGLagSeconds prometheus.Gauge
	// CandlesRollupMismatchTotal counts parity mismatches between Go candle
	// rollup/adjustment output and TimescaleDB CAGGs/adjusted_candles.
	CandlesRollupMismatchTotal prometheus.Counter

	CandlesWritebackBarsTotal      prometheus.Counter
	CandlesWritebackRefreshSeconds prometheus.Histogram
	CandlesWritebackSkippedTotal   prometheus.Counter

	BackfillQueueDepth    prometheus.Gauge
	BackfillRateLimitUtil prometheus.Gauge

	WSClientsConnected prometheus.Gauge
	WSBroadcastDur     prometheus.Histogram
	WSDroppedFrames    *prometheus.CounterVec

	PaperFillsTotal          prometheus.Counter
	PaperSkipsTotal          prometheus.Counter
	PaperTimeoutsTotal       prometheus.Counter
	PaperRiskBreachesTotal   prometheus.Counter
	PaperBarToLedgerDur      prometheus.Histogram
	PaperDeterminismFailures prometheus.Counter

	DBDiskUsageRatio prometheus.Gauge

	mu            sync.RWMutex
	textProviders []TextProvider
	wsMetrics     *ws.Metrics
	lastWSDrops   map[ws.FrameType]uint64
}

// NewRegistry creates a unified Prometheus Registry with Go/process collectors and platform metrics.
func NewRegistry() *Registry {
	prom := prometheus.NewRegistry()
	prom.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	r := &Registry{
		prom:        prom,
		lastWSDrops: make(map[ws.FrameType]uint64),
		HTTPRequestsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "http_requests_total",
			Help: "Total HTTP requests processed by the API.",
		}, []string{"method", "route", "status"}),
		HTTPRequestDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "http_request_duration_seconds",
			Help:    "HTTP request latency in seconds.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.15, 0.25, 0.5, 1, 2.5},
		}, []string{"method", "route"}),
		BarsExpectedTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "marketdata_bars_expected_total",
			Help: "Expected closed bars per timeframe during active NSE market sessions.",
		}, []string{"tf"}),
		CandlesWriteDur: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "candles_write_duration_seconds",
			Help:    "Latency of candle batch writes to TimescaleDB in seconds.",
			Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5},
		}),
		CandlesRequestsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "candles_requests_total",
			Help: "Total candle endpoint requests by source and outcome.",
		}, []string{"source", "outcome"}),
		CandlesFetchSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "candles_fetch_seconds",
			Help:    "Candle provider fetch/cache latency in seconds by source and timeframe.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.2, 0.5, 1, 2, 5, 10},
		}, []string{"source", "tf"}),
		CandlesPartialTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "candles_partial_total",
			Help: "Total candle responses served with partial=true.",
		}),
		CandlesCacheHitsTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "candles_cache_hits_total",
			Help: "Total short-lived candle window cache hits.",
		}),
		DatasetPinTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "dataset_pin_total",
			Help: "Total candle datasets successfully pinned to blob storage.",
		}),
		CandlesCAGGLagSeconds: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "candles_cagg_refresh_lag_seconds",
			Help: "Lag in seconds between the newest 1m bar and the newest 5m CAGG bar.",
		}),
		CandlesRollupMismatchTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "candles_rollup_mismatch_total",
			Help: "Total mismatches between Go candle rollups/adjustments and TimescaleDB CAGGs/adjusted_candles.",
		}),
		CandlesWritebackBarsTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "candles_writeback_bars_total",
			Help: "Total 1m vendor bars persisted by read-through write-back.",
		}),
		CandlesWritebackRefreshSeconds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "candles_writeback_refresh_seconds",
			Help:    "Latency of explicit continuous aggregate refreshes after read-through write-back.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30},
		}),
		CandlesWritebackSkippedTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "candles_writeback_skipped_total",
			Help: "Total write-back attempts skipped due to retention, queue pressure, or shutdown.",
		}),
		BackfillQueueDepth: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "backfill_queue_depth",
			Help: "Current number of pending/running backfill jobs.",
		}),
		BackfillRateLimitUtil: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "backfill_rate_limit_utilisation",
			Help: "Current utilisation ratio (0..1) of the 2 RPS Upstox historical rate limiter.",
		}),
		WSClientsConnected: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "ws_clients_connected",
			Help: "Current number of connected /ws/market-stream WebSocket clients.",
		}),
		WSBroadcastDur: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "ws_broadcast_duration_seconds",
			Help:    "WebSocket fan-out broadcast latency in seconds.",
			Buckets: []float64{0.0005, 0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25},
		}),
		WSDroppedFrames: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ws_dropped_frames_total",
			Help: "Total WebSocket frames dropped due to slow clients.",
		}, []string{"type"}),
		PaperFillsTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "paper_fills_total",
			Help: "Total simulated paper trading fills executed.",
		}),
		PaperSkipsTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "paper_skips_total",
			Help: "Total bars skipped during paper trading evaluation.",
		}),
		PaperTimeoutsTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "paper_timeouts_total",
			Help: "Total paper trading strategy evaluation timeouts.",
		}),
		PaperRiskBreachesTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "paper_risk_breaches_total",
			Help: "Total paper trading risk guard breaches.",
		}),
		PaperBarToLedgerDur: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "paper_bar_to_ledger_duration_seconds",
			Help:    "Latency from bar close to paper ledger persistence in seconds.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.2, 0.4, 1, 2.5},
		}),
		PaperDeterminismFailures: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "paper_determinism_replay_failures_total",
			Help: "Total paper trading determinism replay mismatches detected.",
		}),
		DBDiskUsageRatio: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "db_disk_usage_ratio",
			Help: "Database volume disk usage ratio (0..1).",
		}),
	}

	prom.MustRegister(
		r.HTTPRequestsTotal,
		r.HTTPRequestDuration,
		r.BarsExpectedTotal,
		r.CandlesWriteDur,
		r.CandlesRequestsTotal,
		r.CandlesFetchSeconds,
		r.CandlesPartialTotal,
		r.CandlesCacheHitsTotal,
		r.DatasetPinTotal,
		r.CandlesCAGGLagSeconds,
		r.CandlesRollupMismatchTotal,
		r.CandlesWritebackBarsTotal,
		r.CandlesWritebackRefreshSeconds,
		r.CandlesWritebackSkippedTotal,
		r.BackfillQueueDepth,
		r.BackfillRateLimitUtil,
		r.WSClientsConnected,
		r.WSBroadcastDur,
		r.WSDroppedFrames,
		r.PaperFillsTotal,
		r.PaperSkipsTotal,
		r.PaperTimeoutsTotal,
		r.PaperRiskBreachesTotal,
		r.PaperBarToLedgerDur,
		r.PaperDeterminismFailures,
		r.DBDiskUsageRatio,
	)

	return r
}

// PrometheusRegistry returns the underlying prometheus.Registry for subsystems (e.g. queue.NewMetrics).
func (r *Registry) PrometheusRegistry() *prometheus.Registry {
	return r.prom
}

// RegisterTextProvider attaches a subsystem metrics collector that renders PrometheusText().
func (r *Registry) RegisterTextProvider(tp TextProvider) {
	if r == nil || tp == nil {
		return
	}
	r.mu.Lock()
	r.textProviders = append(r.textProviders, tp)
	r.mu.Unlock()
}

// RegisterWSMetrics bridges ws.Metrics into ws_dropped_frames_total.
func (r *Registry) RegisterWSMetrics(m *ws.Metrics) {
	if r == nil || m == nil {
		return
	}
	r.mu.Lock()
	r.wsMetrics = m
	r.mu.Unlock()
}

// RegisterDBPool registers a pgxpool.Pool collector for DB pool saturation metrics.
func (r *Registry) RegisterDBPool(pool *pgxpool.Pool) {
	if r == nil || pool == nil {
		return
	}
	r.prom.MustRegister(&dbPoolCollector{
		pool: pool,
		acquired: prometheus.NewDesc(
			"db_pool_acquired_conns",
			"Number of currently acquired connections in the pgx pool.",
			nil, nil,
		),
		idle: prometheus.NewDesc(
			"db_pool_idle_conns",
			"Number of currently idle connections in the pgx pool.",
			nil, nil,
		),
		maxConns: prometheus.NewDesc(
			"db_pool_max_conns",
			"Maximum configured connections in the pgx pool.",
			nil, nil,
		),
		totalConns: prometheus.NewDesc(
			"db_pool_total_conns",
			"Total number of connections currently in the pgx pool.",
			nil, nil,
		),
		acquireWait: prometheus.NewDesc(
			"db_pool_acquire_wait_seconds_total",
			"Cumulative time spent waiting to acquire a connection from the pgx pool.",
			nil, nil,
		),
	})
}

// RegisterUpstoxStatus registers a collector exporting upstox_token_valid.
func (r *Registry) RegisterUpstoxStatus(src UpstoxStatusSource) {
	if r == nil || src == nil {
		return
	}
	r.prom.MustRegister(&upstoxCollector{
		src: src,
		validDesc: prometheus.NewDesc(
			"upstox_token_valid",
			"Whether the Upstox OAuth token is currently valid (1=valid, 0=invalid/expired/missing).",
			nil, nil,
		),
	})
}

func (r *Registry) syncWSMetrics() {
	r.mu.Lock()
	m := r.wsMetrics
	if m == nil {
		r.mu.Unlock()
		return
	}
	dropped, _ := m.Snapshot()
	for ft, total := range dropped {
		prev := r.lastWSDrops[ft]
		if total > prev {
			r.WSDroppedFrames.WithLabelValues(string(ft)).Add(float64(total - prev))
			r.lastWSDrops[ft] = total
		}
	}
	r.mu.Unlock()
}

// Handler returns an http.Handler serving /metrics in Prometheus text exposition format.
func (r *Registry) Handler() http.Handler {
	promHandler := promhttp.HandlerFor(r.prom, promhttp.HandlerOpts{})
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.syncWSMetrics()

		var buf bytes.Buffer
		rec := &bufferResponseWriter{header: make(http.Header), buf: &buf}
		promHandler.ServeHTTP(rec, req)

		for k, vals := range rec.header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}

		r.mu.RLock()
		providers := append([]TextProvider(nil), r.textProviders...)
		r.mu.RUnlock()

		for _, tp := range providers {
			text := tp.PrometheusText()
			if text != "" {
				if buf.Len() > 0 && buf.Bytes()[buf.Len()-1] != '\n' {
					buf.WriteByte('\n')
				}
				buf.WriteString(text)
			}
		}

		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		_, _ = w.Write(buf.Bytes())
	})
}

// SampleDBDiskUsage queries Postgres data directory size vs tablespace/OS if available.
// Kept non-fatal on error so metrics scraping never fails.
func (r *Registry) SampleDBDiskUsage(ctx context.Context, pool *pgxpool.Pool, maxBytes int64) {
	if r == nil || pool == nil || maxBytes <= 0 {
		return
	}
	var dbBytes int64
	err := pool.QueryRow(ctx, "SELECT pg_database_size(current_database());").Scan(&dbBytes)
	if err == nil && dbBytes >= 0 {
		ratio := float64(dbBytes) / float64(maxBytes)
		if ratio > 1 {
			ratio = 1
		}
		r.DBDiskUsageRatio.Set(ratio)
	}
}

// SampleCAGGLag records the lag between the newest 1m bar and the newest 5m
// continuous-aggregate bar. Errors are non-fatal so scraping never fails.
func (r *Registry) SampleCAGGLag(ctx context.Context, pool *pgxpool.Pool) {
	if r == nil || pool == nil {
		return
	}
	const q = `
		SELECT GREATEST(0, EXTRACT(EPOCH FROM (
			COALESCE((SELECT max(bucket_time) FROM candles_1m), now())
			- COALESCE((SELECT max(bucket_time) FROM candles_5m),
			           (SELECT max(bucket_time) FROM candles_1m), now())
		)))`
	var lag float64
	if err := pool.QueryRow(ctx, q).Scan(&lag); err == nil {
		r.CandlesCAGGLagSeconds.Set(lag)
	}
}

type bufferResponseWriter struct {
	header http.Header
	buf    *bytes.Buffer
	status int
}

func (b *bufferResponseWriter) Header() http.Header         { return b.header }
func (b *bufferResponseWriter) Write(p []byte) (int, error) { return b.buf.Write(p) }
func (b *bufferResponseWriter) WriteHeader(s int)           { b.status = s }

type dbPoolCollector struct {
	pool        *pgxpool.Pool
	acquired    *prometheus.Desc
	idle        *prometheus.Desc
	maxConns    *prometheus.Desc
	totalConns  *prometheus.Desc
	acquireWait *prometheus.Desc
}

func (c *dbPoolCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.acquired
	ch <- c.idle
	ch <- c.maxConns
	ch <- c.totalConns
	ch <- c.acquireWait
}

func (c *dbPoolCollector) Collect(ch chan<- prometheus.Metric) {
	st := c.pool.Stat()
	ch <- prometheus.MustNewConstMetric(c.acquired, prometheus.GaugeValue, float64(st.AcquiredConns()))
	ch <- prometheus.MustNewConstMetric(c.idle, prometheus.GaugeValue, float64(st.IdleConns()))
	ch <- prometheus.MustNewConstMetric(c.maxConns, prometheus.GaugeValue, float64(st.MaxConns()))
	ch <- prometheus.MustNewConstMetric(c.totalConns, prometheus.GaugeValue, float64(st.TotalConns()))
	ch <- prometheus.MustNewConstMetric(c.acquireWait, prometheus.CounterValue, st.AcquireDuration().Seconds())
}

type upstoxCollector struct {
	src       UpstoxStatusSource
	validDesc *prometheus.Desc
}

func (c *upstoxCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.validDesc
}

func (c *upstoxCollector) Collect(ch chan<- prometheus.Metric) {
	v := 0.0
	if st := c.src.Status(); st == auth.StatusValid || st == auth.StatusExpiring {
		v = 1.0
	}
	ch <- prometheus.MustNewConstMetric(c.validDesc, prometheus.GaugeValue, v)
}

// StartPeriodicDBSampler runs SampleDBDiskUsage on an interval until ctx is canceled.
func (r *Registry) StartPeriodicDBSampler(ctx context.Context, pool *pgxpool.Pool, maxBytes int64, interval time.Duration) {
	if r == nil || pool == nil || interval <= 0 {
		return
	}
	go func() {
		r.SampleDBDiskUsage(ctx, pool, maxBytes)
		r.SampleCAGGLag(ctx, pool)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				r.SampleDBDiskUsage(sCtx, pool, maxBytes)
				r.SampleCAGGLag(sCtx, pool)
				cancel()
			}
		}
	}()
}
