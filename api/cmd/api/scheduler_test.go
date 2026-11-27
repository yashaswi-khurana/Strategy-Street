package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/strategy-street/api/internal/upstox/auth"
)

type fakeStaleMarker struct {
	calls  int
	err    error
	status auth.Status
}

func (f *fakeStaleMarker) MarkStale(ctx context.Context) error {
	f.calls++
	return f.err
}

func (f *fakeStaleMarker) Status() auth.Status {
	return f.status
}

func TestNextDailyISTRun(t *testing.T) {
	loc := istLocation()

	// 02:00 IST -> same day 03:15 IST
	before := time.Date(2026, 11, 27, 2, 0, 0, 0, loc)
	gotBefore := nextDailyISTRun(before, 3, 15, loc)
	wantBefore := time.Date(2026, 11, 27, 3, 15, 0, 0, loc)
	if !gotBefore.Equal(wantBefore) {
		t.Fatalf("expected %v, got %v", wantBefore, gotBefore)
	}

	// 03:15 IST exact -> next day 03:15 IST
	exact := time.Date(2026, 11, 27, 3, 15, 0, 0, loc)
	gotExact := nextDailyISTRun(exact, 3, 15, loc)
	wantNextDay := time.Date(2026, 11, 28, 3, 15, 0, 0, loc)
	if !gotExact.Equal(wantNextDay) {
		t.Fatalf("expected %v, got %v", wantNextDay, gotExact)
	}
}

func TestRunUpstoxStaleTrigger(t *testing.T) {
	t.Run("calls MarkStale and logs structured Warn", func(t *testing.T) {
		var buf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&buf, nil))
		marker := &fakeStaleMarker{status: auth.StatusExpiring}
		scheduled := time.Date(2026, 11, 27, 3, 15, 0, 0, istLocation())

		runUpstoxStaleTrigger(context.Background(), marker, logger, scheduled)

		if marker.calls != 1 {
			t.Fatalf("expected 1 MarkStale call, got %d", marker.calls)
		}

		var entry map[string]any
		if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
			t.Fatalf("decode log: %v", err)
		}
		if entry["level"] != "WARN" {
			t.Fatalf("expected WARN level, got %v", entry["level"])
		}
		if entry["status"] != string(auth.StatusExpiring) {
			t.Fatalf("expected status 'expiring', got %v", entry["status"])
		}
	})

	t.Run("logs Error when MarkStale fails", func(t *testing.T) {
		var buf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&buf, nil))
		marker := &fakeStaleMarker{err: errors.New("db error")}
		scheduled := time.Date(2026, 11, 27, 3, 15, 0, 0, istLocation())

		runUpstoxStaleTrigger(context.Background(), marker, logger, scheduled)

		var entry map[string]any
		if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
			t.Fatalf("decode log: %v", err)
		}
		if entry["level"] != "ERROR" {
			t.Fatalf("expected ERROR level, got %v", entry["level"])
		}
	})
}

func TestStartUpstoxStaleSchedulerCleanShutdown(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	marker := &fakeStaleMarker{status: auth.StatusValid}

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	startUpstoxStaleScheduler(ctx, marker, logger, &wg)

	cancel()
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("scheduler did not shut down cleanly after context cancellation")
	}
}
