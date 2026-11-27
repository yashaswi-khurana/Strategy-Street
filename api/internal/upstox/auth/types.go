package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// Status represents the health state of the Upstox access token.
type Status string

const (
	StatusValid    Status = "valid"
	StatusExpiring Status = "expiring"
	StatusExpired  Status = "expired"
	StatusMissing  Status = "missing"
)

const (
	expiryBuffer    = 5 * time.Minute
	expiringWindow  = 1 * time.Hour
	staleAlertAfter = 1 * time.Hour
)

var (
	// ErrTokenExpired indicates the token is past or within the 5-minute expiry buffer.
	ErrTokenExpired = errors.New("upstox access token expired")
	// ErrTokenMissing indicates no token record exists in the store.
	ErrTokenMissing = errors.New("upstox access token missing")
)

// Token holds a decrypted Upstox OAuth2 access token and its UTC timestamps.
type Token struct {
	AccessToken string
	UserID      string
	IssuedAt    time.Time
	ExpiresAt   time.Time
}

// LogValue redacts AccessToken so structured logs never expose credentials.
func (t Token) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("user_id", t.UserID),
		slog.String("access_token", Redact(t.AccessToken)),
		slog.Time("issued_at", t.IssuedAt.UTC()),
		slog.Time("expires_at", t.ExpiresAt.UTC()),
	)
}

// String redacts AccessToken so fmt formatting never exposes credentials.
func (t Token) String() string {
	return fmt.Sprintf("Token{UserID:%q, AccessToken:%s, IssuedAt:%s, ExpiresAt:%s}",
		t.UserID, Redact(t.AccessToken), t.IssuedAt.UTC().Format(time.RFC3339), t.ExpiresAt.UTC().Format(time.RFC3339))
}

// TokenStore persists and retrieves the single-account Upstox token.
type TokenStore interface {
	Upsert(ctx context.Context, tok Token) error
	Get(ctx context.Context) (Token, error)
	MarkStale(ctx context.Context) error
}
