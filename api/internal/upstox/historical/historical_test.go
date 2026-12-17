package historical

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/strategy-street/api/internal/requestid"
	"github.com/strategy-street/api/internal/store/candles"
	"golang.org/x/time/rate"
)

type staticTokenProvider struct {
	token string
	err   error
}

func (s staticTokenProvider) Token(ctx context.Context) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	return s.token, nil
}

func TestTimeframeMapping(t *testing.T) {
	cases := []struct {
		tf       candles.Timeframe
		unit     string
		interval string
		maxDays  int
	}{
		{candles.Timeframe1s, "seconds", "1", 1},
		{candles.Timeframe1m, "minutes", "1", 30},
		{candles.Timeframe3m, "minutes", "3", 30},
		{candles.Timeframe5m, "minutes", "5", 30},
		{candles.Timeframe10m, "minutes", "10", 30},
		{candles.Timeframe15m, "minutes", "15", 30},
		{candles.Timeframe30m, "minutes", "30", 30},
		{candles.Timeframe1h, "hours", "1", 90},
		{candles.Timeframe3h, "hours", "3", 90},
		{candles.Timeframe1d, "days", "1", 365},
		{candles.Timeframe15d, "days", "15", 365},
		{candles.Timeframe1mo, "months", "1", 5 * 365},
		{candles.Timeframe6mo, "months", "6", 10 * 365},
		{candles.Timeframe1y, "months", "12", 10 * 365},
	}

	for _, tc := range cases {
		t.Run(string(tc.tf), func(t *testing.T) {
			spec, err := mapTimeframe(tc.tf)
			if err != nil {
				t.Fatalf("mapTimeframe(%s) unexpected error: %v", tc.tf, err)
			}
			if spec.unit != tc.unit || spec.interval != tc.interval || spec.maxSpanDays != tc.maxDays {
				t.Fatalf("got %+v, want unit=%s interval=%s maxDays=%d", spec, tc.unit, tc.interval, tc.maxDays)
			}
		})
	}

	if _, err := mapTimeframe(candles.Timeframe("2m")); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest for unsupported timeframe, got %v", err)
	}
}

func TestWindowSplitting_AndIntradayToday(t *testing.T) {
	now := time.Date(2026, 6, 15, 11, 0, 0, 0, candles.LocationIST)

	t.Run("6_month_1m_splits_into_at_least_6_calls", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success","data":{"candles":[]}}`))
		}))
		defer srv.Close()

		c, err := NewClient(Config{
			BaseURL: srv.URL,
			Limiter: rate.NewLimiter(rate.Inf, 100),
			Tokens:  staticTokenProvider{token: "tok"},
			Now:     func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		defer func() { _ = c.Close() }()

		from := time.Date(2026, 1, 1, 9, 15, 0, 0, candles.LocationIST)
		to := time.Date(2026, 7, 1, 15, 30, 0, 0, candles.LocationIST)
		if _, err := c.Fetch(context.Background(), "NSE_EQ|INE002A01018", candles.Timeframe1m, from, to, P3Background); err != nil {
			t.Fatalf("Fetch failed: %v", err)
		}
		if got := calls.Load(); got < 6 {
			t.Fatalf("expected >= 6 split calls for 6-month 1m fetch, got %d", got)
		}
	})

	t.Run("intraday_today_1m_uses_intraday_endpoint", func(t *testing.T) {
		var gotPath string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.EscapedPath()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success","data":{"candles":[]}}`))
		}))
		defer srv.Close()

		c, err := NewClient(Config{
			BaseURL: srv.URL,
			Limiter: rate.NewLimiter(rate.Inf, 10),
			Tokens:  staticTokenProvider{token: "tok"},
			Now:     func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		defer func() { _ = c.Close() }()

		from := time.Date(2026, 6, 15, 9, 15, 0, 0, candles.LocationIST)
		to := time.Date(2026, 6, 15, 10, 45, 0, 0, candles.LocationIST)
		if _, err := c.Fetch(context.Background(), "NSE_EQ|INE002A01018", candles.Timeframe1m, from, to, P1UI); err != nil {
			t.Fatalf("Fetch failed: %v", err)
		}
		if !strings.Contains(gotPath, "/v3/historical-candle/intraday/") {
			t.Fatalf("expected intraday endpoint path, got %q", gotPath)
		}
	})
}

