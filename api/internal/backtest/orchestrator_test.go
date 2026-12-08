package backtest_test

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/backfill"
	"github.com/strategy-street/api/internal/backtest"
	"github.com/strategy-street/api/internal/httpapi/ws"
	"github.com/strategy-street/api/internal/queue"
	"github.com/strategy-street/api/internal/store/backtests"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/store/metadata"
	"github.com/strategy-street/api/internal/store/strategies"
	"github.com/strategy-street/api/internal/upstox/historical"
)

// --- Fakes ---

type memRunStore struct {
	mu   sync.Mutex
	runs map[string]*backtests.Run
}

func newMemRunStore() *memRunStore {
	return &memRunStore{runs: make(map[string]*backtests.Run)}
}

func (m *memRunStore) CreateRun(_ context.Context, run *backtests.Run) (*backtests.Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *run
	if cp.ID == "" {
		cp.ID = uuid.NewString()
	}
	cp.CreatedAt = time.Now().UTC()
	m.runs[cp.ID] = &cp
	out := cp
	return &out, nil
}

func (m *memRunStore) GetRun(_ context.Context, runID string) (*backtests.Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[runID]
	if !ok {
		return nil, backtests.ErrNotFound
	}
	cp := *r
	return &cp, nil
}

func (m *memRunStore) ListRuns(_ context.Context, filter backtests.ListFilter) ([]*backtests.Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*backtests.Run
	for _, r := range m.runs {
		if filter.StrategyVersionID != "" && r.StrategyVersionID != filter.StrategyVersionID {
			continue
		}
		if filter.Status != "" && r.Status != filter.Status {
			continue
		}
		cp := *r
		out = append(out, &cp)
	}
	return out, nil
}

func (m *memRunStore) FindCompletedRun(_ context.Context, versionID, tf string, from, to time.Time) (*backtests.Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.runs {
		if r.StrategyVersionID == versionID && r.Timeframe == tf &&
			r.From.Equal(from) && r.To.Equal(to) &&
			(r.Status == backtests.StatusCompleted || r.Status == backtests.StatusCompletedWithErrors) {
			cp := *r
			return &cp, nil
		}
	}
	return nil, backtests.ErrNotFound
}

func (m *memRunStore) MarkRunning(_ context.Context, runID string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.runs[runID]; ok && r.Status == backtests.StatusQueued {
		r.Status = backtests.StatusRunning
		r.StartedAt = &now
		r.LastHeartbeatAt = &now
	}
	return nil
}

func (m *memRunStore) FlushCounters(_ context.Context, runID string, completed, failed int, heartbeatAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.runs[runID]; ok && !r.Status.IsTerminal() {
		if completed > r.CompletedStocks {
			r.CompletedStocks = min(completed, r.TotalStocks)
		}
		if failed > r.FailedStocks {
			r.FailedStocks = min(failed, r.TotalStocks)
		}
		r.LastHeartbeatAt = &heartbeatAt
	}
	return nil
}

func (m *memRunStore) MarkTerminal(_ context.Context, runID string, status backtests.Status, completed, failed int, errMsg string, finishedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.runs[runID]; ok && !r.Status.IsTerminal() {
		r.Status = status
		r.CompletedStocks = min(max(r.CompletedStocks, completed), r.TotalStocks)
		r.FailedStocks = min(max(r.FailedStocks, failed), r.TotalStocks)
		if errMsg != "" {
			r.Error = errMsg
		}
		r.FinishedAt = &finishedAt
		r.LastHeartbeatAt = &finishedAt
	}
	return nil
}

func (m *memRunStore) RequestCancel(_ context.Context, runID string) (*backtests.Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[runID]
	if !ok {
		return nil, backtests.ErrNotFound
	}
	r.CancelRequested = true
	if r.Status == backtests.StatusQueued {
		r.Status = backtests.StatusCancelled
		now := time.Now().UTC()
		r.FinishedAt = &now
	}
	cp := *r
	return &cp, nil
}

func (m *memRunStore) RecoverStaleRuns(_ context.Context, staleBefore time.Time, now time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	for _, r := range m.runs {
		if r.Status == backtests.StatusRunning {
			hb := r.CreatedAt
			if r.LastHeartbeatAt != nil {
				hb = *r.LastHeartbeatAt
			}
			if hb.Before(staleBefore) {
				r.Status = backtests.StatusFailed
				r.Error = "recovered on boot: stale worker heartbeat"
				r.FinishedAt = &now
				ids = append(ids, r.ID)
			}
		}
	}
	return ids, nil
}

