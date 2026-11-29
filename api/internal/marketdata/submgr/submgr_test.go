package submgr

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/strategy-street/api/internal/upstox/feed"
)

type fakeFeed struct {
	mu      sync.Mutex
	subCalls [][]string
	unsubCalls [][]string
	active  map[string]feed.Mode
	subErr  error
	unsubErr error
}

func newFakeFeed() *fakeFeed {
	return &fakeFeed{
		active: make(map[string]feed.Mode),
	}
}

func (f *fakeFeed) Subscribe(_ context.Context, keys []string, mode feed.Mode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.subErr != nil {
		return f.subErr
	}
	cp := append([]string(nil), keys...)
	f.subCalls = append(f.subCalls, cp)
	for _, k := range keys {
		f.active[k] = mode
	}
	return nil
}

func (f *fakeFeed) Unsubscribe(_ context.Context, keys []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.unsubErr != nil {
		return f.unsubErr
	}
	cp := append([]string(nil), keys...)
	f.unsubCalls = append(f.unsubCalls, cp)
	for _, k := range keys {
		delete(f.active, k)
	}
	return nil
}

func (f *fakeFeed) counts() (subs, unsubs int, activeLen int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.subCalls), len(f.unsubCalls), len(f.active)
}

type simClock struct {
	mu  sync.Mutex
	now time.Time
}

func newSimClock(t time.Time) *simClock {
	return &simClock{now: t.UTC()}
}

