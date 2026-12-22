package backtest

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/strategy-street/api/internal/httpapi/ws"
	"github.com/strategy-street/api/internal/queue"
	"github.com/strategy-street/api/internal/store/backtestresults"
	"github.com/strategy-street/api/internal/store/backtests"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/store/metadata"
	"github.com/strategy-street/api/internal/store/strategies"
)

const (
	defaultCoverageThreshold = 0.80
	defaultFlushInterval     = 5 * time.Second
	defaultBroadcastInterval = 1 * time.Second
	defaultStaleHeartbeatAge = 30 * time.Second
	defaultDBPoolLimit       = 8
	enqueueWorkers           = 8
	failureAbortThreshold    = 0.20
)

type activeRunHandle struct {
	cancelOnce sync.Once
	cancelCh   chan struct{}
}

func newActiveRunHandle() *activeRunHandle {
	return &activeRunHandle{cancelCh: make(chan struct{})}
}

func (h *activeRunHandle) triggerCancel() {
	h.cancelOnce.Do(func() {
		close(h.cancelCh)
	})
}

// Orchestrator manages backtest run creation, fan-out, progress aggregation, cancellation, and recovery.
type Orchestrator struct {
	runs              backtests.Store
	results           backtestresults.Store
	scorer            RunScorer
	strategies        StrategyVersionStore
	universe          UniverseStore
	candles           CandleCoverageStore
	planner           GapPlanner
	backfill          BackfillEnqueuer
	queue             queue.Queue
	counters          CounterStore
	broadcaster       ProgressBroadcaster
	coverageThreshold float64
	flushInterval     time.Duration
	broadcastInterval time.Duration
	staleHeartbeatAge time.Duration
	defaultDBPoolSize int

	baseCtx    context.Context
	baseCancel context.CancelFunc
	wg         sync.WaitGroup

	mu         sync.Mutex
	activeRuns map[string]*activeRunHandle
}

// NewOrchestrator constructs an Orchestrator with sensible defaults.
func NewOrchestrator(cfg Config) (*Orchestrator, error) {
	if cfg.Runs == nil {
		return nil, errors.New("backtest: runs store is required")
	}
	if cfg.Strategies == nil {
		return nil, errors.New("backtest: strategy version store is required")
	}
	if cfg.Universe == nil {
		return nil, errors.New("backtest: universe store is required")
	}
	if cfg.Queue == nil {
		return nil, errors.New("backtest: queue is required")
	}

	covThresh := cfg.CoverageThreshold
	if covThresh <= 0 || covThresh > 1 {
		covThresh = defaultCoverageThreshold
	}
	flushInt := cfg.FlushInterval
	if flushInt <= 0 {
		flushInt = defaultFlushInterval
	}
	bcastInt := cfg.BroadcastInterval
	if bcastInt <= 0 {
		bcastInt = defaultBroadcastInterval
	}
	staleAge := cfg.StaleHeartbeatAge
	if staleAge <= 0 {
		staleAge = defaultStaleHeartbeatAge
	}
	dbPoolLimit := cfg.DefaultDBPoolSize
	if dbPoolLimit <= 0 {
		dbPoolLimit = defaultDBPoolLimit
	}

	baseCtx, baseCancel := context.WithCancel(context.Background())
	return &Orchestrator{
		runs:              cfg.Runs,
		results:           cfg.Results,
		scorer:            cfg.Scorer,
		strategies:        cfg.Strategies,
		universe:          cfg.Universe,
		candles:           cfg.Candles,
		planner:           cfg.Planner,
		backfill:          cfg.Backfill,
		queue:             cfg.Queue,
		counters:          cfg.Counters,
		broadcaster:       cfg.Broadcaster,
		coverageThreshold: covThresh,
		flushInterval:     flushInt,
		broadcastInterval: bcastInt,
		staleHeartbeatAge: staleAge,
		defaultDBPoolSize: dbPoolLimit,
		baseCtx:           baseCtx,
		baseCancel:        baseCancel,
		activeRuns:        make(map[string]*activeRunHandle),
	}, nil
}

// Close gracefully stops background run monitors without marking runs cancelled.
func (o *Orchestrator) Close() {
	o.baseCancel()
	o.wg.Wait()
}

