package auth

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"
)

const defaultRefreshInterval = 1 * time.Minute

// Option configures a TokenSource.
type Option func(*TokenSource)

// WithRefreshInterval sets the background refresh check interval.
func WithRefreshInterval(d time.Duration) Option {
	return func(ts *TokenSource) {
		if d > 0 {
			ts.refreshInterval = d
		}
	}
}

// WithClock overrides the clock used for expiry and status evaluation (for testing).
func WithClock(now func() time.Time) Option {
	return func(ts *TokenSource) {
		if now != nil {
			ts.now = now
		}
	}
}

// TokenSource provides thread-safe access to the current Upstox token and its health status.
type TokenSource struct {
	store           TokenStore
	logger          *slog.Logger
	refreshInterval time.Duration
	now             func() time.Time

	mu            sync.RWMutex
	token         Token
	hasToken      bool
	expiringSince time.Time

	lifecycleMu sync.Mutex
	cancel      context.CancelFunc
	wg          sync.WaitGroup
}

// NewTokenSource creates a TokenSource backed by store.
func NewTokenSource(store TokenStore, logger *slog.Logger, opts ...Option) *TokenSource {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	ts := &TokenSource{
		store:           store,
		logger:          logger,
		refreshInterval: defaultRefreshInterval,
		now:             time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(ts)
		}
	}
	return ts
}

// Start launches the single background goroutine that periodically refreshes from DB and logs health.
func (ts *TokenSource) Start(ctx context.Context) {
	ts.lifecycleMu.Lock()
	defer ts.lifecycleMu.Unlock()

	if ts.cancel != nil {
		return
	}

	loopCtx, cancel := context.WithCancel(ctx)
	ts.cancel = cancel
	ts.wg.Add(1)

	go func() {
		defer ts.wg.Done()
		ts.runRefreshCheck(loopCtx)

		ticker := time.NewTicker(ts.refreshInterval)
		defer ticker.Stop()

		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				ts.runRefreshCheck(loopCtx)
			}
		}
	}()
}

// Close stops the background refresh goroutine and waits for it to exit.
func (ts *TokenSource) Close() {
	ts.lifecycleMu.Lock()
	cancel := ts.cancel
	ts.cancel = nil
	ts.lifecycleMu.Unlock()

	if cancel != nil {
		cancel()
	}
	ts.wg.Wait()
}

// Token refreshes from the DB and returns the access token if now < expires_at - 5m.
func (ts *TokenSource) Token(ctx context.Context) (string, error) {
	if err := ts.Refresh(ctx); err != nil {
		return "", err
	}

	ts.mu.RLock()
	tok := ts.token
	hasToken := ts.hasToken
	ts.mu.RUnlock()

	if !hasToken {
		return "", ErrTokenMissing
	}

	now := ts.now().UTC()
	if !now.Before(tok.ExpiresAt.Add(-expiryBuffer)) {
		return "", ErrTokenExpired
	}

	return tok.AccessToken, nil
}

// Status returns the current thread-safe token status: valid, expiring, expired, or missing.
func (ts *TokenSource) Status() Status {
	ts.mu.RLock()
	tok := ts.token
	hasToken := ts.hasToken
	ts.mu.RUnlock()

	return evaluateStatus(hasToken, tok.ExpiresAt, ts.now().UTC())
}

// Refresh reloads the token from DB into TokenSource state.
func (ts *TokenSource) Refresh(ctx context.Context) error {
	tok, err := ts.store.Get(ctx)
	now := ts.now().UTC()

	if err != nil {
		if errors.Is(err, ErrTokenMissing) {
			ts.mu.Lock()
			ts.token = Token{}
			ts.hasToken = false
			ts.expiringSince = time.Time{}
			ts.mu.Unlock()
			return ErrTokenMissing
		}
		return err
	}

	ts.mu.Lock()
	ts.token = tok
	ts.hasToken = true
	if evaluateStatus(true, tok.ExpiresAt, now) == StatusExpiring {
		if ts.expiringSince.IsZero() {
			ts.expiringSince = now
		}
	} else {
		ts.expiringSince = time.Time{}
	}
	ts.mu.Unlock()

	return nil
}

// MarkStale marks the token stale in the DB and refreshes TokenSource state.
func (ts *TokenSource) MarkStale(ctx context.Context) error {
	if err := ts.store.MarkStale(ctx); err != nil {
		return err
	}
	err := ts.Refresh(ctx)
	if errors.Is(err, ErrTokenMissing) {
		return nil
	}
	return err
}

func (ts *TokenSource) runRefreshCheck(ctx context.Context) {
	if err := ts.Refresh(ctx); err != nil && !errors.Is(err, ErrTokenMissing) {
		ts.logger.Error("failed to refresh upstox token from store", "error", err)
		return
	}

	ts.mu.RLock()
	tok := ts.token
	hasToken := ts.hasToken
	expiringSince := ts.expiringSince
	ts.mu.RUnlock()

	now := ts.now().UTC()
	status := evaluateStatus(hasToken, tok.ExpiresAt, now)

	if status == StatusExpiring && !expiringSince.IsZero() && now.Sub(expiringSince) > staleAlertAfter {
		ts.logger.Warn("upstox token has been expiring for over 1 hour",
			"status", string(status),
			"user_id", tok.UserID,
			"expires_at", tok.ExpiresAt.UTC(),
		)
		return
	}

	ts.logger.Info("upstox token health check",
		"status", string(status),
		"user_id", tok.UserID,
		"access_token", Redact(tok.AccessToken),
	)
}

func evaluateStatus(hasToken bool, expiresAt, now time.Time) Status {
	if !hasToken {
		return StatusMissing
	}
	if !now.Before(expiresAt.Add(-expiryBuffer)) {
		return StatusExpired
	}
	if !now.Before(expiresAt.Add(-expiringWindow)) {
		return StatusExpiring
	}
	return StatusValid
}