func (c *simClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *simClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func testResolver() KeyResolver {
	keys := map[int32]string{
		1: "NSE_EQ|INE467B01029", // TCS
		2: "NSE_EQ|INE002A01018", // RELIANCE
		3: "NSE_EQ|INE040A01034", // HDFCBANK
	}
	return KeyResolverFunc(func(_ context.Context, stockID int32) (string, error) {
		k, ok := keys[stockID]
		if !ok {
			return "", errors.New("unknown stock")
		}
		return k, nil
	})
}

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func TestTwoClientsOneVendorSubscribeAndLinger(t *testing.T) {
	clk := newSimClock(time.Date(2026, 1, 1, 9, 15, 0, 0, time.UTC))
	ff := newFakeFeed()
	mgr, err := New(Config{
		Feed:     ff,
		Resolver: testResolver(),
		Linger:   30 * time.Second,
		Clock:    clk,
	})
	require.NoError(t, err)

	ctx := context.Background()
	v1 := Source{Kind: SourceView, ID: "conn-1"}
	v2 := Source{Kind: SourceView, ID: "conn-2"}

	// Two clients subscribe to TCS (stockID=1).
	require.NoError(t, mgr.Acquire(ctx, v1, 1))
	require.NoError(t, mgr.Acquire(ctx, v2, 1))

	subs, unsubs, active := ff.counts()
	assert.Equal(t, 1, subs, "two clients on TCS must produce exactly one vendor subscribe")
	assert.Equal(t, 0, unsubs)
	assert.Equal(t, 1, active)

	snap := mgr.Snapshot()
	require.Len(t, snap, 1)
	assert.Equal(t, 2, snap[0].ViewRefs)
	assert.Equal(t, 0, snap[0].PaperRefs)
	assert.Nil(t, snap[0].IdleSince)

	// Closing one keeps TCS subscribed.
	mgr.Release(v1, 1)
	require.NoError(t, mgr.Sweep(ctx))
	subs, unsubs, active = ff.counts()
	assert.Equal(t, 1, subs)
	assert.Equal(t, 0, unsubs)
	assert.Equal(t, 1, active)

	// Closing second starts 30s linger; immediate sweep does not unsubscribe.
	mgr.Release(v2, 1)
	require.NoError(t, mgr.Sweep(ctx))
	_, unsubs, active = ff.counts()
	assert.Equal(t, 0, unsubs)
	assert.Equal(t, 1, active)

	// Advance 29s: still lingering.
	clk.Advance(29 * time.Second)
	require.NoError(t, mgr.Sweep(ctx))
	_, unsubs, active = ff.counts()
	assert.Equal(t, 0, unsubs)
	assert.Equal(t, 1, active)

	// Advance 1s (total 30s): unsubscribed and removed.
	clk.Advance(1 * time.Second)
	require.NoError(t, mgr.Sweep(ctx))
	_, unsubs, active = ff.counts()
	assert.Equal(t, 1, unsubs)
	assert.Equal(t, 0, active)
	assert.Empty(t, mgr.Snapshot())
}

func TestPaperDeploymentHoldsSubscriptionWhenViewsClose(t *testing.T) {
	clk := newSimClock(time.Date(2026, 1, 1, 9, 15, 0, 0, time.UTC))
	ff := newFakeFeed()
	mgr, err := New(Config{
		Feed:     ff,
		Resolver: testResolver(),
		Linger:   30 * time.Second,
		Clock:    clk,
	})
	require.NoError(t, err)

	ctx := context.Background()
	view1 := Source{Kind: SourceView, ID: "conn-1"}
	paper1 := Source{Kind: SourcePaper, ID: "deploy-42"}

	require.NoError(t, mgr.Acquire(ctx, paper1, 1))
	require.NoError(t, mgr.Acquire(ctx, view1, 1))

	// View closes; paper still holds TCS.
	mgr.Release(view1, 1)
	clk.Advance(60 * time.Second)
	require.NoError(t, mgr.Sweep(ctx))

	subs, unsubs, active := ff.counts()
	assert.Equal(t, 1, subs)
	assert.Equal(t, 0, unsubs)
	assert.Equal(t, 1, active)

	snap := mgr.Snapshot()
	require.Len(t, snap, 1)
	assert.Equal(t, 0, snap[0].ViewRefs)
	assert.Equal(t, 1, snap[0].PaperRefs)
	assert.Nil(t, snap[0].IdleSince)

	// Paper stops; after 30s linger, TCS is unsubscribed.
	mgr.Release(paper1, 1)
	clk.Advance(30 * time.Second)
	require.NoError(t, mgr.Sweep(ctx))

	_, unsubs, active = ff.counts()
	assert.Equal(t, 1, unsubs)
	assert.Equal(t, 0, active)
	assert.Empty(t, mgr.Snapshot())
}

func TestReacquireDuringLingerCancelsUnsubscribe(t *testing.T) {
	clk := newSimClock(time.Date(2026, 1, 1, 9, 15, 0, 0, time.UTC))
	ff := newFakeFeed()
	mgr, err := New(Config{
		Feed:     ff,
		Resolver: testResolver(),
		Linger:   30 * time.Second,
		Clock:    clk,
	})
	require.NoError(t, err)

	ctx := context.Background()
	v1 := Source{Kind: SourceView, ID: "conn-1"}
	v2 := Source{Kind: SourceView, ID: "conn-2"}

	require.NoError(t, mgr.Acquire(ctx, v1, 1))
	mgr.Release(v1, 1)

	clk.Advance(15 * time.Second)
	require.NoError(t, mgr.Acquire(ctx, v2, 1))

	clk.Advance(30 * time.Second)
	require.NoError(t, mgr.Sweep(ctx))

	subs, unsubs, active := ff.counts()
	assert.Equal(t, 1, subs, "re-acquire during linger should not re-subscribe")
	assert.Equal(t, 0, unsubs)
	assert.Equal(t, 1, active)
}

func TestReleaseAllAndSweepLoopLifecycle(t *testing.T) {
	ff := newFakeFeed()
	mgr, err := New(Config{
		Feed:          ff,
		Resolver:      testResolver(),
		HasLingerZero: true,
		SweepInterval: 10 * time.Millisecond,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	mgr.Start(ctx)
	defer func() {
		cancel()
		mgr.Close()
	}()

	v1 := Source{Kind: SourceView, ID: "conn-1"}
	require.NoError(t, mgr.Acquire(ctx, v1, 1))
	require.NoError(t, mgr.Acquire(ctx, v1, 2))

	mgr.ReleaseAll(v1)
	require.Eventually(t, func() bool {
		_, unsubs, active := ff.counts()
		return unsubs > 0 && active == 0
	}, time.Second, 10*time.Millisecond)

	assert.Empty(t, mgr.Snapshot())
}

func TestConcurrentAcquireRelease(t *testing.T) {
	ff := newFakeFeed()
	mgr, err := New(Config{
		Feed:          ff,
		Resolver:      testResolver(),
		HasLingerZero: true,
	})
	require.NoError(t, err)

	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			src := Source{Kind: SourceView, ID: string(rune('a' + id))}
			for j := 0; j < 10; j++ {
				stockID := int32((j % 3) + 1)
				_ = mgr.Acquire(ctx, src, stockID)
				mgr.Release(src, stockID)
			}
		}(i)
	}
	wg.Wait()
	require.NoError(t, mgr.Sweep(ctx))
	assert.Empty(t, mgr.Snapshot())
}