// RecoverStaleRuns marks RUNNING runs with stale heartbeats as FAILED on boot.
func (o *Orchestrator) RecoverStaleRuns(ctx context.Context) ([]string, error) {
	now := time.Now().UTC()
	staleBefore := now.Add(-o.staleHeartbeatAge)
	ids, err := o.runs.RecoverStaleRuns(ctx, staleBefore, now)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		_ = o.queue.Cancel(ctx, id)
	}
	return ids, nil
}

// StartRun validates inputs, checks coverage, creates the run, enqueues jobs, and starts progress monitoring.
func (o *Orchestrator) StartRun(ctx context.Context, req StartRunRequest) (*StartRunResponse, error) {
	if strings.TrimSpace(req.StrategyVersionID) == "" {
		return nil, fmt.Errorf("%w: strategy_version_id is required", ErrInvalidRequest)
	}
	tf, err := candles.ParseTimeframe(req.Timeframe)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRequest, err)
	}
	dataSource, err := NormalizeDataSource(req.DataSource)
	if err != nil {
		return nil, err
	}
	engine, err := NormalizeEngine(req.Engine)
	if err != nil {
		return nil, err
	}
	if engine == EngineZipline {
		switch string(tf) {
		case "1s", "1d", "15d", "1mo", "6mo", "1y":
			return nil, fmt.Errorf(
				"%w: zipline engine supports intraday 1m-3h timeframes",
				ErrInvalidRequest,
			)
		}
	}
	if req.From.IsZero() || req.To.IsZero() || !req.From.Before(req.To) {
		return nil, fmt.Errorf("%w: from must be strictly before to", ErrInvalidRequest)
	}

	if req.ReuseCompleted {
		existing, err := o.runs.FindCompletedRun(ctx, req.StrategyVersionID, string(tf), req.From, req.To)
		if err == nil && existing != nil {
			return &StartRunResponse{
				RunID:      existing.ID,
				TotalJobs:  existing.TotalStocks,
				Status:     existing.Status,
				Reused:     true,
				DataSource: dataSource,
			}, nil
		}
		if err != nil && !errors.Is(err, backtests.ErrNotFound) {
			return nil, err
		}
	}

	version, err := o.strategies.GetVersion(ctx, req.UserID, req.StrategyVersionID)
	if err != nil {
		if errors.Is(err, strategies.ErrNotFound) {
			return nil, ErrVersionNotFound
		}
		return nil, fmt.Errorf("fetch strategy version: %w", err)
	}

	stocks, err := o.universe.ResolveActiveUniverse(ctx, req.SectorIDs, req.Symbols)
	if err != nil {
		return nil, fmt.Errorf("resolve universe: %w", err)
	}
	if len(stocks) == 0 {
		return nil, ErrEmptyUniverse
	}

	underCovered, err := o.checkCoverage(ctx, stocks, tf, req.From, req.To, dataSource)
	if err != nil {
		return nil, err
	}

	portfolioParams, err := NormalizePortfolioParams(PortfolioParams{
		Mode:         req.Mode,
		Capital:      req.Capital,
		MaxPositions: req.MaxPositions,
		Allocation:   req.Allocation,
	})
	if err != nil {
		return nil, err
	}

	mergedParams := make(map[string]any, len(version.Parameters)+len(req.Params)+6)
	maps.Copy(mergedParams, version.Parameters)
	maps.Copy(mergedParams, req.Params)
	maps.Copy(mergedParams, portfolioParams)
	mergedParams["data_source"] = dataSource
	mergedParams["engine"] = engine
	if ref := strings.TrimSpace(req.ModelVersion); ref != "" {
		mergedParams["model_version"] = ref
	}
	if req.RLWeight != nil {
		mergedParams["rl_weight"] = *req.RLWeight
	}
	if req.RLLearning != nil {
		mergedParams["rl_learning"] = *req.RLLearning
	}
	if _, ok := mergedParams["db_pool_limit"]; !ok {
		mergedParams["db_pool_limit"] = o.defaultDBPoolSize
	}

	run, err := o.runs.CreateRun(ctx, &backtests.Run{
		UserID:            req.UserID,
		StrategyVersionID: version.ID,
		Timeframe:         string(tf),
		From:              req.From.UTC(),
		To:                req.To.UTC(),
		UniverseFilter: backtests.UniverseFilter{
			SectorIDs: req.SectorIDs,
			Symbols:   req.Symbols,
		},
		Status:            backtests.StatusQueued,
		TotalStocks:       len(stocks),
		Params:            mergedParams,
		RulesVersion:      version.RulesVersion,
		CostConfigVersion: "v1",
	})
	if err != nil {
		return nil, fmt.Errorf("create backtest run: %w", err)
	}

	if o.counters != nil {
		if err := o.counters.InitRun(ctx, run.ID, len(stocks)); err != nil {
			return nil, fmt.Errorf("init run counters: %w", err)
		}
	}

	if err := o.enqueueAll(ctx, run, &version, stocks, mergedParams); err != nil {
		_ = o.queue.Cancel(context.Background(), run.ID)
		_ = o.runs.MarkTerminal(context.Background(), run.ID, backtests.StatusFailed, 0, 0, err.Error(), time.Now().UTC())
		return nil, fmt.Errorf("enqueue backtest jobs: %w", err)
	}

	handle := newActiveRunHandle()
	o.mu.Lock()
	o.activeRuns[run.ID] = handle
	o.mu.Unlock()

	o.wg.Add(1)
	go o.monitorRun(run.ID, len(stocks), req.AllowPartial, handle)

	return &StartRunResponse{
		RunID:        run.ID,
		TotalJobs:    len(stocks),
		Status:       run.Status,
		DataSource:   dataSource,
		UnderCovered: underCovered,
	}, nil
}

