package writer

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/strategy-street/api/internal/marketdata/agg"
	"github.com/strategy-street/api/internal/store/candles"
)

const (
	defaultFlushInterval = 1 * time.Second
	defaultBatchSize     = 1000
	defaultQueueCap1s    = 4096
	defaultQueueCap1m    = 4096
	defaultFlushTimeout  = 10 * time.Second
)

var (
	// ErrInvalidConfig indicates missing required writer configuration.
	ErrInvalidConfig = errors.New("writer: invalid config")
	// ErrClosed indicates the writer has been shut down.
	ErrClosed = errors.New("writer: closed")
)

// Config configures a batched candle Writer.
type Config struct {
	Store           candles.CandleStore
	FlushInterval   time.Duration
	BatchSize       int
	QueueCapacity1s int
	QueueCapacity1m int
	UseCopyBatch    bool
	Logger          *slog.Logger
	Metrics         *Metrics
}

// Writer batches closed 1s and 1m bars and persists them via CandleStore.
// Under backpressure, 1s bars drop-oldest while 1m bars block and are never dropped.
type Writer struct {
	store         candles.CandleStore
	flushInterval time.Duration
	batchSize     int
	useCopyBatch  bool
	logger        *slog.Logger
	metrics       *Metrics

	q1s chan candles.Candle
	q1m chan candles.Candle

	lifecycleMu sync.Mutex
	started     bool
	stopCh      chan struct{}
	cancel      context.CancelFunc
	wg          sync.WaitGroup
}