func TestNormalizeAndDeduplicateCandles(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"status":"success",
			"data":{
				"candles":[
					["2026-01-02T09:16:00+05:30", 101.0, 102.0, 100.5, 101.5, 500, 10],
					["2026-01-02T09:15:00+05:30", 100.0, 101.0, 99.5, 100.2, 100, 0],
					["2026-01-02T09:15:00+05:30", 100.0, 101.0, 99.5, 100.9, 250, 5]
				]
			}
		}`))
	}))
	defer srv.Close()

	metrics := NewMetrics()
	c, err := NewClient(Config{
		BaseURL: srv.URL,
		Limiter: rate.NewLimiter(rate.Inf, 10),
		Tokens:  staticTokenProvider{token: "tok"},
		Metrics: metrics,
	})
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	defer func() { _ = c.Close() }()

	from := time.Date(2026, 1, 2, 0, 0, 0, 0, candles.LocationIST)
	to := time.Date(2026, 1, 2, 23, 59, 0, 0, candles.LocationIST)
	bars, err := c.Fetch(context.Background(), "NSE_EQ|INE002A01018", candles.Timeframe1m, from, to, P1UI)
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	if len(bars) != 2 {
		t.Fatalf("expected 2 deduplicated bars, got %d", len(bars))
	}
	if !bars[0].BucketTime.Before(bars[1].BucketTime) {
		t.Fatalf("expected oldest-first sorting: %v vs %v", bars[0].BucketTime, bars[1].BucketTime)
	}
	close0, err := bars[0].CloseFloat()
	if err != nil {
		t.Fatalf("CloseFloat failed: %v", err)
	}
	if close0 != 100.9 || bars[0].Volume != 250 || bars[0].OI != 5 {
		t.Fatalf("expected last duplicate to be kept (close=100.9, vol=250, oi=5), got close=%v vol=%d oi=%d", close0, bars[0].Volume, bars[0].OI)
	}
	if got := metrics.DuplicateBarsTotal.Load(); got != 1 {
		t.Fatalf("DuplicateBarsTotal = %d, want 1", got)
	}
}

func TestRateLimiter_10ConcurrentFetches(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 4s rate-limit timing test in -short mode")
	}

	var mu sync.Mutex
	var timestamps []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		timestamps = append(timestamps, time.Now())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"candles":[]}}`))
	}))
	defer srv.Close()

	c, err := NewClient(Config{
		BaseURL: srv.URL,
		Limiter: rate.NewLimiter(rate.Limit(2), 1),
		Tokens:  staticTokenProvider{token: "tok"},
	})
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	defer func() { _ = c.Close() }()

	from := time.Date(2026, 1, 2, 0, 0, 0, 0, candles.LocationIST)
	to := time.Date(2026, 1, 2, 23, 59, 0, 0, candles.LocationIST)

	start := time.Now()
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := c.Fetch(context.Background(), "NSE_EQ|INE002A01018", candles.Timeframe1m, from, to, P2PaperWarmup)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	elapsed := time.Since(start)

	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Fetch failed: %v", err)
		}
	}
	if elapsed < 4*time.Second {
		t.Fatalf("10 concurrent fetches took %v, expected >= 4s at 2 RPS", elapsed)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(timestamps) != 10 {
		t.Fatalf("expected 10 server hits, got %d", len(timestamps))
	}
	for i := 0; i < len(timestamps); i++ {
		countInWindow := 0
		for j := i; j < len(timestamps); j++ {
			if timestamps[j].Sub(timestamps[i]) < 950*time.Millisecond {
				countInWindow++
			}
		}
		if countInWindow > 2 {
			t.Fatalf("sliding 1s window exceeded 2 reqs: %d requests within 950ms starting at idx %d", countInWindow, i)
		}
	}
}

