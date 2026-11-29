package submgr

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/strategy-street/api/internal/upstox/feed"
)

const (
	defaultLinger        = 30 * time.Second
	defaultSweepInterval = 5 * time.Second
	defaultFeedMode      = feed.ModeFull
)

var (
	ErrInvalidSource  = errors.New("submgr: invalid source")
	ErrInvalidStockID = errors.New("submgr: invalid stock id")
	ErrClosed         = errors.New("submgr: manager closed")
)

// SourceKind identifies the type of subscriber holding a reference.
type SourceKind string

const (
	SourceView  SourceKind = "view"
	SourcePaper SourceKind = "paper"
)

// Source uniquely identifies a subscription holder (e.g. a WS view connection or a paper deployment).
type Source struct {
	Kind SourceKind
	ID   string
}

func (s Source) valid() bool {
	return (s.Kind == SourceView || s.Kind == SourcePaper) && s.ID != ""
}

// FeedClient is the subset of feed.Client used by Manager to emit subscription diffs.
type FeedClient interface {
	Subscribe(ctx context.Context, keys []string, mode feed.Mode) error
	Unsubscribe(ctx context.Context, keys []string) error
}

// KeyResolver maps an internal stockID to a vendor instrument key (e.g. "NSE_EQ|INE467B01029").
type KeyResolver interface {
	InstrumentKey(ctx context.Context, stockID int32) (string, error)
}

// KeyResolverFunc is an adapter to allow ordinary functions to be used as KeyResolver.
type KeyResolverFunc func(ctx context.Context, stockID int32) (string, error)

func (f KeyResolverFunc) InstrumentKey(ctx context.Context, stockID int32) (string, error) {
	return f(ctx, stockID)
}

// Clock provides current time for linger and sweep calculations.
type Clock interface {
	Now() time.Time
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now().UTC() }

// Config configures a subscription Manager.
type Config struct {
	Feed          FeedClient
	Resolver      KeyResolver
	Mode          feed.Mode
	Linger        time.Duration
	HasLingerZero bool // Set true to disable linger (0s) instead of using defaultLinger.
	SweepInterval time.Duration
	Clock         Clock
	Logger        *slog.Logger
}

// SubscriptionSnapshot describes the current refcount and vendor state for a stock.
type SubscriptionSnapshot struct {
	StockID       int32      `json:"stock_id"`
	InstrumentKey string     `json:"instrument_key"`
	ViewRefs      int        `json:"view_refs"`
	PaperRefs     int        `json:"paper_refs"`
	TotalRefs     int        `json:"total_refs"`
	Subscribed    bool       `json:"subscribed"`
	IdleSince     *time.Time `json:"idle_since,omitempty"`
}

type stockEntry struct {
	stockID       int32
	instrumentKey string
	sources       map[Source]struct{}
	subscribed    bool
	idleSince     time.Time
}

// Manager tracks per-source refcounts for stock subscriptions and emits minimal diffs to the feed client.
type Manager struct {
	feed          FeedClient
	resolver      KeyResolver
	mode          feed.Mode
	linger        time.Duration
	sweepInterval time.Duration
	clock         Clock
	logger        *slog.Logger

	mu      sync.Mutex
	entries map[int32]*stockEntry
	closed  bool

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New creates a new subscription Manager.
func New(cfg Config) (*Manager, error) {
	if cfg.Feed == nil {
		return nil, errors.New("submgr: feed client is required")
	}
	if cfg.Resolver == nil {
		return nil, errors.New("submgr: key resolver is required")
	}
	mode := cfg.Mode
	if mode == "" {
		mode = defaultFeedMode
	}
	linger := cfg.Linger
	if linger <= 0 && !cfg.HasLingerZero {
		linger = defaultLinger
	}
	sweepInterval := cfg.SweepInterval
	if sweepInterval <= 0 {
		sweepInterval = defaultSweepInterval
	}
	clk := cfg.Clock
	if clk == nil {
		clk = realClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	return &Manager{
		feed:          cfg.Feed,
		resolver:      cfg.Resolver,
		mode:          mode,
		linger:        linger,
		sweepInterval: sweepInterval,
		clock:         clk,
		logger:        logger,
		entries:       make(map[int32]*stockEntry),
	}, nil
}

// Start launches the background idle sweep loop until ctx is cancelled or Close is called.
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	if m.closed || m.cancel != nil {
		m.mu.Unlock()
		return
	}
	loopCtx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	m.wg.Add(1)
	m.mu.Unlock()

	go func() {
		defer m.wg.Done()
		ticker := time.NewTicker(m.sweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				if err := m.Sweep(loopCtx); err != nil && !errors.Is(err, context.Canceled) {
					m.logger.Warn("submgr idle sweep failed", slog.String("error", err.Error()))
				}
			}
		}
	}()
}

// Close stops the background sweep loop and waits for it to exit.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	cancel := m.cancel
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	m.wg.Wait()
}