// NewWriter validates cfg and returns a configured Writer.
func NewWriter(cfg Config) (*Writer, error) {
	if cfg.Store == nil {
		return nil, ErrInvalidConfig
	}
	flushInterval := cfg.FlushInterval
	if flushInterval <= 0 {
		flushInterval = defaultFlushInterval
	}
	batchSize := cfg.BatchSize
	if batchSize <= 0 {
		batchSize = defaultBatchSize
	}
	cap1s := cfg.QueueCapacity1s
	if cap1s <= 0 {
		cap1s = defaultQueueCap1s
	}
	cap1m := cfg.QueueCapacity1m
	if cap1m <= 0 {
		cap1m = defaultQueueCap1m
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	metrics := cfg.Metrics
	if metrics == nil {
		metrics = NewMetrics()
	}

	return &Writer{
		store:         cfg.Store,
		flushInterval: flushInterval,
		batchSize:     batchSize,
		useCopyBatch:  cfg.UseCopyBatch,
		logger:        logger,
		metrics:       metrics,
		q1s:           make(chan candles.Candle, cap1s),
		q1m:           make(chan candles.Candle, cap1m),
		stopCh:        make(chan struct{}),
	}, nil
}

// Metrics returns the writer's metrics collector.
func (w *Writer) Metrics() *Metrics {
	return w.metrics
}

// Start launches the background batch flush loop.
func (w *Writer) Start(ctx context.Context) {
	w.lifecycleMu.Lock()
	defer w.lifecycleMu.Unlock()
	if w.started {
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	w.cancel = cancel
	w.started = true
	w.wg.Add(1)
	go w.flushLoop(runCtx)
}

// Close stops accepting new bars, drains both queues, flushes remaining batches, and waits for exit.
func (w *Writer) Close() {
	w.lifecycleMu.Lock()
	select {
	case <-w.stopCh:
	default:
		close(w.stopCh)
	}
	cancel := w.cancel
	w.cancel = nil
	w.lifecycleMu.Unlock()

	if cancel != nil {
		cancel()
	}
	w.wg.Wait()
}

// Enqueue queues a closed bar for batched persistence.
// 1s bars shed oldest under backpressure; 1m bars block until space is available or Close is called.
// Non-writable timeframes (e.g. optional live 5m) are ignored.
func (w *Writer) Enqueue(bc agg.BarClosed) error {
	switch bc.TF {
	case candles.Timeframe1s:
		select {
		case <-w.stopCh:
			return ErrClosed
		default:
		}
		select {
		case w.q1s <- bc.Candle:
			w.metrics.QueueDepth1s.Store(int64(len(w.q1s)))
			return nil
		default:
			// Drop oldest 1s bar under backpressure.
			select {
			case <-w.q1s:
				w.metrics.Dropped1s.Add(1)
			default:
			}
			select {
			case w.q1s <- bc.Candle:
				w.metrics.QueueDepth1s.Store(int64(len(w.q1s)))
			default:
				w.metrics.Dropped1s.Add(1)
			}
			return nil
		}

	case candles.Timeframe1m:
		select {
		case w.q1m <- bc.Candle:
			w.metrics.QueueDepth1m.Store(int64(len(w.q1m)))
			return nil
		case <-w.stopCh:
			return ErrClosed
		}

	default:
		return nil
	}
}

func (w *Writer) flushLoop(ctx context.Context) {
	defer w.wg.Done()

	ticker := time.NewTicker(w.flushInterval)
	defer ticker.Stop()

	var pending1m []candles.Candle
	var pending1s []candles.Candle

	for {
		select {
		case c := <-w.q1m:
			pending1m = append(pending1m, c)
			w.metrics.QueueDepth1m.Store(int64(len(w.q1m)))
			if len(pending1m) >= w.batchSize {
				pending1m = w.flushSlice(ctx, candles.Timeframe1m, pending1m)
			}

		case c := <-w.q1s:
			pending1s = append(pending1s, c)
			w.metrics.QueueDepth1s.Store(int64(len(w.q1s)))
			if len(pending1s) >= w.batchSize {
				pending1s = w.flushSlice(ctx, candles.Timeframe1s, pending1s)
			}

		case <-ticker.C:
			pending1m = w.drainInto(w.q1m, pending1m)
			pending1s = w.drainInto(w.q1s, pending1s)
			w.metrics.QueueDepth1m.Store(int64(len(w.q1m)))
			w.metrics.QueueDepth1s.Store(int64(len(w.q1s)))

			if len(pending1m) > 0 {
				pending1m = w.flushSlice(ctx, candles.Timeframe1m, pending1m)
			}
			if len(pending1s) > 0 {
				pending1s = w.flushSlice(ctx, candles.Timeframe1s, pending1s)
			}

		case <-w.stopCh:
			w.drainAndFlushOnShutdown(pending1m, pending1s)
			return

		case <-ctx.Done():
			w.drainAndFlushOnShutdown(pending1m, pending1s)
			return
		}
	}
}

func (w *Writer) drainAndFlushOnShutdown(pending1m, pending1s []candles.Candle) {
	pending1m = w.drainInto(w.q1m, pending1m)
	pending1s = w.drainInto(w.q1s, pending1s)
	w.metrics.QueueDepth1m.Store(int64(len(w.q1m)))
	w.metrics.QueueDepth1s.Store(int64(len(w.q1s)))

	drainCtx, cancel := context.WithTimeout(context.Background(), defaultFlushTimeout)
	defer cancel()

	if len(pending1m) > 0 {
		_ = w.flushSlice(drainCtx, candles.Timeframe1m, pending1m)
	}
	if len(pending1s) > 0 {
		_ = w.flushSlice(drainCtx, candles.Timeframe1s, pending1s)
	}
}

func (w *Writer) drainInto(ch chan candles.Candle, dst []candles.Candle) []candles.Candle {
	for {
		select {
		case c := <-ch:
			dst = append(dst, c)
		default:
			return dst
		}
	}
}

func (w *Writer) flushSlice(ctx context.Context, tf candles.Timeframe, batch []candles.Candle) []candles.Candle {
	if len(batch) == 0 {
		return batch
	}
	flushCtx, cancel := context.WithTimeout(ctx, defaultFlushTimeout)
	defer cancel()

	start := time.Now()
	var err error
	if w.useCopyBatch {
		err = w.store.CopyBatch(flushCtx, tf, batch)
	} else {
		err = w.store.UpsertBatch(flushCtx, tf, batch)
	}
	w.metrics.observeFlush(time.Since(start))

	if err != nil {
		w.metrics.FlushErrors.Add(1)
		w.logger.Error("writer flush failed", "tf", tf, "count", len(batch), "error", err)
		// Retain 1m bars on failure so no 1m bar is lost during transient DB pauses.
		return batch
	}

	if tf == candles.Timeframe1m {
		w.metrics.Written1m.Add(int64(len(batch)))
	} else if tf == candles.Timeframe1s {
		w.metrics.Written1s.Add(int64(len(batch)))
	}
	return batch[:0]
}
