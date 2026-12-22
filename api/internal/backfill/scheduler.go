package backfill

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/strategy-street/api/internal/marketcal"
	"github.com/strategy-street/api/internal/marketdata/fetchflight"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/upstox/historical"
)

type inflightKey struct {
	stockID  int
	tf       candles.Timeframe
	fromUnix int64
	toUnix   int64
}

type inflightEntry struct {
	ready        chan struct{}
	err          error
	pending      bool
	jobID        int64
	barsFetched  atomic.Int64
	barsExpected atomic.Int64

	statusMu sync.Mutex
	status   JobStatus
}

func (e *inflightEntry) setStatus(st JobStatus) {
	e.statusMu.Lock()
	e.status = st
	e.statusMu.Unlock()
}

func (e *inflightEntry) getStatus() JobStatus {
	e.statusMu.Lock()
	st := e.status
	e.statusMu.Unlock()
	return st
}

// Scheduler coordinates gap detection, durable job claiming across 2 workers,
// in-flight deduplication, circuit breaking, and progress event publishing.
type Scheduler struct {
	cfg     Config
	planner GapPlanner
	repo    JobStore
	store   candles.CandleStore
	hist    historical.Client
	cal     *marketcal.Calendar
	logger  *slog.Logger
	metrics *Metrics
	now     func() time.Time

	fetchGroup *fetchflight.Group

	inflightMu sync.Mutex
	inflight   map[inflightKey]*inflightEntry

	cbMu                sync.Mutex
	consecutiveFailures int
	circuitOpenUntil    time.Time

	subsMu  sync.Mutex
	subs    map[uint64]chan ProgressEvent
	nextSub uint64

	notifyCh  chan struct{}
	stopCh    chan struct{}
	startOnce sync.Once
	stopOnce  sync.Once
	wg        sync.WaitGroup
}

var _ Service = (*Scheduler)(nil)