func (m *memRunStore) DeleteRun(_ context.Context, runID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.runs[runID]; !ok {
		return backtests.ErrNotFound
	}
	delete(m.runs, runID)
	return nil
}

type fakeVersionStore struct {
	version strategies.StrategyVersion
}

func (f *fakeVersionStore) GetVersion(_ context.Context, _, versionID string) (strategies.StrategyVersion, error) {
	if versionID != f.version.ID {
		return strategies.StrategyVersion{}, strategies.ErrNotFound
	}
	return f.version, nil
}

type fakeUniverse struct {
	stocks []*metadata.Stock
}

func (f *fakeUniverse) ResolveActiveUniverse(_ context.Context, _ []int64, symbols []string) ([]*metadata.Stock, error) {
	if len(symbols) == 0 {
		return f.stocks, nil
	}
	want := make(map[string]bool, len(symbols))
	for _, s := range symbols {
		want[s] = true
	}
	var out []*metadata.Stock
	for _, st := range f.stocks {
		if want[st.Symbol] {
			out = append(out, st)
		}
	}
	return out, nil
}

type fakeCoverage struct {
	latest map[int]time.Time
}

func (f *fakeCoverage) LatestTime(_ context.Context, stockID int, _ candles.Timeframe) (time.Time, error) {
	t, ok := f.latest[stockID]
	if !ok {
		return time.Time{}, candles.ErrNotFound
	}
	return t, nil
}

type fakePlanner struct {
	gaps map[int][]backfill.Gap
}

func (f *fakePlanner) Plan(_ context.Context, stockID int, _ candles.Timeframe, _, _ time.Time) ([]backfill.Gap, error) {
	return f.gaps[stockID], nil
}

type fakeBackfill struct {
	mu    sync.Mutex
	calls []historical.Priority
}

func (f *fakeBackfill) Run(_ context.Context, _ int, _ string, _ candles.Timeframe, _ []backfill.Gap, p historical.Priority) error {
	f.mu.Lock()
	f.calls = append(f.calls, p)
	f.mu.Unlock()
	return nil
}

func (f *fakeBackfill) EnsureFresh(_ context.Context, _ int, _ string, _ candles.Timeframe, _, _ time.Time, p historical.Priority) (backfill.EnsureResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, p)
	f.mu.Unlock()
	return backfill.EnsureResult{BackfillPending: true}, nil
}

type fakeQueue struct {
	mu        sync.Mutex
	enqueued  []queue.BacktestJob
	cancelled map[string]bool
	progChans map[string]chan queue.Progress
}

func newFakeQueue() *fakeQueue {
	return &fakeQueue{
		cancelled: make(map[string]bool),
		progChans: make(map[string]chan queue.Progress),
	}
}

func (q *fakeQueue) Enqueue(_ context.Context, job queue.BacktestJob) error {
	q.mu.Lock()
	q.enqueued = append(q.enqueued, job)
	q.mu.Unlock()
	return nil
}

func (q *fakeQueue) Progress(ctx context.Context, runID string) (<-chan queue.Progress, func(), error) {
	q.mu.Lock()
	ch, ok := q.progChans[runID]
	if !ok {
		ch = make(chan queue.Progress, 1024)
		q.progChans[runID] = ch
	}
	q.mu.Unlock()
	return ch, func() {}, nil
}

func (q *fakeQueue) emit(runID string, p queue.Progress) {
	q.mu.Lock()
	ch, ok := q.progChans[runID]
	if !ok {
		ch = make(chan queue.Progress, 1024)
		q.progChans[runID] = ch
	}
	q.mu.Unlock()
	ch <- p
}

func (q *fakeQueue) Cancel(_ context.Context, runID string) error {
	q.mu.Lock()
	q.cancelled[runID] = true
	q.mu.Unlock()
	return nil
}

func (q *fakeQueue) GetResult(context.Context, string) (*queue.JobResult, error) { return nil, nil }
func (q *fakeQueue) DeadLetters(context.Context, int64) ([]queue.DeadLetter, error) {
	return nil, nil
}
func (q *fakeQueue) Stats(context.Context) (queue.WorkerStats, error) {
	return queue.WorkerStats{}, nil
}

type fakeBroadcaster struct {
	mu     sync.Mutex
	frames []ws.Frame
}

func (b *fakeBroadcaster) BroadcastAll(msg ws.Frame) {
	b.mu.Lock()
	b.frames = append(b.frames, msg)
	b.mu.Unlock()
}

