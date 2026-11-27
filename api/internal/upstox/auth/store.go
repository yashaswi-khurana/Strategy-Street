package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	upsertTokenSQL = `
INSERT INTO upstox_tokens (id, user_id, access_token, issued_at, expires_at, updated_at)
VALUES (1, $1, $2, $3, $4, now())
ON CONFLICT (id) DO UPDATE SET
	user_id = EXCLUDED.user_id,
	access_token = EXCLUDED.access_token,
	issued_at = EXCLUDED.issued_at,
	expires_at = EXCLUDED.expires_at,
	updated_at = now();`

	getTokenSQL = `
SELECT user_id, access_token, issued_at, expires_at
FROM upstox_tokens
WHERE id = 1;`

	markStaleSQL = `
UPDATE upstox_tokens
SET expires_at = LEAST(expires_at, $1), updated_at = now()
WHERE id = 1;`

	// Pulls expires_at within the 1h expiring window while staying above the 5m expired cutoff.
	staleMarkLead = 30 * time.Minute
)

type pgExecutor interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// PGStore persists the single-row encrypted Upstox token in PostgreSQL.
type PGStore struct {
	db  pgExecutor
	key []byte
	now func() time.Time
}

// NewPGStore creates a PGStore using pool and a 32-byte AES-256 encryption key.
func NewPGStore(pool *pgxpool.Pool, key []byte) (*PGStore, error) {
	if pool == nil {
		return nil, errors.New("pgx pool is required")
	}
	return newPGStoreWithExecutor(pool, key)
}

func newPGStoreWithExecutor(db pgExecutor, key []byte) (*PGStore, error) {
	if db == nil {
		return nil, errors.New("pg executor is required")
	}
	if len(key) != aes256KeySize {
		return nil, fmt.Errorf("invalid encryption key length: got %d, want %d", len(key), aes256KeySize)
	}
	keyCopy := make([]byte, aes256KeySize)
	copy(keyCopy, key)

	return &PGStore{
		db:  db,
		key: keyCopy,
		now: time.Now,
	}, nil
}

// Upsert encrypts tok.AccessToken and stores or replaces the single active row (id = 1).
func (s *PGStore) Upsert(ctx context.Context, tok Token) error {
	if strings.TrimSpace(tok.AccessToken) == "" {
		return errors.New("access_token is required")
	}
	if strings.TrimSpace(tok.UserID) == "" {
		return errors.New("user_id is required")
	}

	encrypted, err := Encrypt(tok.AccessToken, s.key)
	if err != nil {
		return fmt.Errorf("encrypt access token: %w", err)
	}

	_, err = s.db.Exec(ctx, upsertTokenSQL,
		tok.UserID,
		encrypted,
		tok.IssuedAt.UTC(),
		tok.ExpiresAt.UTC(),
	)
	if err != nil {
		return fmt.Errorf("upsert upstox token: %w", err)
	}

	return nil
}

// Get loads and decrypts the active token row (id = 1), returning ErrTokenMissing if absent.
func (s *PGStore) Get(ctx context.Context) (Token, error) {
	var (
		userID    string
		encrypted []byte
		issuedAt  time.Time
		expiresAt time.Time
	)

	err := s.db.QueryRow(ctx, getTokenSQL).Scan(&userID, &encrypted, &issuedAt, &expiresAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Token{}, ErrTokenMissing
		}
		return Token{}, fmt.Errorf("query upstox token: %w", err)
	}

	plaintext, err := Decrypt(encrypted, s.key)
	if err != nil {
		return Token{}, fmt.Errorf("decrypt stored upstox token: %w", err)
	}

	return Token{
		AccessToken: plaintext,
		UserID:      userID,
		IssuedAt:    issuedAt.UTC(),
		ExpiresAt:   expiresAt.UTC(),
	}, nil
}

// MarkStale marks the stored token as expiring soon without extending an already-closer expiry.
func (s *PGStore) MarkStale(ctx context.Context) error {
	cutoff := s.now().UTC().Add(staleMarkLead)
	if _, err := s.db.Exec(ctx, markStaleSQL, cutoff); err != nil {
		return fmt.Errorf("mark upstox token stale: %w", err)
	}
	return nil
}
