package fetchflight

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/strategy-street/api/internal/store/candles"
)

func fetchTestBar(stockID int, at time.Time) candles.Candle {
	bar, _ := candles.NewCandleFromFloats(stockID, at, 100, 101, 99, 100, 10, 0)
	return bar
}

func TestGroupCoalescesConcurrentCalls(t *testing.T) {
	group := New()
	key := NewKey(7, candles.Timeframe1m, time.Now().UTC(), time.Now().UTC().Add(time.Minute))
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	fetch := func() ([]candles.Candle, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return []candles.Candle{fetchTestBar(7, time.Now().UTC())}, nil
	}

	const callers = 8
	var wg sync.WaitGroup
	results := make([][]candles.Candle, callers)
	errs := make([]error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = group.Do(context.Background(), key, fetch)
		}(i)
	}

	<-started
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("fetch calls = %d, want 1", got)
	}
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("caller %d error: %v", i, errs[i])
		}
		if len(results[i]) != 1 {
			t.Fatalf("caller %d bars = %d, want 1", i, len(results[i]))
		}
	}
}

func TestGroupSeparateKeys(t *testing.T) {
	group := New()
	now := time.Now().UTC()
	var calls atomic.Int32
	fetch := func() ([]candles.Candle, error) {
		calls.Add(1)
		return []candles.Candle{fetchTestBar(7, now)}, nil
	}
	keyA := NewKey(7, candles.Timeframe1m, now, now.Add(time.Minute))
	keyB := NewKey(8, candles.Timeframe1m, now, now.Add(time.Minute))
	if _, err := group.Do(context.Background(), keyA, fetch); err != nil {
		t.Fatalf("keyA: %v", err)
	}
	if _, err := group.Do(context.Background(), keyB, fetch); err != nil {
		t.Fatalf("keyB: %v", err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("fetch calls = %d, want 2", got)
	}
}

func TestGroupSharesErrors(t *testing.T) {
	group := New()
	key := NewKey(7, candles.Timeframe1m, time.Now().UTC(), time.Now().UTC().Add(time.Minute))
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var calls atomic.Int32
	wantErr := errors.New("vendor down")
	fetch := func() ([]candles.Candle, error) {
		calls.Add(1)
		once.Do(func() { close(started) })
		<-release
		return nil, wantErr
	}

	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = group.Do(context.Background(), key, fetch)
		}(i)
	}
	<-started
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("fetch calls = %d, want 1", got)
	}
	for i, err := range errs {
		if !errors.Is(err, wantErr) {
			t.Fatalf("caller %d error = %v, want %v", i, err, wantErr)
		}
	}
}

func TestGroupFollowerCancellationDoesNotCancelLeader(t *testing.T) {
	group := New()
	key := NewKey(7, candles.Timeframe1m, time.Now().UTC(), time.Now().UTC().Add(time.Minute))
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var calls atomic.Int32
	fetch := func() ([]candles.Candle, error) {
		calls.Add(1)
		once.Do(func() { close(started) })
		<-release
		return []candles.Candle{fetchTestBar(7, time.Now().UTC())}, nil
	}

	leaderDone := make(chan error, 1)
	go func() {
		_, err := group.Do(context.Background(), key, fetch)
		leaderDone <- err
	}()
	<-started

	followerCtx, cancel := context.WithCancel(context.Background())
	followerDone := make(chan error, 1)
	go func() {
		_, err := group.Do(followerCtx, key, fetch)
		followerDone <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()

	if err := <-followerDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("follower error = %v, want context.Canceled", err)
	}
	close(release)
	if err := <-leaderDone; err != nil {
		t.Fatalf("leader error: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("fetch calls = %d, want 1", got)
	}
}
