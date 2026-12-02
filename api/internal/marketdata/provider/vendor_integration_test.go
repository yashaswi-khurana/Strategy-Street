package provider

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/upstox/historical"
)

type integrationToken struct{}

func (integrationToken) Token(context.Context) (string, error) { return "test-token", nil }

func writeUpstoxCandles(w http.ResponseWriter, rows [][]any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "success",
		"data":   map[string]any{"candles": rows},
	})
}

func newIntegrationHistoricalClient(t *testing.T, baseURL string) *historical.RESTClient {
	t.Helper()
	client, err := historical.NewClient(historical.Config{
		BaseURL:     baseURL,
		Limiter:     rate.NewLimiter(rate.Inf, 100),
		Tokens:      integrationToken{},
		Workers:     1,
		MaxAttempts: 1,
		Now:         func() time.Time { return time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) },
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("historical.NewClient: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestVendorProviderWithFakeUpstoxServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Authorization = %q, want Bearer test-token", got)
		}
		writeUpstoxCandles(w, [][]any{
			{"2024-01-02T09:16:00+05:30", 101, 102, 100.5, 101.5, 500, 10},
			{"2024-01-02T09:15:00+05:30", 100, 101, 99.5, 100.2, 100, 0},
		})
	}))
	defer srv.Close()

	client := newIntegrationHistoricalClient(t, srv.URL)
	provider := NewVendorProvider(client, VendorConfig{Priority: historical.P1UI})

	result, err := provider.Fetch(context.Background(), Request{
		StockID:       42,
		Symbol:        "TCS",
		InstrumentKey: "NSE_EQ|INE467B01029",
		Timeframe:     candles.Timeframe1m,
		From:          time.Date(2024, 1, 2, 3, 45, 0, 0, time.UTC),
		To:            time.Date(2024, 1, 2, 4, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.Source != SourceUpstox || result.Partial {
		t.Fatalf("unexpected source/partial: %s/%v", result.Source, result.Partial)
	}
	if len(result.Candles) != 2 {
		t.Fatalf("expected 2 bars, got %d", len(result.Candles))
	}
	for _, bar := range result.Candles {
		if bar.StockID != 42 {
			t.Fatalf("StockID = %d, want 42", bar.StockID)
		}
	}
	if !result.Candles[0].BucketTime.Equal(time.Date(2024, 1, 2, 3, 45, 0, 0, time.UTC)) {
		t.Fatalf("oldest bar = %s, want 03:45Z", result.Candles[0].BucketTime)
	}
	if result.DataAsOf == nil || !result.DataAsOf.Equal(time.Date(2024, 1, 2, 3, 46, 0, 0, time.UTC)) {
		t.Fatalf("DataAsOf = %v, want 03:46Z", result.DataAsOf)
	}
}

func TestVendorProviderPreviousWithFakeUpstoxServer(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if strings.HasSuffix(r.URL.Path, "/2024-01-10/2024-01-10") {
			writeUpstoxCandles(w, nil)
			return
		}
		writeUpstoxCandles(w, [][]any{
			{"2024-01-09T09:15:00+05:30", 100, 101, 99, 100.5, 200, 0},
		})
	}))
	defer srv.Close()

	client := newIntegrationHistoricalClient(t, srv.URL)
	provider := NewVendorProvider(client, VendorConfig{Priority: historical.P1UI})

	result, err := provider.Fetch(context.Background(), Request{
		StockID:       42,
		Symbol:        "TCS",
		InstrumentKey: "NSE_EQ|INE467B01029",
		Timeframe:     candles.Timeframe1m,
		From:          time.Date(2024, 1, 10, 0, 0, 0, 0, time.UTC),
		To:            time.Date(2024, 1, 10, 1, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	wantPrev := time.Date(2024, 1, 9, 3, 45, 0, 0, time.UTC)
	if result.PreviousBucketTime == nil || !result.PreviousBucketTime.Equal(wantPrev) {
		t.Fatalf("PreviousBucketTime = %v, want %s", result.PreviousBucketTime, wantPrev)
	}
	if calls != 2 {
		t.Fatalf("expected main + lookback calls, got %d", calls)
	}
}

func TestRouterAutoWithFakeUpstoxServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeUpstoxCandles(w, [][]any{
			{"2024-01-10T15:00:00+05:30", 200, 201, 199, 200.5, 300, 0},
		})
	}))
	defer srv.Close()

	now := time.Date(2024, 1, 10, 12, 0, 0, 0, time.UTC)
	from := now.Add(-3 * time.Hour) // 09:00Z, cold
	to := now.Add(-time.Hour)       // 11:00Z, hot
	hotStart := now.Add(-2 * time.Hour)

	dbBar := testBar(t, 42, hotStart.Add(30*time.Minute), 400)
	db := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
		return Result{Candles: []candles.Candle{dbBar}}, nil
	}}
	client := newIntegrationHistoricalClient(t, srv.URL)
	vendor := NewVendorProvider(client, VendorConfig{Priority: historical.P1UI})
	router := newTestRouter(now, 2*time.Hour, db, vendor, &fakeCoverage{fn: func(from, to time.Time) candles.Coverage {
		if !from.Before(hotStart) {
			return fullCoverage(from, to)
		}
		return candles.Coverage{}
	}})

	result, err := router.Route(context.Background(), SourceAuto, Request{
		StockID:       42,
		Symbol:        "TCS",
		InstrumentKey: "NSE_EQ|INE467B01029",
		Timeframe:     candles.Timeframe1m,
		From:          from,
		To:            to,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(result.Candles) != 2 {
		t.Fatalf("expected merged 2 bars, got %d: %+v", len(result.Candles), result.Candles)
	}
	if !result.Candles[0].BucketTime.Before(result.Candles[1].BucketTime) {
		t.Fatalf("bars not sorted: %+v", result.Candles)
	}
	if result.Source != SourceAuto || result.Partial {
		t.Fatalf("unexpected source/partial: %s/%v", result.Source, result.Partial)
	}
}
