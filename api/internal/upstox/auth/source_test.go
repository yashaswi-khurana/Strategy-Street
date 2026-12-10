package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeTokenStore struct {
	mu       sync.RWMutex
	tok      *Token
	getCalls atomic.Int64
	getErr   error
	now      func() time.Time
}

func newFakeTokenStore() *fakeTokenStore {
	return &fakeTokenStore{now: time.Now}
}

func (f *fakeTokenStore) Upsert(ctx context.Context, tok Token) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := tok
	f.tok = &cp
	return nil
}

func (f *fakeTokenStore) Get(ctx context.Context) (Token, error) {
	f.getCalls.Add(1)
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.getErr != nil {
		return Token{}, f.getErr
	}
	if f.tok == nil {
		return Token{}, ErrTokenMissing
	}
	return *f.tok, nil
}

func (f *fakeTokenStore) MarkStale(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tok == nil {
		return nil
	}
	cutoff := f.now().UTC().Add(30 * time.Minute)
	if cutoff.Before(f.tok.ExpiresAt) {
		f.tok.ExpiresAt = cutoff
	}
	return nil
}

func TestTokenSource_TokenAndStatus(t *testing.T) {
	now := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	currentNow := now
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return currentNow
	}

	store := newFakeTokenStore()
	store.now = clock
	ts := NewTokenSource(store, nil, WithClock(clock))

	// 1. Missing
	if got := ts.Status(); got != StatusMissing {
		t.Fatalf("Status = %s, want missing", got)
	}
	if _, err := ts.Token(context.Background()); !errors.Is(err, ErrTokenMissing) {
		t.Fatalf("Token = %v, want ErrTokenMissing", err)
	}

	// 2. Valid (now < expires_at - 1h)
	_ = store.Upsert(context.Background(), Token{
		AccessToken: "tok-valid",
		UserID:      "U1",
		IssuedAt:    now,
		ExpiresAt:   now.Add(2 * time.Hour),
	})
	// Token(ctx) must refresh from DB without needing manual Refresh().
	tok, err := ts.Token(context.Background())
	if err != nil {
		t.Fatalf("Token failed: %v", err)
	}
	if tok != "tok-valid" {
		t.Fatalf("got %q, want tok-valid", tok)
	}
	if got := ts.Status(); got != StatusValid {
		t.Fatalf("Status = %s, want valid", got)
	}

	// 3. Expiring (within 1h, > 5m)
	mu.Lock()
	currentNow = now.Add(90 * time.Minute) // 30m left
	mu.Unlock()

	if got := ts.Status(); got != StatusExpiring {
		t.Fatalf("Status = %s, want expiring", got)
	}
	tok, err = ts.Token(context.Background())
	if err != nil {
		t.Fatalf("Token in expiring window should succeed: %v", err)
	}
	if tok != "tok-valid" {
		t.Fatalf("got %q, want tok-valid", tok)
	}

	// 4. Expired (within 5m buffer: exactly at expires_at - 5m)
	mu.Lock()
	currentNow = now.Add(2*time.Hour - 5*time.Minute)
	mu.Unlock()

	if got := ts.Status(); got != StatusExpired {
		t.Fatalf("Status = %s, want expired", got)
	}
	if _, err := ts.Token(context.Background()); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("Token = %v, want ErrTokenExpired", err)
	}

	// 5. Verify Token() refreshes from DB (never memory-only)
	callsBefore := store.getCalls.Load()
	_ = store.Upsert(context.Background(), Token{
		AccessToken: "tok-refreshed",
		UserID:      "U1",
		IssuedAt:    currentNow,
		ExpiresAt:   currentNow.Add(3 * time.Hour),
	})
	tok, err = ts.Token(context.Background())
	if err != nil {
		t.Fatalf("Token after DB update failed: %v", err)
	}
	if tok != "tok-refreshed" {
		t.Fatalf("got %q, want tok-refreshed", tok)
	}
	if store.getCalls.Load() <= callsBefore {
		t.Fatalf("expected Token() to query DB")
	}

	// 6. MarkStale transitions valid -> expiring
	if err := ts.MarkStale(context.Background()); err != nil {
		t.Fatalf("MarkStale: %v", err)
	}
	if got := ts.Status(); got != StatusExpiring {
		t.Fatalf("Status after MarkStale = %s, want expiring", got)
	}
}

func TestTokenSource_StartCloseAndStaleAlert(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	var mu sync.Mutex
	currentNow := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return currentNow
	}

	store := newFakeTokenStore()
	store.now = clock
	_ = store.Upsert(context.Background(), Token{
		AccessToken: "secret-bg-token",
		UserID:      "U1",
		IssuedAt:    currentNow,
		ExpiresAt:   currentNow.Add(30 * time.Minute),
	})

	ts := NewTokenSource(store, logger, WithClock(clock), WithRefreshInterval(10*time.Millisecond))
	ts.Start(context.Background())

	// Wait briefly for initial check, then advance clock > 1h while keeping token in expiring state.
	time.Sleep(25 * time.Millisecond)
	mu.Lock()
	currentNow = currentNow.Add(65 * time.Minute)
	_ = store.Upsert(context.Background(), Token{
		AccessToken: "secret-bg-token",
		UserID:      "U1",
		IssuedAt:    currentNow,
		ExpiresAt:   currentNow.Add(20 * time.Minute),
	})
	mu.Unlock()

	time.Sleep(35 * time.Millisecond)
	ts.Close()
	ts.Close() // idempotent

	logged := buf.String()
	if strings.Contains(logged, "secret-bg-token") {
		t.Fatalf("background logger leaked token: %s", logged)
	}
	if !strings.Contains(logged, "expiring for over 1 hour") {
		t.Fatalf("expected >1h expiring alert in logs, got: %s", logged)
	}
}

func TestTokenSource_Concurrency100Goroutines(t *testing.T) {
	now := time.Now().UTC()
	store := newFakeTokenStore()
	_ = store.Upsert(context.Background(), Token{
		AccessToken: "concurrent-token-0",
		UserID:      "U1",
		IssuedAt:    now,
		ExpiresAt:   now.Add(4 * time.Hour),
	})

	ts := NewTokenSource(store, nil, WithRefreshInterval(5*time.Millisecond))
	if err := ts.Refresh(context.Background()); err != nil {
		t.Fatalf("initial Refresh() unexpected error: %v", err)
	}
	ts.Start(context.Background())
	defer ts.Close()

	const workers = 100
	var wg sync.WaitGroup
	wg.Add(workers)

	for i := 0; i < workers; i++ {
		i := i
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				switch (i + j) % 4 {
				case 0:
					tok, err := ts.Token(context.Background())
					if err != nil {
						t.Errorf("Token() unexpected error: %v", err)
					}
					if !strings.HasPrefix(tok, "concurrent-token-") {
						t.Errorf("unexpected token %q", tok)
					}
				case 1:
					st := ts.Status()
					if st != StatusValid && st != StatusExpiring {
						t.Errorf("unexpected status %s", st)
					}
				case 2:
					if err := ts.Refresh(context.Background()); err != nil {
						t.Errorf("Refresh() unexpected error: %v", err)
					}
				case 3:
					_ = store.Upsert(context.Background(), Token{
						AccessToken: fmt.Sprintf("concurrent-token-%d", i),
						UserID:      "U1",
						IssuedAt:    now,
						ExpiresAt:   now.Add(4 * time.Hour),
					})
				}
			}
		}()
	}

	wg.Wait()
}
