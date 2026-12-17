package provider

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/strategy-street/api/internal/metrics"
	"github.com/strategy-street/api/internal/store/candles"
)

const (
	// DefaultRetention1m matches the SS-035 retention policy for candles_1m
	// (1825 days, migration 0019_retention_extend).
	DefaultRetention1m = 1825 * 24 * time.Hour

	defaultWritebackWorkers   = 2
	defaultWritebackQueueSize = 256
	defaultWritebackTimeout   = 2 * time.Minute
)

// CandleWriter is the subset of candles.CandleStore used by write-back.
type CandleWriter interface {
	UpsertBatch(ctx context.Context, tf candles.Timeframe, bars []candles.Candle) error
}

// Execer is the subset of pgxpool.Pool used for CAGG refreshes.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// WriteBackConfig configures the read-through persistence queue.
type WriteBackConfig struct {
	Store          CandleWriter
	DB             Execer
	Retention      time.Duration
	Workers        int
	QueueSize      int
	PersistTimeout time.Duration
	Logger         *slog.Logger
	Metrics        *metrics.Registry
	Now            func() time.Time
}

// PersistResult describes a synchronous write-back attempt.
type PersistResult struct {
	Persisted bool
	Bars      int
	Skipped   bool
	Reason    string
}

type writebackJob struct {
	req  Request
	bars []candles.Candle
}

// WriteBack persists vendor 1m bars and refreshes the CAGG hierarchy.
type WriteBack struct {
	store          CandleWriter
	db             Execer
	retention      time.Duration
	workers        int
	persistTimeout time.Duration
	logger         *slog.Logger
	metrics        *metrics.Registry
	now            func() time.Time

	queue     chan writebackJob
	mu        sync.Mutex
	started   bool
	closed    bool
	closeOnce sync.Once
	wg        sync.WaitGroup
}

// NewWriteBack constructs a bounded async write-back manager.
func NewWriteBack(cfg WriteBackConfig) (*WriteBack, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("writeback: CandleWriter is required")
	}
	if cfg.DB == nil {
		return nil, fmt.Errorf("writeback: Execer is required")
	}
	if cfg.Retention <= 0 {
		cfg.Retention = DefaultRetention1m
	}
	if cfg.Workers <= 0 {
		cfg.Workers = defaultWritebackWorkers
	}
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = defaultWritebackQueueSize
	}
	if cfg.PersistTimeout <= 0 {
		cfg.PersistTimeout = defaultWritebackTimeout
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &WriteBack{
		store:          cfg.Store,
		db:             cfg.DB,
		retention:      cfg.Retention,
		workers:        cfg.Workers,
		persistTimeout: cfg.PersistTimeout,
		logger:         cfg.Logger,
		metrics:        cfg.Metrics,
		now:            cfg.Now,
		queue:          make(chan writebackJob, cfg.QueueSize),
	}, nil
}

// Start launches the fixed worker pool. It is safe to call more than once.
func (w *WriteBack) Start() {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.started || w.closed {
		return
	}
	w.started = true
	for i := 0; i < w.workers; i++ {
		w.wg.Add(1)
		go w.workerLoop()
	}
}

// Close stops new enqueues, drains the queue, and waits for workers.
func (w *WriteBack) Close() error {
	if w == nil {
		return nil
	}
	w.closeOnce.Do(func() {
		w.mu.Lock()
		w.closed = true
		close(w.queue)
		w.mu.Unlock()
		w.wg.Wait()
	})
	return nil
}

// Enqueue accepts a vendor result without blocking the caller. It returns
// false when retention/queue/shutdown prevents persistence.
func (w *WriteBack) Enqueue(req Request, bars []candles.Candle) bool {
	if w == nil || len(bars) == 0 {
		return false
	}
	prepared, dropped := w.prepareBars(req, bars)
	if dropped > 0 {
		w.incSkipped()
	}
	if len(prepared) == 0 {
		w.logger.Warn("candle writeback skipped by retention",
			slog.String("symbol", req.Symbol),
			slog.String("from", req.From.Format(time.RFC3339)),
			slog.String("to", req.To.Format(time.RFC3339)),
			slog.Int("dropped", dropped),
		)
		return false
	}

	w.mu.Lock()
	if w.closed || !w.started {
		w.mu.Unlock()
		w.incSkipped()
		w.logger.Warn("candle writeback skipped: queue is not running",
			slog.String("symbol", req.Symbol),
		)
		return false
	}
	accepted := false
	select {
	case w.queue <- writebackJob{req: req, bars: prepared}:
		accepted = true
	default:
	}
	w.mu.Unlock()

	if !accepted {
		w.incSkipped()
		w.logger.Warn("candle writeback skipped: queue full",
			slog.String("symbol", req.Symbol),
		)
	}
	return accepted
}

