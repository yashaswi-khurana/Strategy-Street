package backfill

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"math/big"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/strategy-street/api/internal/marketcal"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/upstox/historical"
)

// --- Fakes ---

type fakeHistoricalClient struct {
	mu       sync.Mutex
	calls    int
	failNext int
	errToRet error
	barsFn   func(instrumentKey string, tf candles.Timeframe, from, to time.Time) []candles.Candle
}

func (f *fakeHistoricalClient) Fetch(
	ctx context.Context,
	instrumentKey string,
	tf candles.Timeframe,
	from, to time.Time,
	p historical.Priority,
) ([]candles.Candle, error) {
	f.mu.Lock()
	f.calls++
	if f.failNext > 0 {
		f.failNext--
		err := f.errToRet
		if err == nil {
			err = historical.ErrUpstream
		}
		f.mu.Unlock()
		return nil, err
	}
	fn := f.barsFn
	f.mu.Unlock()

	if fn != nil {
		return fn(instrumentKey, tf, from, to), nil
	}
	return []candles.Candle{
		makeTestCandle(0, from),
	}, nil
}

func (f *fakeHistoricalClient) Close() error { return nil }

func (f *fakeHistoricalClient) CallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeCandleStore struct {
	mu   sync.Mutex
	bars []candles.Candle
}

func (f *fakeCandleStore) UpsertBatch(ctx context.Context, tf candles.Timeframe, bars []candles.Candle) error {
	if err := tf.ValidateWriteSupport(); err != nil {
		return err
	}
	for _, b := range bars {
		if err := tf.ValidateBar(b); err != nil {
			return err
		}
	}
	f.mu.Lock()
	f.bars = append(f.bars, bars...)
	f.mu.Unlock()
	return nil
}

func (f *fakeCandleStore) Range(ctx context.Context, stockID int, tf candles.Timeframe, from, to time.Time) ([]candles.Candle, error) {
	return nil, nil
}
func (f *fakeCandleStore) Latest(ctx context.Context, stockID int, tf candles.Timeframe) (candles.Candle, error) {
	return candles.Candle{}, candles.ErrNotFound
}
func (f *fakeCandleStore) LatestTime(ctx context.Context, stockID int, tf candles.Timeframe) (time.Time, error) {
	return time.Time{}, candles.ErrNotFound
}
func (f *fakeCandleStore) CopyBatch(ctx context.Context, tf candles.Timeframe, bars []candles.Candle) error {
	return f.UpsertBatch(ctx, tf, bars)
}

func (f *fakeCandleStore) Bars() []candles.Candle {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]candles.Candle, len(f.bars))
	copy(out, f.bars)
	return out
}

// inMemoryPlanner simulates SQLPlanner using a marketcal.Calendar and a set of present 1m bucket times.
type inMemoryPlanner struct {
	cal     *marketcal.Calendar
	present map[int]map[int64]bool // stockID -> unix minute -> present
}

func newInMemoryPlanner(cal *marketcal.Calendar) *inMemoryPlanner {
	return &inMemoryPlanner{
		cal:     cal,
		present: make(map[int]map[int64]bool),
	}
}

func (p *inMemoryPlanner) markPresent(stockID int, t time.Time) {
	if p.present[stockID] == nil {
		p.present[stockID] = make(map[int64]bool)
	}
	p.present[stockID][t.UTC().Truncate(time.Minute).Unix()] = true
}

func (p *inMemoryPlanner) Plan(ctx context.Context, stockID int, tf candles.Timeframe, from, to time.Time) ([]Gap, error) {
	if tf == candles.Timeframe1s {
		return nil, ErrNotBackfillable
	}
	days := p.cal.TradingDays(from, to)
	var missing []MissingDay
	for _, d := range days {
		open, closeTime, ok := p.cal.Session(d)
		if !ok {
			continue
		}
		winFrom := open
		if from.After(winFrom) {
			winFrom = from
		}
		lastBar := closeTime.Add(-time.Minute)
		winTo := lastBar
		if to.Before(winTo) {
			winTo = to
		}
		if winTo.Before(winFrom) {
			continue
		}
		var minM, maxM time.Time
		var count int64
		for cur := winFrom.UTC().Truncate(time.Minute); !cur.After(winTo.UTC().Truncate(time.Minute)); cur = cur.Add(time.Minute) {
			if p.present[stockID][cur.Unix()] {
				continue
			}
			if count == 0 {
				minM = cur
			}
			maxM = cur
			count++
		}
		if count > 0 {
			missing = append(missing, MissingDay{
				Day:          d,
				MinMissing:   minM,
				MaxMissing:   maxM,
				MissingCount: count,
			})
		}
	}
	return CoalesceMonthlyGaps(missing), nil
}