func TestPriorityScheduler_P1Overtakes20QueuedP3s(t *testing.T) {
	gate := make(chan struct{})
	firstStarted := make(chan struct{})
	var firstOnce sync.Once

	var mu sync.Mutex
	var order []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstOnce.Do(func() {
			close(firstStarted)
			<-gate
		})
		key := r.URL.Path
		mu.Lock()
		order = append(order, key)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"candles":[]}}`))
	}))
	defer srv.Close()

	// Single worker ensures strict deterministic ordering after the in-flight P3 blocker.
	c, err := NewClient(Config{
		BaseURL: srv.URL,
		Limiter: rate.NewLimiter(rate.Inf, 100),
		Tokens:  staticTokenProvider{token: "tok"},
		Workers: 1,
	})
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	defer func() { _ = c.Close() }()

	from := time.Date(2026, 1, 2, 0, 0, 0, 0, candles.LocationIST)
	to := time.Date(2026, 1, 2, 23, 59, 0, 0, candles.LocationIST)

	var wg sync.WaitGroup
	// Launch blocker P3 job first so worker is occupied on the gate.
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = c.Fetch(context.Background(), "P3_BLOCKER", candles.Timeframe1m, from, to, P3Background)
	}()
	<-firstStarted

	// Queue 20 P3 jobs behind the blocker.
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, _ = c.Fetch(context.Background(), fmt.Sprintf("P3_%02d", idx), candles.Timeframe1m, from, to, P3Background)
		}(i)
	}

	// Wait until all 20 P3 jobs are queued.
	deadline := time.Now().Add(2 * time.Second)
	for c.Metrics().QueueDepth(P3Background) < 20 {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for 20 P3 jobs to queue, depth=%d", c.Metrics().QueueDepth(P3Background))
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Enqueue P1UI job while 20 P3s are waiting.
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = c.Fetch(context.Background(), "P1_FAST", candles.Timeframe1m, from, to, P1UI)
	}()
	for c.Metrics().QueueDepth(P1UI) < 1 {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for P1 job to queue")
		}
		time.Sleep(5 * time.Millisecond)
	}

	close(gate)
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(order) != 22 {
		t.Fatalf("expected 22 completed requests, got %d", len(order))
	}
	if !strings.Contains(order[1], "P1_FAST") {
		t.Fatalf("expected P1_FAST at index 1 (immediately after blocker), got order[0]=%s order[1]=%s", order[0], order[1])
	}
}

func TestPriorityScheduler_P1BurstCapsBeforeStarvingP2(t *testing.T) {
	var mu sync.Mutex
	var order []Priority
	s := newPriorityScheduler(1, 30*time.Second, time.Now, NewMetrics())
	defer func() { _ = s.close() }()

	// Enqueue 4 P1UI and 1 P2PaperWarmup while worker is held by a blocker.
	gate := make(chan struct{})
	started := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = s.enqueueAndWait(context.Background(), P3Background, func(_ context.Context, _ time.Duration) ([]candles.Candle, error) {
			close(started)
			<-gate
			return nil, nil
		})
	}()
	<-started

	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = s.enqueueAndWait(context.Background(), P1UI, func(_ context.Context, _ time.Duration) ([]candles.Candle, error) {
				mu.Lock()
				order = append(order, P1UI)
				mu.Unlock()
				return nil, nil
			})
		}()
	}
	for {
		s.mu.Lock()
		n := len(s.queues[P1UI])
		s.mu.Unlock()
		if n == 4 {
			break
		}
		time.Sleep(time.Millisecond)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = s.enqueueAndWait(context.Background(), P2PaperWarmup, func(_ context.Context, _ time.Duration) ([]candles.Candle, error) {
			mu.Lock()
			order = append(order, P2PaperWarmup)
			mu.Unlock()
			return nil, nil
		})
	}()
	for {
		s.mu.Lock()
		n := len(s.queues[P2PaperWarmup])
		s.mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}

	close(gate)
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(order) != 5 {
		t.Fatalf("expected 5 jobs, got %d", len(order))
	}
	// P2PaperWarmup must run after at most maxP1BurstWhenP2Waiting (2) P1UI jobs.
	if order[2] != P2PaperWarmup {
		t.Fatalf("expected P2PaperWarmup at index 2 after 2 P1UI jobs, got order=%v", order)
	}
}

func TestPriorityScheduler_P3StarvationPromotion(t *testing.T) {
	var clockMu sync.Mutex
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advanceClock := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	gate := make(chan struct{})
	firstStarted := make(chan struct{})
	var firstOnce sync.Once

	var mu sync.Mutex
	var order []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstOnce.Do(func() {
			close(firstStarted)
			<-gate
		})
		mu.Lock()
		order = append(order, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"candles":[]}}`))
	}))
	defer srv.Close()

	c, err := NewClient(Config{
		BaseURL:         srv.URL,
		Limiter:         rate.NewLimiter(rate.Inf, 100),
		Tokens:          staticTokenProvider{token: "tok"},
		Workers:         1,
		StarvationAfter: 60 * time.Second,
		Now:             nowFn,
	})
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	defer func() { _ = c.Close() }()

	from := time.Date(2026, 1, 2, 0, 0, 0, 0, candles.LocationIST)
	to := time.Date(2026, 1, 2, 23, 59, 0, 0, candles.LocationIST)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = c.Fetch(context.Background(), "BLOCKER", candles.Timeframe1m, from, to, P1UI)
	}()
	<-firstStarted

	// Enqueue P3 at T+0, then advance clock >60s, then enqueue P1.
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = c.Fetch(context.Background(), "P3_AGED", candles.Timeframe1m, from, to, P3Background)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for c.Metrics().QueueDepth(P3Background) < 1 {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for P3_AGED to queue")
		}
		time.Sleep(5 * time.Millisecond)
	}

	advanceClock(61 * time.Second)

	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = c.Fetch(context.Background(), "P1_NEW", candles.Timeframe1m, from, to, P1UI)
	}()
	for c.Metrics().QueueDepth(P1UI) < 1 {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for P1_NEW to queue")
		}
		time.Sleep(5 * time.Millisecond)
	}

	close(gate)
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(order) != 3 {
		t.Fatalf("expected 3 completed requests, got %d", len(order))
	}
	if !strings.Contains(order[1], "P3_AGED") {
		t.Fatalf("expected aged P3 to be promoted ahead of P1_NEW, got order=%v", order)
	}
}

