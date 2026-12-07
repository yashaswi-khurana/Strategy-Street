package backfill

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/strategy-street/api/internal/store/candles"
)

type recordingCaggDB struct {
	calls []caggCall
}

type caggCall struct {
	query    string
	from, to time.Time
}

func (r *recordingCaggDB) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	r.calls = append(r.calls, caggCall{
		query: query,
		from:  args[0].(time.Time),
		to:    args[1].(time.Time),
	})
	return pgconn.CommandTag{}, nil
}

func TestRefreshCAGGsFiveMinute(t *testing.T) {
	db := &recordingCaggDB{}
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(3 * 24 * time.Hour)

	if err := refreshCAGGs(context.Background(), db, candles.Timeframe5m, from, to); err != nil {
		t.Fatalf("refreshCAGGs: %v", err)
	}
	if len(db.calls) != 1 {
		t.Fatalf("expected 1 refresh call, got %d", len(db.calls))
	}
	if !strings.Contains(db.calls[0].query, "candles_5m") {
		t.Fatalf("expected candles_5m refresh, got %q", db.calls[0].query)
	}
	if want := from.Add(-5 * time.Minute); !db.calls[0].from.Equal(want) {
		t.Fatalf("refresh from = %s, want %s", db.calls[0].from, want)
	}
	if want := to.Add(5 * time.Minute); !db.calls[0].to.Equal(want) {
		t.Fatalf("refresh to = %s, want %s", db.calls[0].to, want)
	}
}

func TestRefreshCAGGsChunksLongRanges(t *testing.T) {
	db := &recordingCaggDB{}
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(65 * 24 * time.Hour)

	if err := refreshCAGGs(context.Background(), db, candles.Timeframe5m, from, to); err != nil {
		t.Fatalf("refreshCAGGs: %v", err)
	}
	if len(db.calls) != 3 {
		t.Fatalf("expected 3 chunks, got %d", len(db.calls))
	}
	last := db.calls[len(db.calls)-1]
	if want := to.Add(5 * time.Minute); !last.to.Equal(want) {
		t.Fatalf("last chunk to = %s, want %s", last.to, want)
	}
}

func TestRefreshCAGGsMacroRefreshesParentFirst(t *testing.T) {
	db := &recordingCaggDB{}
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(48 * time.Hour)

	if err := refreshCAGGs(context.Background(), db, candles.Timeframe15d, from, to); err != nil {
		t.Fatalf("refreshCAGGs: %v", err)
	}
	if len(db.calls) != 2 {
		t.Fatalf("expected parent and child refresh, got %d", len(db.calls))
	}
	if !strings.Contains(db.calls[0].query, "candles_1d") {
		t.Fatalf("expected candles_1d first, got %q", db.calls[0].query)
	}
	if !strings.Contains(db.calls[1].query, "candles_15d") {
		t.Fatalf("expected candles_15d second, got %q", db.calls[1].query)
	}
}

func TestRefreshCAGGsSkipsWritableTimeframes(t *testing.T) {
	db := &recordingCaggDB{}
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	for _, tf := range []candles.Timeframe{candles.Timeframe1s, candles.Timeframe1m} {
		if err := refreshCAGGs(context.Background(), db, tf, from, from.Add(time.Hour)); err != nil {
			t.Fatalf("refreshCAGGs(%s): %v", tf, err)
		}
	}
	if len(db.calls) != 0 {
		t.Fatalf("expected no refresh calls, got %d", len(db.calls))
	}
}