func (o *Orchestrator) enqueueAll(
	ctx context.Context,
	run *backtests.Run,
	version *strategies.StrategyVersion,
	stocks []*metadata.Stock,
	params map[string]any,
) error {
	jobsCh := make(chan *metadata.Stock, len(stocks))
	for _, st := range stocks {
		jobsCh <- st
	}
	close(jobsCh)

	workers := enqueueWorkers
	if len(stocks) < workers {
		workers = len(stocks)
	}

	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	fromStr := run.From.UTC().Format(time.RFC3339)
	toStr := run.To.UTC().Format(time.RFC3339)
	total := int32(len(stocks))
	dataSource, _ := params["data_source"].(string)
	if dataSource == "" {
		dataSource = DataSourceSmart
	}

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for st := range jobsCh {
				if ctx.Err() != nil {
					errCh <- ctx.Err()
					return
				}
				job := queue.BacktestJob{
					JobID:             run.ID + ":" + strconv.FormatInt(st.ID, 10),
					RunID:             run.ID,
					StrategyVersionID: version.ID,
					StrategyID:        version.StrategyID,
					SourceRef:         version.ASTHash,
					StockID:           st.ID,
					Symbol:            st.Symbol,
					Timeframe:         run.Timeframe,
					From:              fromStr,
					To:                toStr,
					Params:            params,
					CostConfigVersion: run.CostConfigVersion,
					DataSource:        dataSource,
					Limits: queue.JobLimits{
						// Cold 1m backtests may poll the API for a backfill and
						// then run over up to 5 years (~470k 1m bars).
						TimeoutSeconds: 600,
						MemoryMB:       512,
						MaxBars:        750_000,
					},
					StocksTotal: total,
				}
				if err := o.queue.Enqueue(ctx, job); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		if err != nil {
			return err
		}
	}
	return nil
}

// GetRun returns the run status, combining Postgres metadata with hot-path Redis counters.
func (o *Orchestrator) GetRun(ctx context.Context, runID string) (*RunStatusResponse, error) {
	run, err := o.runs.GetRun(ctx, runID)
	if err != nil {
		return nil, err
	}

	if !run.Status.IsTerminal() && o.counters != nil {
		if comp, fail, found, err := o.counters.GetCounters(ctx, runID); err == nil && found {
			if comp > run.CompletedStocks {
				run.CompletedStocks = comp
			}
			if fail > run.FailedStocks {
				run.FailedStocks = fail
			}
		}
	}

	if run.CompletedStocks > run.TotalStocks {
		run.CompletedStocks = run.TotalStocks
	}
	if run.FailedStocks > run.TotalStocks {
		run.FailedStocks = run.TotalStocks
	}

	done := run.CompletedStocks + run.FailedStocks
	if done > run.TotalStocks {
		done = run.TotalStocks
	}

	var pct float64
	if run.Status.IsTerminal() {
		pct = 100
	} else if run.TotalStocks > 0 {
		pct = float64(done) * 100.0 / float64(run.TotalStocks)
	}

	return &RunStatusResponse{
		Run:     run,
		Done:    done,
		Percent: pct,
	}, nil
}