func TestRetryPolicy_429_401_5xx_AndCancel(t *testing.T) {
	from := time.Date(2026, 1, 2, 0, 0, 0, 0, candles.LocationIST)
	to := time.Date(2026, 1, 2, 23, 59, 0, 0, candles.LocationIST)

	t.Run("429_retries_3_times_returns_ErrRateLimited", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()

		c, err := NewClient(Config{
			BaseURL:     srv.URL,
			Limiter:     rate.NewLimiter(rate.Inf, 100),
			Tokens:      staticTokenProvider{token: "tok"},
			BaseBackoff: 5 * time.Millisecond,
			MaxBackoff:  20 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		defer func() { _ = c.Close() }()

		_, err = c.Fetch(context.Background(), "NSE_EQ|TEST", candles.Timeframe1m, from, to, P1UI)
		if !errors.Is(err, ErrRateLimited) {
			t.Fatalf("expected ErrRateLimited, got %v", err)
		}
		if got := attempts.Load(); got != 3 {
			t.Fatalf("expected 3 attempts on 429, got %d", got)
		}
	})

	t.Run("401_fails_in_1_attempt_returns_ErrUnauthorized", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer srv.Close()

		c, err := NewClient(Config{
			BaseURL:     srv.URL,
			Limiter:     rate.NewLimiter(rate.Inf, 100),
			Tokens:      staticTokenProvider{token: "tok"},
			BaseBackoff: 5 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		defer func() { _ = c.Close() }()

		_, err = c.Fetch(context.Background(), "NSE_EQ|TEST", candles.Timeframe1m, from, to, P1UI)
		if !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("expected ErrUnauthorized, got %v", err)
		}
		if got := attempts.Load(); got != 1 {
			t.Fatalf("expected 1 attempt on 401, got %d", got)
		}
	})

	t.Run("5xx_retries_and_succeeds_or_returns_ErrUpstream", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if attempts.Add(1) < 3 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success","data":{"candles":[]}}`))
		}))
		defer srv.Close()

		c, err := NewClient(Config{
			BaseURL:     srv.URL,
			Limiter:     rate.NewLimiter(rate.Inf, 100),
			Tokens:      staticTokenProvider{token: "tok"},
			BaseBackoff: 5 * time.Millisecond,
			MaxBackoff:  20 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		defer func() { _ = c.Close() }()

		if _, err := c.Fetch(context.Background(), "NSE_EQ|TEST", candles.Timeframe1m, from, to, P1UI); err != nil {
			t.Fatalf("expected eventual success on 3rd attempt, got %v", err)
		}
		if got := attempts.Load(); got != 3 {
			t.Fatalf("expected 3 attempts, got %d", got)
		}
	})

	t.Run("cancelled_context_returns_under_100ms_without_retry", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()

		c, err := NewClient(Config{
			BaseURL:     srv.URL,
			Limiter:     rate.NewLimiter(rate.Inf, 100),
			Tokens:      staticTokenProvider{token: "tok"},
			BaseBackoff: 5 * time.Second, // long backoff to prove cancel aborts immediately
			MaxBackoff:  30 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewClient failed: %v", err)
		}
		defer func() { _ = c.Close() }()

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()

		start := time.Now()
		_, err = c.Fetch(ctx, "NSE_EQ|TEST", candles.Timeframe1m, from, to, P1UI)
		elapsed := time.Since(start)

		if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context cancellation error, got %v", err)
		}
		if elapsed >= 100*time.Millisecond {
			t.Fatalf("cancelled Fetch took %v, expected < 100ms", elapsed)
		}
		if got := attempts.Load(); got > 1 {
			t.Fatalf("expected at most 1 attempt before cancel, got %d", got)
		}
	})
}