// Persist synchronously upserts 1m bars and refreshes the CAGG hierarchy.
// Refresh failures are logged and do not fail the write; the caller still has
// the in-memory vendor bars to serve.
func (w *WriteBack) Persist(ctx context.Context, req Request, bars []candles.Candle) (PersistResult, error) {
	if w == nil || len(bars) == 0 {
		return PersistResult{}, nil
	}
	prepared, dropped := w.prepareBars(req, bars)
	if dropped > 0 {
		w.incSkipped()
	}
	if len(prepared) == 0 {
		return PersistResult{Skipped: true, Reason: "retention"}, nil
	}

	if err := w.store.UpsertBatch(ctx, candles.Timeframe1m, prepared); err != nil {
		return PersistResult{}, fmt.Errorf("writeback: upsert 1m bars: %w", err)
	}
	w.addBars(len(prepared))
	w.refreshCAGGs(ctx, prepared)

	return PersistResult{Persisted: true, Bars: len(prepared)}, nil
}

func (w *WriteBack) workerLoop() {
	defer w.wg.Done()
	for job := range w.queue {
		ctx, cancel := context.WithTimeout(context.Background(), w.persistTimeout)
		_, err := w.Persist(ctx, job.req, job.bars)
		cancel()
		if err != nil {
			w.logger.Warn("candle writeback persistence failed",
				slog.String("symbol", job.req.Symbol),
				slog.String("error", err.Error()),
			)
		}
	}
}

// prepareBars filters by SS-035 retention, normalizes raw 1m bars, sorts, and
// deduplicates by bucket_time (last wins). The returned dropped count reports
// retention-filtered bars so callers can record the skip metric.
func (w *WriteBack) prepareBars(req Request, bars []candles.Candle) ([]candles.Candle, int) {
	cutoff := w.now().UTC().Add(-w.retention)
	prepared := make([]candles.Candle, 0, len(bars))
	dropped := 0
	for _, bar := range bars {
		bucket := candles.Timeframe1m.Align(bar.BucketTime.UTC())
		if bucket.Before(cutoff) {
			dropped++
			continue
		}
		bar.StockID = req.StockID
		bar.BucketTime = bucket
		bar.IsAdjusted = false
		bar.IsFilled = false
		prepared = append(prepared, bar)
	}
	if len(prepared) == 0 {
		return nil, dropped
	}

	sort.SliceStable(prepared, func(i, j int) bool {
		return prepared[i].BucketTime.Before(prepared[j].BucketTime)
	})
	out := prepared[:0]
	for _, bar := range prepared {
		if len(out) > 0 && out[len(out)-1].BucketTime.Equal(bar.BucketTime) {
			out[len(out)-1] = bar
			continue
		}
		out = append(out, bar)
	}
	return out, dropped
}

var writebackViews = []struct {
	name string
	pad  time.Duration
}{
	{name: "candles_3m", pad: 3 * time.Minute},
	{name: "candles_5m", pad: 5 * time.Minute},
	{name: "candles_10m", pad: 10 * time.Minute},
	{name: "candles_15m", pad: 15 * time.Minute},
	{name: "candles_30m", pad: 30 * time.Minute},
	{name: "candles_1h", pad: time.Hour},
	{name: "candles_3h", pad: 3 * time.Hour},
	{name: "candles_1d", pad: 24 * time.Hour},
	{name: "candles_15d", pad: 15 * 24 * time.Hour},
	{name: "candles_1mo", pad: 31 * 24 * time.Hour},
	{name: "candles_6mo", pad: 184 * 24 * time.Hour},
	{name: "candles_1y", pad: 366 * 24 * time.Hour},
}

func (w *WriteBack) refreshCAGGs(ctx context.Context, bars []candles.Candle) {
	from := bars[0].BucketTime
	to := bars[len(bars)-1].BucketTime.Add(time.Minute)

	// TimescaleDB materializes whole buckets, so each view is refreshed with a
	// one-bucket guard band around the persisted window.

	for _, view := range writebackViews {
		if err := ctx.Err(); err != nil {
			w.logger.Warn("candle writeback refresh stopped",
				slog.String("error", err.Error()),
			)
			return
		}
		refreshFrom := from.Add(-view.pad)
		refreshTo := to.Add(view.pad)
		started := time.Now()
		query := fmt.Sprintf("CALL refresh_continuous_aggregate('%s', $1::timestamptz, $2::timestamptz)", view.name)
		_, err := w.db.Exec(ctx, query, refreshFrom, refreshTo)
		w.observeRefresh(time.Since(started))
		if err != nil {
			w.logger.Warn("candle writeback CAGG refresh failed",
				slog.String("view", view.name),
				slog.String("from", refreshFrom.Format(time.RFC3339)),
				slog.String("to", refreshTo.Format(time.RFC3339)),
				slog.String("error", err.Error()),
			)
		}
	}
}

func (w *WriteBack) addBars(n int) {
	if w.metrics != nil && w.metrics.CandlesWritebackBarsTotal != nil {
		w.metrics.CandlesWritebackBarsTotal.Add(float64(n))
	}
}

func (w *WriteBack) observeRefresh(d time.Duration) {
	if w.metrics != nil && w.metrics.CandlesWritebackRefreshSeconds != nil {
		w.metrics.CandlesWritebackRefreshSeconds.Observe(d.Seconds())
	}
}

func (w *WriteBack) incSkipped() {
	if w.metrics != nil && w.metrics.CandlesWritebackSkippedTotal != nil {
		w.metrics.CandlesWritebackSkippedTotal.Inc()
	}
}