type inMemoryJobStore struct {
	mu     sync.Mutex
	nextID int64
	jobs   map[int64]*Job
}

func newInMemoryJobStore() *inMemoryJobStore {
	return &inMemoryJobStore{
		nextID: 1,
		jobs:   make(map[int64]*Job),
	}
}

func (s *inMemoryJobStore) seed(job Job) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if job.ID == 0 {
		job.ID = s.nextID
		s.nextID++
	} else if job.ID >= s.nextID {
		s.nextID = job.ID + 1
	}
	cp := job
	s.jobs[cp.ID] = &cp
	return cp.ID
}

func (s *inMemoryJobStore) get(id int64) (Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return Job{}, false
	}
	return *j, true
}

func (s *inMemoryJobStore) Enqueue(
	ctx context.Context,
	stockID int,
	instrumentKey string,
	tf candles.Timeframe,
	from, to time.Time,
	p historical.Priority,
	barsExpected int64,
) (Job, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, j := range s.jobs {
		if j.StockID == stockID && j.Timeframe == tf && j.From.Equal(from.UTC()) && j.To.Equal(to.UTC()) &&
			(j.Status == JobStatusPending || j.Status == JobStatusRunning) {
			if p < j.Priority {
				j.Priority = p
			}
			return *j, false, nil
		}
	}

	now := time.Now().UTC()
	j := &Job{
		ID:            s.nextID,
		StockID:       stockID,
		InstrumentKey: instrumentKey,
		Timeframe:     tf,
		From:          from.UTC(),
		To:            to.UTC(),
		Priority:      p,
		Status:        JobStatusPending,
		NextRunAt:     now,
		BarsExpected:  barsExpected,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	s.nextID++
	s.jobs[j.ID] = j
	return *j, true, nil
}

func (s *inMemoryJobStore) ClaimNext(ctx context.Context, now time.Time) (*Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var best *Job
	for _, j := range s.jobs {
		if j.Status != JobStatusPending || j.NextRunAt.After(now) {
			continue
		}
		if best == nil || j.Priority < best.Priority || (j.Priority == best.Priority && j.ID < best.ID) {
			best = j
		}
	}
	if best == nil {
		return nil, nil
	}
	best.Status = JobStatusRunning
	best.Attempts++
	best.UpdatedAt = now
	cp := *best
	return &cp, nil
}

func (s *inMemoryJobStore) ResumeRunning(ctx context.Context, now time.Time) ([]Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var resumed []Job
	for _, j := range s.jobs {
		if j.Status == JobStatusRunning {
			j.Status = JobStatusPending
			j.NextRunAt = now
			j.UpdatedAt = now
			resumed = append(resumed, *j)
		}
	}
	return resumed, nil
}

func (s *inMemoryJobStore) UpdateProgress(ctx context.Context, jobID int64, barsFetched, barsExpected int64, earliest *time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j, ok := s.jobs[jobID]; ok {
		j.BarsFetched = barsFetched
		if barsExpected > j.BarsExpected {
			j.BarsExpected = barsExpected
		}
		if earliest != nil && (j.EarliestAvailableAt == nil || earliest.Before(*j.EarliestAvailableAt)) {
			t := *earliest
			j.EarliestAvailableAt = &t
		}
	}
	return nil
}

func (s *inMemoryJobStore) MarkCompleted(ctx context.Context, jobID int64, barsFetched int64, earliest *time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j, ok := s.jobs[jobID]; ok {
		j.Status = JobStatusCompleted
		j.BarsFetched = barsFetched
		j.LastError = ""
		if earliest != nil && (j.EarliestAvailableAt == nil || earliest.Before(*j.EarliestAvailableAt)) {
			t := *earliest
			j.EarliestAvailableAt = &t
		}
	}
	return nil
}

func (s *inMemoryJobStore) MarkFailed(ctx context.Context, jobID int64, errMsg string, retryable bool, nextRunAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j, ok := s.jobs[jobID]; ok {
		j.LastError = errMsg
		if retryable {
			j.Status = JobStatusPending
			j.NextRunAt = nextRunAt
		} else {
			j.Status = JobStatusFailed
		}
	}
	return nil
}

func (s *inMemoryJobStore) HasExhaustedFailure(_ context.Context, stockID int, tf candles.Timeframe, from, to time.Time, maxAttempts int) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if j.StockID == stockID && j.Timeframe == tf && j.From.Equal(from.UTC()) && j.To.Equal(to.UTC()) &&
			j.Status == JobStatusFailed && j.Attempts >= maxAttempts {
			return j.LastError, true, nil
		}
	}
	return "", false, nil
}

