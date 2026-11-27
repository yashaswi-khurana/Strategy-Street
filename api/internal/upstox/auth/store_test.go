package auth

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type fakeRow struct {
	scanFn func(dest ...any) error
}

func (r fakeRow) Scan(dest ...any) error {
	return r.scanFn(dest...)
}

type storedRow struct {
	id          int
	userID      string
	accessToken []byte
	issuedAt    time.Time
	expiresAt   time.Time
}

type fakePGExecutor struct {
	mu      sync.Mutex
	rows    map[int]storedRow
	execErr error
	getErr  error
}

func newFakePGExecutor() *fakePGExecutor {
	return &fakePGExecutor{rows: make(map[int]storedRow)}
}

func (f *fakePGExecutor) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.execErr != nil {
		return pgconn.CommandTag{}, f.execErr
	}

	switch {
	case strings.Contains(sql, "ON CONFLICT (id) DO UPDATE"):
		f.rows[1] = storedRow{
			id:          1,
			userID:      args[0].(string),
			accessToken: append([]byte(nil), args[1].([]byte)...),
			issuedAt:    args[2].(time.Time),
			expiresAt:   args[3].(time.Time),
		}
		return pgconn.NewCommandTag("INSERT 0 1"), nil
	case strings.Contains(sql, "SET expires_at = LEAST"):
		row, ok := f.rows[1]
		if !ok {
			return pgconn.NewCommandTag("UPDATE 0"), nil
		}
		cutoff := args[0].(time.Time)
		if cutoff.Before(row.expiresAt) {
			row.expiresAt = cutoff
			f.rows[1] = row
		}
		return pgconn.NewCommandTag("UPDATE 1"), nil
	default:
		return pgconn.CommandTag{}, errors.New("unexpected SQL in fakePGExecutor")
	}
}

func (f *fakePGExecutor) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.getErr != nil {
		err := f.getErr
		return fakeRow{scanFn: func(dest ...any) error { return err }}
	}

	row, ok := f.rows[1]
	if !ok {
		return fakeRow{scanFn: func(dest ...any) error { return pgx.ErrNoRows }}
	}
	return fakeRow{scanFn: func(dest ...any) error {
		*(dest[0].(*string)) = row.userID
		*(dest[1].(*[]byte)) = append([]byte(nil), row.accessToken...)
		*(dest[2].(*time.Time)) = row.issuedAt
		*(dest[3].(*time.Time)) = row.expiresAt
		return nil
	}}
}

func TestPGStore_SingleRowUpsertGetAndMarkStale(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	exec := newFakePGExecutor()
	store, err := newPGStoreWithExecutor(exec, key)
	if err != nil {
		t.Fatalf("newPGStoreWithExecutor: %v", err)
	}

	fixedNow := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return fixedNow }

	// Missing initially
	if _, err := store.Get(context.Background()); !errors.Is(err, ErrTokenMissing) {
		t.Fatalf("expected ErrTokenMissing, got %v", err)
	}

	tok1 := Token{
		AccessToken: "secret-token-1",
		UserID:      "U1",
		IssuedAt:    fixedNow,
		ExpiresAt:   fixedNow.Add(8 * time.Hour),
	}
	if err := store.Upsert(context.Background(), tok1); err != nil {
		t.Fatalf("Upsert 1: %v", err)
	}

	// Verify stored bytes are encrypted (not plaintext).
	if bytes.Contains(exec.rows[1].accessToken, []byte(tok1.AccessToken)) {
		t.Fatalf("stored access_token must be encrypted")
	}

	// Duplicate exchange overwrites single row (len(rows) == 1).
	tok2 := Token{
		AccessToken: "secret-token-2",
		UserID:      "U2",
		IssuedAt:    fixedNow.Add(time.Minute),
		ExpiresAt:   fixedNow.Add(10 * time.Hour),
	}
	if err := store.Upsert(context.Background(), tok2); err != nil {
		t.Fatalf("Upsert 2: %v", err)
	}
	if len(exec.rows) != 1 {
		t.Fatalf("expected 1 active row, got %d", len(exec.rows))
	}

	got, err := store.Get(context.Background())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.AccessToken != tok2.AccessToken || got.UserID != tok2.UserID {
		t.Fatalf("got %+v, want %+v", got, tok2)
	}

	// MarkStale pulls expires_at to now + 30m.
	if err := store.MarkStale(context.Background()); err != nil {
		t.Fatalf("MarkStale: %v", err)
	}
	gotAfterStale, err := store.Get(context.Background())
	if err != nil {
		t.Fatalf("Get after MarkStale: %v", err)
	}
	wantCutoff := fixedNow.Add(staleMarkLead)
	if !gotAfterStale.ExpiresAt.Equal(wantCutoff) {
		t.Fatalf("ExpiresAt after MarkStale = %v, want %v", gotAfterStale.ExpiresAt, wantCutoff)
	}

	// Corrupt stored ciphertext -> Get returns error.
	exec.rows[1] = storedRow{id: 1, userID: "U2", accessToken: []byte("corrupt"), issuedAt: fixedNow, expiresAt: wantCutoff}
	if _, err := store.Get(context.Background()); err == nil {
		t.Fatalf("expected decrypt error on corrupt stored ciphertext")
	}
}

func TestPGStore_ValidationAndErrors(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")

	if _, err := NewPGStore(nil, key); err == nil {
		t.Fatalf("expected error for nil pool")
	}
	if _, err := newPGStoreWithExecutor(newFakePGExecutor(), []byte("short")); err == nil {
		t.Fatalf("expected error for invalid key")
	}

	exec := newFakePGExecutor()
	store, _ := newPGStoreWithExecutor(exec, key)

	if err := store.Upsert(context.Background(), Token{UserID: "U1"}); err == nil {
		t.Fatalf("expected error for empty access_token")
	}
	if err := store.Upsert(context.Background(), Token{AccessToken: "tok"}); err == nil {
		t.Fatalf("expected error for empty user_id")
	}

	exec.execErr = errors.New("db write failed")
	if err := store.Upsert(context.Background(), Token{AccessToken: "tok", UserID: "U1"}); err == nil {
		t.Fatalf("expected Upsert error propagation")
	}
	if err := store.MarkStale(context.Background()); err == nil {
		t.Fatalf("expected MarkStale error propagation")
	}

	exec.getErr = errors.New("db read failed")
	if _, err := store.Get(context.Background()); err == nil {
		t.Fatalf("expected Get error propagation")
	}
}