func (b *fakeBroadcaster) snapshot() []ws.Frame {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]ws.Frame, len(b.frames))
	copy(out, b.frames)
	return out
}

func optionalRedis(t *testing.T) backtest.CounterStore {
	t.Helper()
	addr := os.Getenv("REDIS_URL")
	if addr == "" {
		addr = "redis://localhost:6379/0"
	}
	opt, err := redis.ParseURL(addr)
	if err != nil {
		return nil
	}
	rdb := redis.NewClient(opt)
	if err := rdb.Ping(context.Background()).Err(); err != nil {
		_ = rdb.Close()
		return nil
	}
	t.Cleanup(func() { _ = rdb.Close() })
	return backtest.NewRedisCounterStore(rdb)
}

func makeStocks(n int) []*metadata.Stock {
	stocks := make([]*metadata.Stock, n)
	ld := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		stocks[i] = &metadata.Stock{
			ID:            int64(i + 1),
			Symbol:        fmt.Sprintf("STK%03d", i+1),
			InstrumentKey: fmt.Sprintf("NSE_EQ|INE%06d", i+1),
			IsActive:      true,
			ListingDate:   &ld,
		}
	}
	return stocks
}

// --- Tests ---

func TestOrchestrator_CoverageAutoAdvisoryAndStrictReject(t *testing.T) {
	verID := uuid.NewString()
	stocks := makeStocks(2)
	from := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC)

	cov := &fakeCoverage{
		latest: map[int]time.Time{1: to}, // stock 2 has no candles -> ErrNotFound
	}
	planner := &fakePlanner{
		gaps: map[int][]backfill.Gap{
			2: {{From: from, To: to, Reason: "missing_candles"}},
		},
	}
	bf := &fakeBackfill{}
	q := newFakeQueue()
	runs := newMemRunStore()

	orch, err := backtest.NewOrchestrator(backtest.Config{
		Runs:       runs,
		Strategies: &fakeVersionStore{version: strategies.StrategyVersion{ID: verID, RulesVersion: "v1"}},
		Universe:   &fakeUniverse{stocks: stocks},
		Candles:    cov,
		Planner:    planner,
		Backfill:   bf,
		Queue:      q,
	})
	require.NoError(t, err)
	defer orch.Close()

	// Default auto: advisory, never rejects, returns the under-covered list,
	// and enqueues P2 top-ups.
	resp, err := orch.StartRun(context.Background(), backtest.StartRunRequest{
		StrategyVersionID: verID,
		Timeframe:         "5m",
		From:              from,
		To:                to,
		DataSource:        backtest.DataSourceAuto,
	})
	require.NoError(t, err)
	require.Equal(t, backtest.DataSourceAuto, resp.DataSource)
	require.Len(t, resp.UnderCovered, 1)
	require.Equal(t, "STK002", resp.UnderCovered[0].Symbol)
	require.Len(t, q.enqueued, 2)
	require.Equal(t, backtest.DataSourceAuto, q.enqueued[0].DataSource)
	require.Equal(t, "auto", q.enqueued[0].Params["data_source"])
	require.Equal(t, int32(600), q.enqueued[0].Limits.TimeoutSeconds)
	require.Equal(t, int32(750_000), q.enqueued[0].Limits.MaxBars)

	require.Eventually(t, func() bool {
		bf.mu.Lock()
		defer bf.mu.Unlock()
		return len(bf.calls) == 1 && bf.calls[0] == historical.P2PaperWarmup
	}, 2*time.Second, 10*time.Millisecond)

	// Strict: under-covered runs still return 422 InsufficientCoverageError,
	// even when allow_partial=true is sent.
	_, err = orch.StartRun(context.Background(), backtest.StartRunRequest{
		StrategyVersionID: verID,
		Timeframe:         "5m",
		From:              from,
		To:                to,
		DataSource:        backtest.DataSourceStrict,
		AllowPartial:      true,
	})
	var covErr *backtest.InsufficientCoverageError
	require.ErrorAs(t, err, &covErr)
	require.True(t, covErr.WarmupRequired)
	require.Len(t, covErr.Symbols, 1)
	require.Equal(t, "STK002", covErr.Symbols[0].Symbol)
	require.NotNil(t, covErr.Symbols[0].EarliestAvailable)

	// Unknown data_source is a 400-class validation error.
	_, err = orch.StartRun(context.Background(), backtest.StartRunRequest{
		StrategyVersionID: verID,
		Timeframe:         "5m",
		From:              from,
		To:                to,
		DataSource:        "vendor",
	})
	require.ErrorIs(t, err, backtest.ErrInvalidRequest)
}