// sqlCaptureDB captures SQL queries and returns scripted rows for SQLPlanner/JobRepository tests.
type sqlCaptureDB struct {
	mu      sync.Mutex
	queries []string
	rows    pgx.Rows
	row     pgx.Row
	err     error
}

func (d *sqlCaptureDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	d.mu.Lock()
	d.queries = append(d.queries, sql)
	d.mu.Unlock()
	if d.err != nil {
		return nil, d.err
	}
	return d.rows, nil
}

func (d *sqlCaptureDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	d.mu.Lock()
	d.queries = append(d.queries, sql)
	d.mu.Unlock()
	return d.row
}

func (d *sqlCaptureDB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	d.mu.Lock()
	d.queries = append(d.queries, sql)
	d.mu.Unlock()
	return pgconn.CommandTag{}, d.err
}

func (d *sqlCaptureDB) Begin(ctx context.Context) (pgx.Tx, error) {
	return nil, errors.New("not implemented")
}

type emptyRows struct{}

func (emptyRows) Close()                                       {}
func (emptyRows) Err() error                                   { return nil }
func (emptyRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (emptyRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (emptyRows) Next() bool                                   { return false }
func (emptyRows) Scan(dest ...any) error                       { return nil }
func (emptyRows) Values() ([]any, error)                       { return nil, nil }
func (emptyRows) RawValues() [][]byte                          { return nil }
func (emptyRows) Conn() *pgx.Conn                              { return nil }

type errRow struct{ err error }

func (r errRow) Scan(dest ...any) error { return r.err }

func makeTestCandle(stockID int, bt time.Time) candles.Candle {
	num := pgtype.Numeric{Int: big.NewInt(10000), Exp: -2, Valid: true}
	return candles.Candle{
		StockID:    stockID,
		BucketTime: bt.UTC().Truncate(time.Minute),
		Open:       num,
		High:       num,
		Low:        num,
		Close:      num,
		Volume:     100,
		OI:         0,
	}
}

// --- Tests ---

func TestPlan1sReturnsErrNotBackfillable(t *testing.T) {
	ctx := context.Background()
	db := &sqlCaptureDB{rows: emptyRows{}}
	planner := NewSQLPlanner(db)

	from := time.Date(2026, 3, 2, 9, 15, 0, 0, candles.LocationIST).UTC()
	to := time.Date(2026, 3, 2, 15, 29, 0, 0, candles.LocationIST).UTC()

	gaps, err := planner.Plan(ctx, 1, candles.Timeframe1s, from, to)
	if !errors.Is(err, ErrNotBackfillable) {
		t.Fatalf("expected ErrNotBackfillable, got %v", err)
	}
	if len(gaps) != 0 {
		t.Fatalf("expected no gaps, got %v", gaps)
	}
	if len(db.queries) != 0 {
		t.Fatalf("expected 0 SQL queries for 1s timeframe, got %d", len(db.queries))
	}

	repo := newInMemoryJobStore()
	sched, err := NewScheduler(Config{
		Planner:     planner,
		Repo:        repo,
		CandleStore: &fakeCandleStore{},
		Historical:  &fakeHistoricalClient{},
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}
	if _, err := sched.EnsureFresh(ctx, 1, "NSE_EQ|INE002A01018", candles.Timeframe1s, from, to, historical.P1UI); !errors.Is(err, ErrNotBackfillable) {
		t.Fatalf("EnsureFresh expected ErrNotBackfillable, got %v", err)
	}
	if len(repo.jobs) != 0 {
		t.Fatalf("expected no job created for 1s, got %d", len(repo.jobs))
	}
}

func TestSQLPlannerUsesGenerateSeriesExceptAndSkipLockedSQL(t *testing.T) {
	ctx := context.Background()
	db := &sqlCaptureDB{rows: emptyRows{}, row: errRow{err: pgx.ErrNoRows}}
	planner := NewSQLPlanner(db)

	from := time.Date(2026, 3, 2, 9, 15, 0, 0, candles.LocationIST).UTC()
	to := time.Date(2026, 3, 2, 15, 29, 0, 0, candles.LocationIST).UTC()
	if _, err := planner.Plan(ctx, 1, candles.Timeframe1m, from, to); err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(db.queries) != 1 || !strings.Contains(db.queries[0], "generate_series") || !strings.Contains(db.queries[0], "EXCEPT") || !strings.Contains(db.queries[0], "backfill_jobs") {
		t.Fatalf("expected SQL query to use generate_series, EXCEPT and backfill_jobs floor, got: %v", db.queries)
	}

	repo := NewJobRepository(db)
	job, err := repo.ClaimNext(ctx, time.Now().UTC())
	if err != nil || job != nil {
		t.Fatalf("expected (nil, nil) on ErrNoRows, got (%v, %v)", job, err)
	}
	if !strings.Contains(db.queries[1], "FOR UPDATE SKIP LOCKED") {
		t.Fatalf("expected ClaimNext to use FOR UPDATE SKIP LOCKED, got: %s", db.queries[1])
	}
}

func TestPlanOneDayMidMonthHoleAndWeekendHolidayZeroRequests(t *testing.T) {
	ctx := context.Background()
	cal := marketcal.NewDefaultCalendar()
	planner := newInMemoryPlanner(cal)
	hist := &fakeHistoricalClient{}
	store := &fakeCandleStore{}

	// 2026-03-02 (Mon), 2026-03-03 (Tue - Holi holiday), 2026-03-04 (Wed - missing), 2026-03-05 (Thu)
	// Populate Mon (Mar 2) and Thu (Mar 5) completely; leave Wed (Mar 4) empty.
	for _, day := range []int{2, 5} {
		open := time.Date(2026, 3, day, 9, 15, 0, 0, candles.LocationIST)
		for m := 0; m < 375; m++ {
			planner.markPresent(1, open.Add(time.Duration(m)*time.Minute))
		}
	}

	from := time.Date(2026, 3, 2, 9, 15, 0, 0, candles.LocationIST).UTC()
	to := time.Date(2026, 3, 5, 15, 29, 0, 0, candles.LocationIST).UTC()
	gaps, err := planner.Plan(ctx, 1, candles.Timeframe1m, from, to)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(gaps) != 1 {
		t.Fatalf("expected 1 gap for mid-month missing day, got %d: %+v", len(gaps), gaps)
	}
	expectedFrom := time.Date(2026, 3, 4, 9, 15, 0, 0, candles.LocationIST).UTC()
	expectedTo := time.Date(2026, 3, 4, 15, 29, 0, 0, candles.LocationIST).UTC()
	if !gaps[0].From.Equal(expectedFrom) || !gaps[0].To.Equal(expectedTo) {
		t.Fatalf("unexpected gap bounds: got [%s, %s], want [%s, %s]", gaps[0].From, gaps[0].To, expectedFrom, expectedTo)
	}

	// Weekend + Holi holiday only -> 0 gaps, 0 vendor requests.
	sched, err := NewScheduler(Config{
		Planner:     planner,
		Repo:        newInMemoryJobStore(),
		CandleStore: store,
		Historical:  hist,
		Calendar:    cal,
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}
	weekendFrom := time.Date(2026, 3, 7, 9, 15, 0, 0, candles.LocationIST).UTC() // Saturday
	weekendTo := time.Date(2026, 3, 8, 15, 29, 0, 0, candles.LocationIST).UTC()   // Sunday
	res, err := sched.EnsureFresh(ctx, 1, "NSE_EQ|INE002A01018", candles.Timeframe1m, weekendFrom, weekendTo, historical.P1UI)
	if err != nil {
		t.Fatalf("EnsureFresh weekend: %v", err)
	}
	if res.BackfillPending {
		t.Fatalf("expected BackfillPending=false on weekend")
	}
	holFrom := time.Date(2026, 3, 3, 9, 15, 0, 0, candles.LocationIST).UTC() // Holi
	holTo := time.Date(2026, 3, 3, 15, 29, 0, 0, candles.LocationIST).UTC()
	res, err = sched.EnsureFresh(ctx, 1, "NSE_EQ|INE002A01018", candles.Timeframe1m, holFrom, holTo, historical.P1UI)
	if err != nil {
		t.Fatalf("EnsureFresh holiday: %v", err)
	}
	if res.BackfillPending || hist.CallCount() != 0 {
		t.Fatalf("expected 0 requests on weekend/holiday, got calls=%d pending=%v", hist.CallCount(), res.BackfillPending)
	}
}

func TestFiftyPercentGappyMonthCoalescesToAtMostTwoRequests(t *testing.T) {
	ctx := context.Background()
	cal := marketcal.NewDefaultCalendar()
	planner := newInMemoryPlanner(cal)

	from := time.Date(2026, 4, 1, 9, 15, 0, 0, candles.LocationIST).UTC()
	to := time.Date(2026, 4, 30, 15, 29, 0, 0, candles.LocationIST).UTC()

	// Populate every second trading day in April 2026 (50% gappy).
	days := cal.TradingDays(from, to)
	for i, d := range days {
		if i%2 == 0 {
			open, _, ok := cal.Session(d)
			if ok {
				for m := 0; m < 375; m++ {
					planner.markPresent(1, open.Add(time.Duration(m)*time.Minute))
				}
			}
		}
	}

	gaps, err := planner.Plan(ctx, 1, candles.Timeframe1m, from, to)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if len(gaps) == 0 || len(gaps) > 2 {
		t.Fatalf("expected 1..2 coalesced gaps for 50%%-gappy month, got %d", len(gaps))
	}
}

func TestConcurrentEnsureFreshDeduplicates(t *testing.T) {
	ctx := context.Background()
	cal := marketcal.NewDefaultCalendar()
	planner := newInMemoryPlanner(cal)
	repo := newInMemoryJobStore()
	hist := &fakeHistoricalClient{}
	store := &fakeCandleStore{}

	hist.barsFn = func(key string, tf candles.Timeframe, from, to time.Time) []candles.Candle {
		return []candles.Candle{makeTestCandle(1, from)}
	}

	sched, err := NewScheduler(Config{
		Planner:      planner,
		Repo:         repo,
		CandleStore:  store,
		Historical:   hist,
		Calendar:     cal,
		PollInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}

	from := time.Date(2026, 3, 2, 9, 15, 0, 0, candles.LocationIST).UTC()
	to := time.Date(2026, 3, 2, 9, 20, 0, 0, candles.LocationIST).UTC()

	var wg sync.WaitGroup
	results := make([]EnsureResult, 2)
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = sched.EnsureFresh(ctx, 1, "NSE_EQ|INE002A01018", candles.Timeframe1m, from, to, historical.P1UI)
		}(i)
	}
	wg.Wait()

	for i, e := range errs {
		if e != nil {
			t.Fatalf("EnsureFresh[%d] failed: %v", i, e)
		}
	}
	if results[0].JobID == 0 || results[0].JobID != results[1].JobID {
		t.Fatalf("expected shared JobID, got %d and %d", results[0].JobID, results[1].JobID)
	}

	sched.Start(ctx)
	defer sched.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		j, ok := repo.get(results[0].JobID)
		if ok && j.Status == JobStatusCompleted {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	j, _ := repo.get(results[0].JobID)
	if j.Status != JobStatusCompleted {
		t.Fatalf("expected job completed, got %s", j.Status)
	}
	if hist.CallCount() != 1 {
		t.Fatalf("expected exactly 1 vendor request, got %d", hist.CallCount())
	}
}

func TestInterruptedJobRestartResumeAndProgressEvents(t *testing.T) {
	ctx := context.Background()
	cal := marketcal.NewDefaultCalendar()
	planner := newInMemoryPlanner(cal)
	repo := newInMemoryJobStore()
	hist := &fakeHistoricalClient{}
	store := &fakeCandleStore{}

	from := time.Date(2026, 3, 2, 9, 15, 0, 0, candles.LocationIST).UTC()
	to := time.Date(2026, 3, 2, 9, 16, 0, 0, candles.LocationIST).UTC()

	hist.barsFn = func(key string, tf candles.Timeframe, f, t time.Time) []candles.Candle {
		return []candles.Candle{makeTestCandle(1, from)}
	}

	// Simulate crash mid-run: job left in 'running' state.
	jobID := repo.seed(Job{
		StockID:       1,
		InstrumentKey: "NSE_EQ|INE002A01018",
		Timeframe:     candles.Timeframe1m,
		From:          from,
		To:            to,
		Priority:      historical.P1UI,
		Status:        JobStatusRunning,
		Attempts:      1,
		BarsExpected:  2,
	})

	sched, err := NewScheduler(Config{
		Planner:      planner,
		Repo:         repo,
		CandleStore:  store,
		Historical:   hist,
		Calendar:     cal,
		PollInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}

	subCh, unsub := sched.Subscribe()
	defer unsub()

	sched.Start(ctx)
	defer sched.Close()

	var gotCompleted bool
	deadline := time.After(2 * time.Second)
	for !gotCompleted {
		select {
		case ev := <-subCh:
			if ev.JobID == jobID && ev.Status == JobStatusCompleted {
				gotCompleted = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for resumed job %d to complete", jobID)
		}
	}

	j, ok := repo.get(jobID)
	if !ok || j.Status != JobStatusCompleted {
		t.Fatalf("expected resumed job completed, got %+v", j)
	}
	if j.EarliestAvailableAt == nil || !j.EarliestAvailableAt.Equal(from) {
		t.Fatalf("expected earliest_available_at=%s, got %v", from, j.EarliestAvailableAt)
	}
	if len(store.Bars()) != 1 {
		t.Fatalf("expected 1 stored bar, got %d", len(store.Bars()))
	}
}

func TestZeroBarJobExhaustsAndReturnsDataUnavailable(t *testing.T) {
	ctx := context.Background()
	cal := marketcal.NewDefaultCalendar()
	planner := newInMemoryPlanner(cal)
	repo := newInMemoryJobStore()
	hist := &fakeHistoricalClient{barsFn: func(string, candles.Timeframe, time.Time, time.Time) []candles.Candle {
		return nil
	}}
	store := &fakeCandleStore{}

	sched, err := NewScheduler(Config{
		Planner:      planner,
		Repo:         repo,
		CandleStore:  store,
		Historical:   hist,
		Calendar:     cal,
		PollInterval: 5 * time.Millisecond,
		BaseBackoff:  time.Millisecond,
		MaxBackoff:   time.Millisecond,
		MaxAttempts:  5,
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}

	from := time.Date(2026, 3, 2, 9, 15, 0, 0, candles.LocationIST).UTC()
	to := time.Date(2026, 3, 2, 9, 20, 0, 0, candles.LocationIST).UTC()
	res, err := sched.EnsureFresh(ctx, 1, "NSE_EQ|INE002A01018", candles.Timeframe1m, from, to, historical.P1UI)
	if err != nil || !res.BackfillPending {
		t.Fatalf("EnsureFresh expected pending job, got %+v, err=%v", res, err)
	}

	sched.Start(ctx)
	defer sched.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		j, ok := repo.get(res.JobID)
		if ok && j.Status == JobStatusFailed {
			if j.Attempts != 5 {
				t.Fatalf("expected terminal failure after 5 attempts, got %d", j.Attempts)
			}
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	j, _ := repo.get(res.JobID)
	if j.Status != JobStatusFailed {
		t.Fatalf("expected job failed, got %s (attempts=%d)", j.Status, j.Attempts)
	}

	if _, err := sched.EnsureFresh(ctx, 1, "NSE_EQ|INE002A01018", candles.Timeframe1m, from, to, historical.P1UI); !errors.Is(err, ErrDataUnavailable) {
		t.Fatalf("expected ErrDataUnavailable after exhausted retries, got %v", err)
	}
}

func TestFiveFailureCircuitBreakerAndMetrics(t *testing.T) {
	ctx := context.Background()
	cal := marketcal.NewDefaultCalendar()
	planner := newInMemoryPlanner(cal)
	repo := newInMemoryJobStore()
	hist := &fakeHistoricalClient{failNext: 5, errToRet: historical.ErrUpstream}
	store := &fakeCandleStore{}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	var nowAtomic atomic.Int64
	nowAtomic.Store(time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC).UnixNano())

	sched, err := NewScheduler(Config{
		Planner:                 planner,
		Repo:                    repo,
		CandleStore:             store,
		Historical:              hist,
		Calendar:                cal,
		Logger:                  logger,
		CircuitFailureThreshold: 5,
		CircuitOpenDuration:     60 * time.Second,
		Now:                     func() time.Time { return time.Unix(0, nowAtomic.Load()).UTC() },
	})
	if err != nil {
		t.Fatalf("NewScheduler: %v", err)
	}

	g := Gap{
		From:   time.Date(2026, 3, 2, 9, 15, 0, 0, candles.LocationIST).UTC(),
		To:     time.Date(2026, 3, 2, 9, 16, 0, 0, candles.LocationIST).UTC(),
		Reason: gapReasonMissingCandles,
	}

	for i := 0; i < 5; i++ {
		if err := sched.Run(ctx, 1, "NSE_EQ|INE002A01018", candles.Timeframe1m, []Gap{g}, historical.P1UI); err == nil {
			t.Fatalf("expected error on attempt %d", i+1)
		}
	}

	if sched.Metrics().CircuitOpenTotal.Load() != 1 {
		t.Fatalf("expected circuit_open_total=1, got %d", sched.Metrics().CircuitOpenTotal.Load())
	}
	if !strings.Contains(logBuf.String(), "backfill circuit breaker opened") {
		t.Fatalf("expected slog.Warn message, got: %s", logBuf.String())
	}

	// While circuit is open, Run returns ErrCircuitOpen without calling Upstox.
	if err := sched.Run(ctx, 1, "NSE_EQ|INE002A01018", candles.Timeframe1m, []Gap{g}, historical.P1UI); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("expected ErrCircuitOpen, got %v", err)
	}
	if hist.CallCount() != 5 {
		t.Fatalf("expected no Upstox call while circuit open, got %d", hist.CallCount())
	}

	// Advance clock by 61s -> circuit closes and Run succeeds.
	nowAtomic.Add(int64(61 * time.Second))
	hist.barsFn = func(key string, tf candles.Timeframe, f, t time.Time) []candles.Candle {
		return []candles.Candle{makeTestCandle(1, g.From)}
	}
	if err := sched.Run(ctx, 1, "NSE_EQ|INE002A01018", candles.Timeframe1m, []Gap{g}, historical.P1UI); err != nil {
		t.Fatalf("expected Run to succeed after circuit reset, got %v", err)
	}

	prom := sched.Metrics().PrometheusText()
	for _, want := range []string{
		`backfill_jobs_total{status="completed"}`,
		"backfill_gaps_filled_total 1",
		"backfill_bars_written_total 1",
		"backfill_circuit_open_total 1",
	} {
		if !strings.Contains(prom, want) {
			t.Fatalf("PrometheusText missing %q:\n%s", want, prom)
		}
	}
}

func TestBackoffDurationExponentialAndCapped(t *testing.T) {
	base := 2 * time.Second
	maxB := 30 * time.Second
	if got := BackoffDuration(1, base, maxB); got != 2*time.Second {
		t.Fatalf("attempt 1: got %v, want 2s", got)
	}
	if got := BackoffDuration(2, base, maxB); got != 4*time.Second {
		t.Fatalf("attempt 2: got %v, want 4s", got)
	}
	if got := BackoffDuration(3, base, maxB); got != 8*time.Second {
		t.Fatalf("attempt 3: got %v, want 8s", got)
	}
	if got := BackoffDuration(10, base, maxB); got != 30*time.Second {
		t.Fatalf("attempt 10: got %v, want 30s cap", got)
	}
}