// NewScheduler constructs a backfill Scheduler from cfg.
func NewScheduler(cfg Config) (*Scheduler, error) {
	if cfg.CandleStore == nil {
		return nil, fmt.Errorf("backfill: CandleStore is required")
	}
	if cfg.Historical == nil {
		return nil, fmt.Errorf("backfill: Historical client is required")
	}
	planner := cfg.Planner
	if planner == nil {
		if cfg.DB == nil {
			return nil, fmt.Errorf("backfill: DB or Planner is required")
		}
		planner = NewSQLPlanner(cfg.DB)
	}
	repo := cfg.Repo
	if repo == nil {
		if cfg.DB == nil {
			return nil, fmt.Errorf("backfill: DB or Repo is required")
		}
		repo = NewJobRepository(cfg.DB)
	}

	if cfg.Workers <= 0 {
		cfg.Workers = defaultWorkers
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = defaultPollInterval
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = defaultMaxAttempts
	}
	if cfg.BaseBackoff <= 0 {
		cfg.BaseBackoff = defaultBaseBackoff
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = defaultMaxBackoff
	}
	if cfg.CircuitFailureThreshold <= 0 {
		cfg.CircuitFailureThreshold = defaultCircuitFailureThreshold
	}
	if cfg.CircuitOpenDuration <= 0 {
		cfg.CircuitOpenDuration = defaultCircuitOpenDuration
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Metrics == nil {
		cfg.Metrics = NewMetrics()
	}
	if cfg.Calendar == nil {
		cfg.Calendar = marketcal.NewDefaultCalendar()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.FetchGroup == nil {
		cfg.FetchGroup = fetchflight.New()
	}

	return &Scheduler{
		cfg:        cfg,
		planner:    planner,
		repo:       repo,
		store:      cfg.CandleStore,
		hist:       cfg.Historical,
		cal:        cfg.Calendar,
		logger:     cfg.Logger,
		metrics:    cfg.Metrics,
		now:        cfg.Now,
		fetchGroup: cfg.FetchGroup,
		inflight:   make(map[inflightKey]*inflightEntry),
		subs:       make(map[uint64]chan ProgressEvent),
		notifyCh:   make(chan struct{}, 16),
		stopCh:     make(chan struct{}),
	}, nil
}

// Metrics returns the Scheduler's metrics collector.
func (s *Scheduler) Metrics() *Metrics {
	return s.metrics
}

// Subscribe registers a non-blocking progress event subscriber.
// Call the returned unsubscribe function when done.
func (s *Scheduler) Subscribe() (<-chan ProgressEvent, func()) {
	ch := make(chan ProgressEvent, progressChannelBuffer)
	s.subsMu.Lock()
	id := s.nextSub
	s.nextSub++
	s.subs[id] = ch
	s.subsMu.Unlock()

	return ch, func() {
		s.subsMu.Lock()
		if existing, ok := s.subs[id]; ok {
			delete(s.subs, id)
			close(existing)
		}
		s.subsMu.Unlock()
	}
}

func (s *Scheduler) publishProgress(ev ProgressEvent) {
	if s.cfg.OnProgress != nil {
		s.cfg.OnProgress(ev)
	}
	s.subsMu.Lock()
	for _, ch := range s.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	s.subsMu.Unlock()
}

// Plan delegates gap detection to the configured GapPlanner.
func (s *Scheduler) Plan(ctx context.Context, stockID int, tf candles.Timeframe, from, to time.Time) ([]Gap, error) {
	return s.planner.Plan(ctx, stockID, tf, from, to)
}

type exhaustedFailureChecker interface {
	HasExhaustedFailure(ctx context.Context, stockID int, tf candles.Timeframe, from, to time.Time, maxAttempts int) (string, bool, error)
}

type floorPlanner interface {
	DataFloor(ctx context.Context, stockID int, from, to time.Time) (*time.Time, error)
}

// DataFloor returns the earliest vendor-available bar known for stockID in [from, to].
func (s *Scheduler) DataFloor(ctx context.Context, stockID int, from, to time.Time) (*time.Time, error) {
	fp, ok := s.planner.(floorPlanner)
	if !ok {
		return nil, nil
	}
	return fp.DataFloor(ctx, stockID, from, to)
}

// EnsureFresh checks for missing candles in [from, to] and enqueues a deduplicated background job if needed.
func (s *Scheduler) EnsureFresh(
	ctx context.Context,
	stockID int,
	instrumentKey string,
	tf candles.Timeframe,
	from, to time.Time,
	p historical.Priority,
) (EnsureResult, error) {
	if tf == candles.Timeframe1s {
		return EnsureResult{}, ErrNotBackfillable
	}
	if _, err := tf.TableName(); err != nil {
		return EnsureResult{}, err
	}
	if stockID <= 0 {
		return EnsureResult{}, fmt.Errorf("backfill: stock_id must be positive, got %d", stockID)
	}
	if instrumentKey == "" {
		return EnsureResult{}, fmt.Errorf("backfill: instrument_key is required")
	}
	if from.IsZero() || to.IsZero() || from.After(to) {
		return EnsureResult{}, fmt.Errorf("backfill: invalid range [%s, %s]", from.Format(time.RFC3339), to.Format(time.RFC3339))
	}

	key := inflightKey{
		stockID:  stockID,
		tf:       tf,
		fromUnix: from.UTC().UnixNano(),
		toUnix:   to.UTC().UnixNano(),
	}

	s.inflightMu.Lock()
	if existing, ok := s.inflight[key]; ok {
		s.inflightMu.Unlock()
		select {
		case <-existing.ready:
		case <-ctx.Done():
			return EnsureResult{}, ctx.Err()
		}
		if existing.err != nil {
			return EnsureResult{}, existing.err
		}
		if !existing.pending {
			return EnsureResult{
				BackfillPending: false,
				Status:          JobStatusCompleted,
			}, nil
		}
		return EnsureResult{
			JobID:           existing.jobID,
			BackfillPending: true,
			BarsFetched:     existing.barsFetched.Load(),
			BarsExpected:    existing.barsExpected.Load(),
			Status:          existing.getStatus(),
		}, nil
	}

	entry := &inflightEntry{
		ready:  make(chan struct{}),
		status: JobStatusPending,
	}
	s.inflight[key] = entry
	s.inflightMu.Unlock()

	gaps, err := s.Plan(ctx, stockID, tf, from, to)
	if err != nil {
		s.clearInflightIfSame(key, entry)
		entry.err = err
		close(entry.ready)
		return EnsureResult{}, err
	}

	if len(gaps) == 0 {
		s.clearInflightIfSame(key, entry)
		entry.pending = false
		entry.setStatus(JobStatusCompleted)
		close(entry.ready)
		return EnsureResult{
			BackfillPending: false,
			Status:          JobStatusCompleted,
		}, nil
	}

	if checker, ok := s.repo.(exhaustedFailureChecker); ok {
		reason, exhausted, checkErr := checker.HasExhaustedFailure(ctx, stockID, tf, from, to, s.cfg.MaxAttempts)
		if checkErr != nil {
			s.logger.Warn("failed to check exhausted backfill failures", "stock_id", stockID, "err", checkErr)
		} else if exhausted {
			if existing, rerr := s.store.Range(ctx, stockID, tf, from, to); rerr == nil && len(existing) > 0 {
				s.clearInflightIfSame(key, entry)
				entry.pending = false
				entry.setStatus(JobStatusCompleted)
				close(entry.ready)
				return EnsureResult{BackfillPending: false, Status: JobStatusCompleted}, nil
			}
			s.clearInflightIfSame(key, entry)
			entry.err = fmt.Errorf("%w: %s", ErrDataUnavailable, reason)
			close(entry.ready)
			return EnsureResult{}, entry.err
		}
	}

	barsExpected := estimateExpectedBars(s.cal, gaps)
	job, created, err := s.repo.Enqueue(ctx, stockID, instrumentKey, tf, from, to, p, barsExpected)
	if err != nil {
		s.clearInflightIfSame(key, entry)
		entry.err = err
		close(entry.ready)
		return EnsureResult{}, err
	}

	if created {
		s.metrics.IncJobStatus(JobStatusPending)
	}

	entry.jobID = job.ID
	entry.pending = true
	entry.barsFetched.Store(job.BarsFetched)
	entry.barsExpected.Store(job.BarsExpected)
	entry.setStatus(job.Status)
	close(entry.ready)

	s.wakeWorkers()

	return EnsureResult{
		JobID:           job.ID,
		BackfillPending: true,
		BarsFetched:     job.BarsFetched,
		BarsExpected:    job.BarsExpected,
		Status:          job.Status,
		Gaps:            gaps,
	}, nil
}

// Run synchronously fetches and stores the provided gaps for stockID/tf.
func (s *Scheduler) Run(
	ctx context.Context,
	stockID int,
	instrumentKey string,
	tf candles.Timeframe,
	gaps []Gap,
	p historical.Priority,
) error {
	if tf == candles.Timeframe1s {
		return ErrNotBackfillable
	}
	if _, err := tf.TableName(); err != nil {
		return err
	}
	if stockID <= 0 {
		return fmt.Errorf("backfill: stock_id must be positive, got %d", stockID)
	}
	if instrumentKey == "" {
		return fmt.Errorf("backfill: instrument_key is required")
	}
	if len(gaps) == 0 {
		return nil
	}

	for _, g := range gaps {
		if _, _, err := s.fetchAndStoreGap(ctx, stockID, instrumentKey, g, p); err != nil {
			return err
		}
	}
	return nil
}

// Start resumes any interrupted 'running' jobs and launches the worker goroutines.
func (s *Scheduler) Start(ctx context.Context) {
	s.startOnce.Do(func() {
		resumed, err := s.repo.ResumeRunning(ctx, s.now())
		if err != nil {
			s.logger.Warn("failed to resume running backfill jobs on startup", "err", err)
		} else if len(resumed) > 0 {
			s.logger.Info("resumed interrupted backfill jobs", "count", len(resumed))
			s.inflightMu.Lock()
			for _, job := range resumed {
				key := inflightKey{
					stockID:  job.StockID,
					tf:       job.Timeframe,
					fromUnix: job.From.UTC().UnixNano(),
					toUnix:   job.To.UTC().UnixNano(),
				}
				if _, exists := s.inflight[key]; !exists {
					entry := &inflightEntry{
						ready:   make(chan struct{}),
						pending: true,
						jobID:   job.ID,
						status:  JobStatusPending,
					}
					entry.barsFetched.Store(job.BarsFetched)
					entry.barsExpected.Store(job.BarsExpected)
					close(entry.ready)
					s.inflight[key] = entry
				}
			}
			s.inflightMu.Unlock()
		}

		for i := 0; i < s.cfg.Workers; i++ {
			s.wg.Add(1)
			go s.workerLoop(ctx)
		}
	})
}

// Close stops all worker goroutines and waits for them to exit.
func (s *Scheduler) Close() error {
	s.stopOnce.Do(func() {
		close(s.stopCh)
		s.wg.Wait()

		s.subsMu.Lock()
		for id, ch := range s.subs {
			delete(s.subs, id)
			close(ch)
		}
		s.subsMu.Unlock()
	})
	return nil
}

func (s *Scheduler) workerLoop(ctx context.Context) {
	defer s.wg.Done()

	for {
		select {
		case <-s.stopCh:
			return
		case <-ctx.Done():
			return
		default:
		}

		if wait, open := s.circuitWait(); open {
			timer := time.NewTimer(wait)
			select {
			case <-s.stopCh:
				timer.Stop()
				return
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}

		job, err := s.repo.ClaimNext(ctx, s.now())
		if err != nil {
			s.logger.Warn("failed to claim backfill job", "err", err)
			s.waitPoll(ctx)
			continue
		}
		if job == nil {
			s.waitPoll(ctx)
			continue
		}

		s.processJob(ctx, job)
	}
}

func (s *Scheduler) waitPoll(ctx context.Context) {
	timer := time.NewTimer(s.cfg.PollInterval)
	defer timer.Stop()
	select {
	case <-s.stopCh:
	case <-ctx.Done():
	case <-s.notifyCh:
	case <-timer.C:
	}
}

func (s *Scheduler) wakeWorkers() {
	select {
	case s.notifyCh <- struct{}{}:
	default:
	}
}

func (s *Scheduler) processJob(ctx context.Context, job *Job) {
	s.metrics.IncJobStatus(JobStatusRunning)

	key := inflightKey{
		stockID:  job.StockID,
		tf:       job.Timeframe,
		fromUnix: job.From.UTC().UnixNano(),
		toUnix:   job.To.UTC().UnixNano(),
	}

	s.inflightMu.Lock()
	entry := s.inflight[key]
	s.inflightMu.Unlock()

	if entry != nil {
		entry.setStatus(JobStatusRunning)
	}

	jobCtx, cancel := context.WithTimeout(ctx, defaultJobTimeout)
	defer cancel()

	gaps, err := s.Plan(jobCtx, job.StockID, job.Timeframe, job.From, job.To)
	if err != nil {
		s.handleJobFailure(ctx, job, entry, key, err)
		return
	}

	if len(gaps) == 0 {
		// The job exists because coverage was incomplete, so the raw 1m data may
		// already be present while the derived timeframe was never materialized.
		if err := s.RefreshCAGGs(jobCtx, job.Timeframe, job.From, job.To); err != nil {
			s.handleJobFailure(ctx, job, entry, key, err)
			return
		}
		if err := s.repo.MarkCompleted(ctx, job.ID, job.BarsFetched, job.EarliestAvailableAt); err != nil {
			s.logger.Warn("failed to mark empty backfill job completed", "job_id", job.ID, "err", err)
			return
		}
		s.metrics.IncJobStatus(JobStatusCompleted)
		if entry != nil {
			entry.setStatus(JobStatusCompleted)
		}
		s.clearInflight(key)
		s.publishProgress(ProgressEvent{
			JobID:        job.ID,
			StockID:      job.StockID,
			Timeframe:    job.Timeframe,
			BarsFetched:  job.BarsFetched,
			BarsExpected: job.BarsExpected,
			Status:       JobStatusCompleted,
		})
		return
	}

	totalBars := job.BarsFetched
	var earliest *time.Time
	if job.EarliestAvailableAt != nil {
		t := job.EarliestAvailableAt.UTC()
		earliest = &t
	}

	for _, g := range gaps {
		select {
		case <-s.stopCh:
			return
		case <-ctx.Done():
			return
		default:
		}

		written, gapEarliest, err := s.fetchAndStoreGap(jobCtx, job.StockID, job.InstrumentKey, g, job.Priority)
		if err != nil {
			s.handleJobFailure(ctx, job, entry, key, err)
			return
		}

		totalBars += written
		if gapEarliest != nil && (earliest == nil || gapEarliest.Before(*earliest)) {
			t := gapEarliest.UTC()
			earliest = &t
		}

		if entry != nil {
			entry.barsFetched.Store(totalBars)
		}
		if err := s.repo.UpdateProgress(ctx, job.ID, totalBars, job.BarsExpected, earliest); err != nil {
			s.logger.Warn("failed to update backfill job progress", "job_id", job.ID, "err", err)
		}
		s.publishProgress(ProgressEvent{
			JobID:        job.ID,
			StockID:      job.StockID,
			Timeframe:    job.Timeframe,
			BarsFetched:  totalBars,
			BarsExpected: job.BarsExpected,
			Status:       JobStatusRunning,
		})
	}

	if totalBars == 0 {
		s.handleJobFailure(ctx, job, entry, key, fmt.Errorf("%w: no bars returned for stock %d in [%s, %s]", ErrDataUnavailable, job.StockID, job.From.Format(time.RFC3339), job.To.Format(time.RFC3339)))
		return
	}

	// Make the written 1m bars visible through the requested timeframe.
	if err := s.RefreshCAGGs(jobCtx, job.Timeframe, job.From, job.To); err != nil {
		s.handleJobFailure(ctx, job, entry, key, err)
		return
	}

	if err := s.repo.MarkCompleted(ctx, job.ID, totalBars, earliest); err != nil {
		s.logger.Warn("failed to mark backfill job completed", "job_id", job.ID, "err", err)
		return
	}
	s.metrics.IncJobStatus(JobStatusCompleted)
	if entry != nil {
		entry.barsFetched.Store(totalBars)
		entry.setStatus(JobStatusCompleted)
	}
	s.clearInflight(key)
	s.publishProgress(ProgressEvent{
		JobID:        job.ID,
		StockID:      job.StockID,
		Timeframe:    job.Timeframe,
		BarsFetched:  totalBars,
		BarsExpected: job.BarsExpected,
		Status:       JobStatusCompleted,
	})
}

func (s *Scheduler) handleJobFailure(ctx context.Context, job *Job, entry *inflightEntry, key inflightKey, err error) {
	retryable := job.Attempts < s.cfg.MaxAttempts
	backoff := BackoffDuration(job.Attempts, s.cfg.BaseBackoff, s.cfg.MaxBackoff)
	nextRunAt := s.now().Add(backoff)

	if markErr := s.repo.MarkFailed(ctx, job.ID, err.Error(), retryable, nextRunAt); markErr != nil {
		s.logger.Warn("failed to record backfill job failure", "job_id", job.ID, "err", markErr)
		return
	}

	if retryable {
		if entry != nil {
			entry.setStatus(JobStatusPending)
		}
		return
	}

	s.metrics.IncJobStatus(JobStatusFailed)
	if entry != nil {
		entry.setStatus(JobStatusFailed)
	}
	s.clearInflight(key)
	s.publishProgress(ProgressEvent{
		JobID:        job.ID,
		StockID:      job.StockID,
		Timeframe:    job.Timeframe,
		BarsFetched:  job.BarsFetched,
		BarsExpected: job.BarsExpected,
		Status:       JobStatusFailed,
	})
}

func (s *Scheduler) fetchAndStoreGap(
	ctx context.Context,
	stockID int,
	instrumentKey string,
	g Gap,
	p historical.Priority,
) (int64, *time.Time, error) {
	if _, open := s.circuitWait(); open {
		return 0, nil, ErrCircuitOpen
	}

	fetch := func() ([]candles.Candle, error) {
		return s.hist.Fetch(ctx, instrumentKey, candles.Timeframe1m, g.From, g.To, p)
	}
	var (
		bars []candles.Candle
		err  error
	)
	if s.fetchGroup != nil {
		bars, err = s.fetchGroup.Do(
			ctx,
			fetchflight.NewKey(stockID, candles.Timeframe1m, g.From, g.To),
			fetch,
		)
	} else {
		bars, err = fetch()
	}
	if err != nil {
		s.recordCircuitFailure(err)
		return 0, nil, fmt.Errorf("backfill: fetch %s [%s, %s]: %w", instrumentKey, g.From.Format(time.RFC3339), g.To.Format(time.RFC3339), err)
	}
	s.recordCircuitSuccess()

	var earliest *time.Time
	if len(bars) > 0 {
		normalized := make([]candles.Candle, 0, len(bars))
		for _, b := range bars {
			b.StockID = stockID
			b.BucketTime = candles.Timeframe1m.Align(b.BucketTime.UTC())
			b.IsAdjusted = false
			b.IsFilled = false
			if earliest == nil || b.BucketTime.Before(*earliest) {
				t := b.BucketTime
				earliest = &t
			}
			normalized = append(normalized, b)
		}
		if err := s.store.UpsertBatch(ctx, candles.Timeframe1m, normalized); err != nil {
			return 0, nil, fmt.Errorf("backfill: store 1m bars for stock %d: %w", stockID, err)
		}
		s.metrics.AddBarsWritten(int64(len(normalized)))
	}

	s.metrics.AddGapsFilled(1)
	return int64(len(bars)), earliest, nil
}

func (s *Scheduler) circuitWait() (time.Duration, bool) {
	now := s.now()
	s.cbMu.Lock()
	defer s.cbMu.Unlock()

	if s.circuitOpenUntil.IsZero() {
		return 0, false
	}
	if now.Before(s.circuitOpenUntil) {
		return s.circuitOpenUntil.Sub(now), true
	}
	s.circuitOpenUntil = time.Time{}
	return 0, false
}

func (s *Scheduler) recordCircuitFailure(err error) {
	now := s.now()
	s.cbMu.Lock()
	s.consecutiveFailures++
	failures := s.consecutiveFailures
	tripped := false
	if failures >= s.cfg.CircuitFailureThreshold {
		s.circuitOpenUntil = now.Add(s.cfg.CircuitOpenDuration)
		s.consecutiveFailures = 0
		tripped = true
	}
	s.cbMu.Unlock()

	if tripped {
		s.metrics.IncCircuitOpen()
		s.logger.Warn("backfill circuit breaker opened",
			"consecutive_failures", failures,
			"open_duration", s.cfg.CircuitOpenDuration,
			"last_err", err,
		)
	}
}

func (s *Scheduler) recordCircuitSuccess() {
	s.cbMu.Lock()
	s.consecutiveFailures = 0
	s.circuitOpenUntil = time.Time{}
	s.cbMu.Unlock()
}

// CircuitAllow reports whether the shared vendor circuit is currently closed.
func (s *Scheduler) CircuitAllow() bool {
	if s == nil {
		return true
	}
	_, open := s.circuitWait()
	return !open
}

// CircuitRecordSuccess resets the shared vendor circuit breaker.
func (s *Scheduler) CircuitRecordSuccess() {
	if s == nil {
		return
	}
	s.recordCircuitSuccess()
}

// CircuitRecordFailure records a vendor failure against the shared circuit.
func (s *Scheduler) CircuitRecordFailure(err error) {
	if s == nil {
		return
	}
	s.recordCircuitFailure(err)
}

func (s *Scheduler) clearInflight(key inflightKey) {
	s.inflightMu.Lock()
	delete(s.inflight, key)
	s.inflightMu.Unlock()
}

func (s *Scheduler) clearInflightIfSame(key inflightKey, entry *inflightEntry) {
	s.inflightMu.Lock()
	if cur, ok := s.inflight[key]; ok && cur == entry {
		delete(s.inflight, key)
	}
	s.inflightMu.Unlock()
}

func estimateExpectedBars(cal *marketcal.Calendar, gaps []Gap) int64 {
	var total int64
	for _, g := range gaps {
		days := cal.TradingDays(g.From, g.To)
		for _, day := range days {
			open, closeTime, ok := cal.Session(day)
			if !ok {
				continue
			}
			winFrom := g.From
			if open.After(winFrom) {
				winFrom = open
			}
			lastBar := closeTime.Add(-time.Minute)
			winTo := g.To
			if lastBar.Before(winTo) {
				winTo = lastBar
			}
			if !winTo.Before(winFrom) {
				mins := int64(winTo.Sub(winFrom)/time.Minute) + 1
				total += mins
			}
		}
	}
	return total
}