func TestOrchestrator_OutOfOrderProgressAndReuseCompleted(t *testing.T) {
	verID := uuid.NewString()
	stocks := makeStocks(5)
	from := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC)

	q := newFakeQueue()
	runs := newMemRunStore()
	bcast := &fakeBroadcaster{}
	counters := optionalRedis(t)

	orch, err := backtest.NewOrchestrator(backtest.Config{
		Runs:              runs,
		Strategies:        &fakeVersionStore{version: strategies.StrategyVersion{ID: verID, RulesVersion: "v1"}},
		Universe:          &fakeUniverse{stocks: stocks},
		Queue:             q,
		Counters:          counters,
		Broadcaster:       bcast,
		BroadcastInterval: 50 * time.Millisecond,
		FlushInterval:     50 * time.Millisecond,
	})
	require.NoError(t, err)
	defer orch.Close()

	resp, err := orch.StartRun(context.Background(), backtest.StartRunRequest{
		StrategyVersionID: verID,
		Timeframe:         "5m",
		From:              from,
		To:                to,
	})
	require.NoError(t, err)
	require.Equal(t, 5, resp.TotalJobs)

	// Emit out-of-order + duplicate + 1 failed (20% -> COMPLETED_WITH_ERRORS)
	q.emit(resp.RunID, queue.Progress{JobID: resp.RunID + ":0", RunID: resp.RunID, Status: "preparing", CurrentSymbol: "STK000"})
	q.emit(resp.RunID, queue.Progress{JobID: resp.RunID + ":5", RunID: resp.RunID, Status: "completed", CurrentSymbol: "STK005"})
	q.emit(resp.RunID, queue.Progress{JobID: resp.RunID + ":5", RunID: resp.RunID, Status: "completed", CurrentSymbol: "STK005"}) // duplicate
	q.emit(resp.RunID, queue.Progress{JobID: resp.RunID + ":2", RunID: resp.RunID, Status: "failed", CurrentSymbol: "STK002"})
	q.emit(resp.RunID, queue.Progress{JobID: resp.RunID + ":1", RunID: resp.RunID, Status: "completed", CurrentSymbol: "STK001"})
	q.emit(resp.RunID, queue.Progress{JobID: resp.RunID + ":3", RunID: resp.RunID, Status: "completed", CurrentSymbol: "STK003"})
	q.emit(resp.RunID, queue.Progress{JobID: resp.RunID + ":4", RunID: resp.RunID, Status: "completed", CurrentSymbol: "STK004"})

	require.Eventually(t, func() bool {
		st, err := orch.GetRun(context.Background(), resp.RunID)
		return err == nil && st.Status == backtests.StatusCompletedWithErrors
	}, 2*time.Second, 20*time.Millisecond)

	st, err := orch.GetRun(context.Background(), resp.RunID)
	require.NoError(t, err)
	require.Equal(t, 4, st.CompletedStocks)
	require.Equal(t, 1, st.FailedStocks)
	require.Equal(t, 5, st.Done)
	require.Equal(t, 100.0, st.Percent)

	frames := bcast.snapshot()
	require.NotEmpty(t, frames)
	preparing := false
	for _, frame := range frames {
		if frame.BacktestProgress != nil && frame.BacktestProgress.Status == "PREPARING" {
			preparing = true
			break
		}
	}
	require.True(t, preparing, "expected a PREPARING progress frame")
	last := frames[len(frames)-1]
	require.Equal(t, ws.FrameBacktestProgress, last.Type)
	require.Equal(t, 100.0, last.BacktestProgress.Percent)
	require.Equal(t, string(backtests.StatusCompletedWithErrors), last.BacktestProgress.Status)

	// reuse_completed=true returns the exact same run_id
	reused, err := orch.StartRun(context.Background(), backtest.StartRunRequest{
		StrategyVersionID: verID,
		Timeframe:         "5m",
		From:              from,
		To:                to,
		ReuseCompleted:    true,
	})
	require.NoError(t, err)
	require.True(t, reused.Reused)
	require.Equal(t, resp.RunID, reused.RunID)
}