// Acquire increments the reference count for stockID under source, subscribing at the vendor feed if needed.
func (m *Manager) Acquire(ctx context.Context, source Source, stockID int32) error {
	if !source.valid() {
		return fmt.Errorf("%w: %+v", ErrInvalidSource, source)
	}
	if stockID <= 0 {
		return fmt.Errorf("%w: %d", ErrInvalidStockID, stockID)
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ErrClosed
	}

	entry, ok := m.entries[stockID]
	if ok && entry.subscribed {
		entry.sources[source] = struct{}{}
		entry.idleSince = time.Time{}
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()

	// Resolve instrument key outside lock if not cached yet.
	var key string
	if ok && entry.instrumentKey != "" {
		key = entry.instrumentKey
	} else {
		var err error
		key, err = m.resolver.InstrumentKey(ctx, stockID)
		if err != nil {
			return fmt.Errorf("submgr: resolve stock %d: %w", stockID, err)
		}
		if key == "" {
			return fmt.Errorf("submgr: empty instrument key for stock %d", stockID)
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrClosed
	}

	entry, ok = m.entries[stockID]
	if !ok {
		entry = &stockEntry{
			stockID:       stockID,
			instrumentKey: key,
			sources:       make(map[Source]struct{}),
		}
		m.entries[stockID] = entry
	} else if entry.instrumentKey == "" {
		entry.instrumentKey = key
	}

	entry.sources[source] = struct{}{}
	entry.idleSince = time.Time{}

	if !entry.subscribed {
		if err := m.feed.Subscribe(ctx, []string{entry.instrumentKey}, m.mode); err != nil {
			delete(entry.sources, source)
			if len(entry.sources) == 0 {
				delete(m.entries, stockID)
			}
			return fmt.Errorf("submgr: feed subscribe %s: %w", entry.instrumentKey, err)
		}
		entry.subscribed = true
	}

	return nil
}

// Release decrements the reference count for stockID under source.
// When the last source releases, the stock enters the linger period before being unsubscribed.
func (m *Manager) Release(source Source, stockID int32) {
	if !source.valid() || stockID <= 0 {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	entry, ok := m.entries[stockID]
	if !ok {
		return
	}
	delete(entry.sources, source)
	if len(entry.sources) == 0 {
		if entry.subscribed {
			entry.idleSince = m.clock.Now()
		} else {
			delete(m.entries, stockID)
		}
	}
}

// ReleaseAll releases all stock subscriptions held by source.
func (m *Manager) ReleaseAll(source Source) {
	if !source.valid() {
		return
	}

	now := m.clock.Now()
	m.mu.Lock()
	defer m.mu.Unlock()

	for stockID, entry := range m.entries {
		if _, has := entry.sources[source]; !has {
			continue
		}
		delete(entry.sources, source)
		if len(entry.sources) == 0 {
			if entry.subscribed {
				entry.idleSince = now
			} else {
				delete(m.entries, stockID)
			}
		}
	}
}

// Sweep unsubscribes any stocks whose refcount has been 0 for at least the linger duration.
func (m *Manager) Sweep(ctx context.Context) error {
	now := m.clock.Now()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}

	var expiredIDs []int32
	var expiredKeys []string
	for stockID, entry := range m.entries {
		if len(entry.sources) == 0 && entry.subscribed && !entry.idleSince.IsZero() {
			if now.Sub(entry.idleSince) >= m.linger {
				expiredIDs = append(expiredIDs, stockID)
				expiredKeys = append(expiredKeys, entry.instrumentKey)
			}
		}
	}

	if len(expiredKeys) == 0 {
		m.mu.Unlock()
		return nil
	}

	if err := m.feed.Unsubscribe(ctx, expiredKeys); err != nil {
		m.mu.Unlock()
		return fmt.Errorf("submgr: feed unsubscribe: %w", err)
	}

	for _, stockID := range expiredIDs {
		if entry, ok := m.entries[stockID]; ok && len(entry.sources) == 0 {
			delete(m.entries, stockID)
		}
	}
	m.mu.Unlock()

	return nil
}

// Snapshot returns a point-in-time diagnostic view of all tracked subscriptions, sorted by StockID.
func (m *Manager) Snapshot() []SubscriptionSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()

	out := make([]SubscriptionSnapshot, 0, len(m.entries))
	for _, entry := range m.entries {
		var viewRefs, paperRefs int
		for src := range entry.sources {
			switch src.Kind {
			case SourceView:
				viewRefs++
			case SourcePaper:
				paperRefs++
			}
		}
		snap := SubscriptionSnapshot{
			StockID:       entry.stockID,
			InstrumentKey: entry.instrumentKey,
			ViewRefs:      viewRefs,
			PaperRefs:     paperRefs,
			TotalRefs:     len(entry.sources),
			Subscribed:    entry.subscribed,
		}
		if !entry.idleSince.IsZero() {
			t := entry.idleSince
			snap.IdleSince = &t
		}
		out = append(out, snap)
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].StockID < out[j].StockID
	})
	return out
}