// ListRuns returns historical backtest runs matching filter.
func (o *Orchestrator) ListRuns(ctx context.Context, filter backtests.ListFilter) ([]*backtests.Run, error) {
	return o.runs.ListRuns(ctx, filter)
}

// CancelRun cooperatively cancels a running or queued backtest run.
func (o *Orchestrator) CancelRun(ctx context.Context, runID string) (*backtests.Run, error) {
	run, err := o.runs.RequestCancel(ctx, runID)
	if err != nil {
		return nil, err
	}
	_ = o.queue.Cancel(ctx, runID)

	o.mu.Lock()
	handle := o.activeRuns[runID]
	o.mu.Unlock()
	if handle != nil {
		handle.triggerCancel()
	}

	return run, nil
}

// DeleteRun cancels any queued/in-flight work, then hard-deletes the run record.
func (o *Orchestrator) DeleteRun(ctx context.Context, runID string) error {
	_ = o.queue.Cancel(ctx, runID)
	o.mu.Lock()
	handle := o.activeRuns[runID]
	o.mu.Unlock()
	if handle != nil {
		handle.triggerCancel()
	}
	return o.runs.DeleteRun(ctx, runID)
}

// RecordJobMetric persists a stock's backtest metrics and only advances the run counter after a successful upsert.
func (o *Orchestrator) RecordJobMetric(ctx context.Context, m *backtestresults.StockMetric) error {
	if o.results == nil {
		return errors.New("backtest: results store is not configured")
	}
	if err := o.results.UpsertStockMetric(ctx, m); err != nil {
		return err
	}
	if o.counters != nil && m.Error == "" {
		if _, _, err := o.counters.IncrCompleted(ctx, m.BacktestRunID); err != nil {
			return err
		}
	}
	return nil
}