func TestOrchestrator_CancelAndFailureThreshold(t *testing.T) {
	verID := uuid.NewString()
	stocks := makeStocks(5)
	from := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC)

	q := newFakeQueue()
	runs := newMemRunStore()
	bcast := &fakeBroadcaster{}

	orch, err := backtest.NewOrchestrator(backtest.Config{
		Runs:        runs,
		Strategies:  &fakeVersionStore{version: strategies.StrategyVersion{ID: verID, RulesVersion: "v1"}},
		Universe:    &fakeUniverse{stocks: stocks},
		Queue:       q,
		Broadcaster: bcast,
	})
	require.NoError(t, err)
	defer orch.Close()

	// Test cooperative cancel within < 2s
	r1, err := orch.StartRun(context.Background(), backtest.StartRunRequest{
		StrategyVersionID: verID,
		Timeframe:         "5m",
		From:              from,
		To:                to,
	})
	require.NoError(t, err)

	cancelStart := time.Now()
	_, err = orch.CancelRun(context.Background(), r1.RunID)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		st, err := orch.GetRun(context.Background(), r1.RunID)
		return err == nil && st.Status == backtests.StatusCancelled
	}, 2*time.Second, 10*time.Millisecond)
	require.Less(t, time.Since(cancelStart), 2*time.Second)

	// Test >20% failure threshold aborts run with FAILED
	r2, err := orch.StartRun(context.Background(), backtest.StartRunRequest{
		StrategyVersionID: verID,
		Timeframe:         "15m",
		From:              from,
		To:                to,
	})
	require.NoError(t, err)
	q.emit(r2.RunID, queue.Progress{JobID: r2.RunID + ":1", RunID: r2.RunID, Status: "failed"})
	q.emit(r2.RunID, queue.Progress{JobID: r2.RunID + ":2", RunID: r2.RunID, Status: "failed"}) // 2/5 = 40% > 20%

	require.Eventually(t, func() bool {
		st, err := orch.GetRun(context.Background(), r2.RunID)
		return err == nil && st.Status == backtests.StatusFailed
	}, 2*time.Second, 10*time.Millisecond)
}

func TestOrchestrator_500StockStubLoadTest(t *testing.T) {
	verID := uuid.NewString()
	stocks := makeStocks(500)
	from := time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	q := newFakeQueue()
	runs := newMemRunStore()
	bcast := &fakeBroadcaster{}
	counters := optionalRedis(t)

	orch, err := backtest.NewOrchestrator(backtest.Config{
		Runs:              runs,
		Strategies:        &fakeVersionStore{version: strategies.StrategyVersion{ID: verID, RulesVersion: "v1"}},
		Universe:          &fakeUniverse{stocks: stocks},
		Queue:             q,
		Counters:          counters,
		Broadcaster:       bcast,
		BroadcastInterval: 100 * time.Millisecond,
		FlushInterval:     100 * time.Millisecond,
	})
	require.NoError(t, err)
	defer orch.Close()

	start := time.Now()
	resp, err := orch.StartRun(context.Background(), backtest.StartRunRequest{
		StrategyVersionID: verID,
		Timeframe:         "5m",
		From:              from,
		To:                to,
	})
	enqueueElapsed := time.Since(start)
	require.NoError(t, err)
	require.Equal(t, 500, resp.TotalJobs)
	require.Len(t, q.enqueued, 500)
	require.Less(t, enqueueElapsed, 300*time.Millisecond, "500-stock StartRun must return 202 in <300ms")

	// Stubbed engine completes all 500 jobs
	for _, job := range q.enqueued {
		q.emit(resp.RunID, queue.Progress{
			JobID:         job.JobID,
			RunID:         resp.RunID,
			CurrentSymbol: job.Symbol,
			Status:        "completed",
		})
	}

	require.Eventually(t, func() bool {
		st, err := orch.GetRun(context.Background(), resp.RunID)
		return err == nil && st.Status == backtests.StatusCompleted
	}, 5*time.Second, 25*time.Millisecond)

	st, err := orch.GetRun(context.Background(), resp.RunID)
	require.NoError(t, err)
	require.Equal(t, 500, st.CompletedStocks)
	require.Equal(t, 0, st.FailedStocks)
	require.Equal(t, 100.0, st.Percent)

	frames := bcast.snapshot()
	require.NotEmpty(t, frames)
	last := frames[len(frames)-1]
	require.Equal(t, 100.0, last.BacktestProgress.Percent)
	require.Equal(t, string(backtests.StatusCompleted), last.BacktestProgress.Status)
	t.Logf("500-stock load test: StartRun=%s, WS frames=%d, final=%s", enqueueElapsed, len(frames), st.Status)
}