func TestMetricsAndStructuredSlog(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"candles":[["2026-01-02T09:15:00+05:30",100,101,99,100.5,10,0]]}}`))
	}))
	defer srv.Close()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	metrics := NewMetrics()

	c, err := NewClient(Config{
		BaseURL: srv.URL,
		Limiter: rate.NewLimiter(rate.Inf, 10),
		Tokens:  staticTokenProvider{token: "tok"},
		Logger:  logger,
		Metrics: metrics,
	})
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	defer func() { _ = c.Close() }()

	ctx := requestid.With(context.Background(), "req-abc-123")
	from := time.Date(2026, 1, 2, 0, 0, 0, 0, candles.LocationIST)
	to := time.Date(2026, 1, 2, 23, 59, 0, 0, candles.LocationIST)

	if _, err := c.Fetch(ctx, "NSE_EQ|RELIANCE", candles.Timeframe1m, from, to, P1UI); err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}

	prom := metrics.PrometheusText()
	for _, want := range []string{
		`upstox_requests_total{priority="p1_ui",outcome="success"} 1`,
		`upstox_queue_depth{priority="p1_ui"} 0`,
		`upstox_wait_duration_seconds_count 1`,
		`upstox_duplicate_bars_total 0`,
	} {
		if !strings.Contains(prom, want) {
			t.Fatalf("PrometheusText missing %q:\n%s", want, prom)
		}
	}

	var logEntry map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(logBuf.Bytes()), &logEntry); err != nil {
		t.Fatalf("unmarshal slog JSON %q: %v", logBuf.String(), err)
	}
	for _, field := range []string{"request_id", "instrument", "timeframe", "priority", "wait_ms"} {
		if _, ok := logEntry[field]; !ok {
			t.Fatalf("slog entry missing field %q: %v", field, logEntry)
		}
	}
	if logEntry["request_id"] != "req-abc-123" {
		t.Fatalf("request_id = %v, want req-abc-123", logEntry["request_id"])
	}
}