func (o *Orchestrator) monitorRun(runID string, totalStocks int, allowPartial bool, handle *activeRunHandle) {
	defer o.wg.Done()
	defer func() {
		o.mu.Lock()
		delete(o.activeRuns, runID)
		o.mu.Unlock()
	}()

	now := time.Now().UTC()
	_ = o.runs.MarkRunning(o.baseCtx, runID, now)

	subCtx, subCancel := context.WithCancel(o.baseCtx)
	defer subCancel()

	progCh, closeProg, err := o.queue.Progress(subCtx, runID)
	if err != nil {
		_ = o.runs.MarkTerminal(context.Background(), runID, backtests.StatusFailed, 0, 0, err.Error(), time.Now().UTC())
		o.broadcastProgress(runID, 0, totalStocks, 100, "", 0, backtests.StatusFailed)
		return
	}
	defer closeProg()

	flushTicker := time.NewTicker(o.flushInterval)
	defer flushTicker.Stop()

	seenJobs := make(map[string]string, totalStocks)
	var (
		completed     int
		failed        int
		done          int
		currentSymbol string
		etaSeconds    float64
		lastBroadcast time.Time
	)

	finish := func(status backtests.Status, errMsg string) {
		fCtx, fCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer fCancel()
		if o.results != nil && (status == backtests.StatusCompleted || status == backtests.StatusCompletedWithErrors) {
			_, _ = o.results.FinaliseRun(fCtx, runID)
			if o.scorer != nil {
				_ = o.scorer.ScoreRun(fCtx, runID)
			}
		}
		_ = o.runs.MarkTerminal(fCtx, runID, status, completed, failed, errMsg, time.Now().UTC())
		o.broadcastProgress(runID, done, totalStocks, 100, currentSymbol, 0, status)
	}

	for {
		select {
		case <-o.baseCtx.Done():
			return
		case <-handle.cancelCh:
			finish(backtests.StatusCancelled, "")
			return
		case <-flushTicker.C:
			fCtx, fCancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = o.runs.FlushCounters(fCtx, runID, completed, failed, time.Now().UTC())
			fCancel()
		case p, ok := <-progCh:
			if !ok {
				if o.counters != nil {
					if c, f, found, err := o.counters.GetCounters(context.Background(), runID); err == nil && found {
						if c > completed {
							completed = c
						}
						if f > failed {
							failed = f
						}
						done = completed + failed
					}
				}
				if done >= totalStocks && totalStocks > 0 {
					status := backtests.StatusCompleted
					if failed > 0 {
						status = backtests.StatusCompletedWithErrors
					}
					finish(status, "")
				} else {
					finish(backtests.StatusFailed, "progress stream closed unexpectedly")
				}
				return
			}

			if p.CurrentSymbol != "" {
				currentSymbol = p.CurrentSymbol
			}
			if p.EtaSeconds > 0 {
				etaSeconds = p.EtaSeconds
			}

			normStatus := strings.ToLower(strings.TrimSpace(p.Status))
			if normStatus == "preparing" {
				pct := 0.0
				if totalStocks > 0 {
					pct = float64(done) * 100.0 / float64(totalStocks)
					if pct > 99.9 {
						pct = 99.9
					}
				}
				o.broadcastProgress(runID, done, totalStocks, pct, currentSymbol, etaSeconds, backtests.Status("PREPARING"))
				lastBroadcast = time.Now()
				continue
			}
			if p.JobID != "" {
				if _, seen := seenJobs[p.JobID]; !seen {
					switch normStatus {
					case "completed", "success", "done":
						seenJobs[p.JobID] = "completed"
						if o.counters != nil {
							if c, f, err := o.counters.IncrCompleted(subCtx, runID); err == nil {
								completed, failed = c, f
							} else {
								completed++
							}
						} else {
							completed++
						}
					case "failed", "error":
						seenJobs[p.JobID] = "failed"
						if o.counters != nil {
							if c, f, err := o.counters.IncrFailed(subCtx, runID); err == nil {
								completed, failed = c, f
							} else {
								failed++
							}
						} else {
							failed++
						}
					}
				}
			} else if int(p.StocksDone) > done {
				done = int(p.StocksDone)
			}

			if completed+failed > done {
				done = completed + failed
			}
			if done > totalStocks {
				done = totalStocks
			}

			if normStatus == "cancelled" {
				finish(backtests.StatusCancelled, "")
				return
			}

			if !allowPartial && totalStocks > 0 && float64(failed)/float64(totalStocks) > failureAbortThreshold {
				_ = o.queue.Cancel(context.Background(), runID)
				finish(backtests.StatusFailed, fmt.Sprintf("aborted: %d/%d stocks failed (>20%% threshold)", failed, totalStocks))
				return
			}

			if totalStocks > 0 && done >= totalStocks {
				status := backtests.StatusCompleted
				if failed > 0 {
					status = backtests.StatusCompletedWithErrors
				}
				finish(status, "")
				return
			}

			if time.Since(lastBroadcast) >= o.broadcastInterval {
				pct := 0.0
				if totalStocks > 0 {
					pct = float64(done) * 100.0 / float64(totalStocks)
					if pct > 99.9 {
						pct = 99.9
					}
				}
				o.broadcastProgress(runID, done, totalStocks, pct, currentSymbol, etaSeconds, backtests.StatusRunning)
				lastBroadcast = time.Now()
			}
		}
	}
}

func (o *Orchestrator) broadcastProgress(
	runID string,
	done, total int,
	percent float64,
	currentSymbol string,
	etaSeconds float64,
	status backtests.Status,
) {
	if o.broadcaster == nil {
		return
	}
	o.broadcaster.BroadcastAll(ws.Frame{
		Type: ws.FrameBacktestProgress,
		TS:   time.Now().UTC(),
		BacktestProgress: &ws.BacktestProgressPayload{
			RunID:         runID,
			Done:          done,
			Total:         total,
			Percent:       percent,
			CurrentSymbol: currentSymbol,
			EtaSeconds:    etaSeconds,
			Status:        string(status),
		},
	})
}
