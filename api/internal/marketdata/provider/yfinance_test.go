package provider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/strategy-street/api/internal/store/candles"
)

func TestYFinanceProviderMapsAndDropsMisaligned(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"bars": [
				{"bucket_time":"2026-12-01T03:45:00Z","open":100,"high":101,"low":99,"close":100.5,"volume":10,"oi":0,"is_adjusted":true},
				{"bucket_time":"2026-12-01T03:46:00Z","open":100,"high":101,"low":99,"close":100.5,"volume":10,"oi":0,"is_adjusted":true}
			],
			"partial": true,
			"data_as_of": "2026-12-01T03:45:00Z"
		}`))
	}))
	defer server.Close()

	p := NewYFinanceProvider(YFinanceConfig{BaseURL: server.URL})
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	result, err := p.Fetch(context.Background(), Request{
		StockID:   7,
		Symbol:    "RELIANCE",
		Exchange:  "NSE",
		Timeframe: candles.Timeframe5m,
		From:      from,
		To:        from.Add(time.Hour),
		Adjust:    true,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.Source != SourceYFinance || !result.Partial {
		t.Fatalf("unexpected result: %+v", result)
	}
	if len(result.Candles) != 1 || result.Candles[0].StockID != 7 {
		t.Fatalf("expected 1 aligned bar, got %d", len(result.Candles))
	}
}

func TestYFinanceProviderMaps422ToUnsupported(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
	}))
	defer server.Close()

	p := NewYFinanceProvider(YFinanceConfig{BaseURL: server.URL})
	_, err := p.Fetch(context.Background(), Request{Timeframe: candles.Timeframe1s})
	if !errors.Is(err, ErrUnsupportedBySource) {
		t.Fatalf("expected ErrUnsupportedBySource, got %v", err)
	}
}

func newSmartRouter(now time.Time, yf, db, vendor Provider) *Router {
	return NewRouter(RouterConfig{
		DB:              db,
		Vendor:          vendor,
		YFinance:        yf,
		YFinanceEnabled: true,
		Coverage:        &fakeCoverage{},
		HotTail:         time.Hour,
		Now:             func() time.Time { return now },
	})
}

func TestSmartUsesYFinanceForHistory(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	yf := &fakeProvider{fetch: func(_ context.Context, req Request) (Result, error) {
		return Result{Candles: []candles.Candle{testBar(t, 7, req.From, 100)}}, nil
	}}
	db := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
		t.Fatal("db must not be called for yfinance-covered history")
		return Result{}, nil
	}}
	router := newSmartRouter(now, yf, db, nil)

	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	result, err := router.Route(context.Background(), SourceSmart, Request{
		StockID: 7, Symbol: "RELIANCE", Exchange: "NSE",
		Timeframe: candles.Timeframe1d, From: from, To: from.Add(10 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("Route: %v", err)
	}
	if result.Source != SourceSmart || len(yf.calls) != 1 || result.Partial {
		t.Fatalf("unexpected result: %+v yfCalls=%d", result, len(yf.calls))
	}
}

func TestSmartSplitsCurrentDayTailToVendor(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) // 17:30 IST
	yf := &fakeProvider{fetch: func(_ context.Context, req Request) (Result, error) {
		return Result{Candles: []candles.Candle{testBar(t, 7, req.From, 100)}}, nil
	}}
	vendor := &fakeProvider{fetch: func(_ context.Context, req Request) (Result, error) {
		return Result{Candles: []candles.Candle{testBar(t, 7, req.From, 200)}}, nil
	}}
	router := newSmartRouter(now, yf, nil, vendor)

	from := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	result, err := router.Route(context.Background(), SourceSmart, Request{
		StockID: 7, Symbol: "RELIANCE", Exchange: "NSE",
		Timeframe: candles.Timeframe5m, From: from, To: now,
	})
	if err != nil {
		t.Fatalf("Route: %v", err)
	}
	if len(yf.calls) != 1 || len(vendor.calls) != 1 {
		t.Fatalf("expected yfinance history + vendor tail, got yf=%d vendor=%d", len(yf.calls), len(vendor.calls))
	}
	if len(result.Candles) != 2 || result.Source != SourceSmart {
		t.Fatalf("unexpected merged result: %+v", result)
	}
}

func TestSmartFallsBackWhenYFinanceFails(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	yf := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
		return Result{}, errors.New("boom")
	}}
	db := &fakeProvider{fetch: func(_ context.Context, req Request) (Result, error) {
		return Result{Candles: []candles.Candle{testBar(t, 7, req.From, 100)}, Persisted: true}, nil
	}}
	router := newSmartRouter(now, yf, db, nil)

	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	result, err := router.Route(context.Background(), SourceSmart, Request{
		StockID: 7, Symbol: "RELIANCE", Exchange: "NSE",
		Timeframe: candles.Timeframe1d, From: from, To: from.Add(10 * 24 * time.Hour),
	})
	if err != nil {
		t.Fatalf("Route: %v", err)
	}
	if !result.Partial || !result.Degraded || len(result.Candles) != 1 {
		t.Fatalf("expected degraded fallback, got %+v", result)
	}
}

func TestYFinanceCovers(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	router := newSmartRouter(now, &fakeProvider{}, nil, nil)

	cases := []struct {
		tf   candles.Timeframe
		from time.Time
		want bool
	}{
		{candles.Timeframe1m, now.Add(-2 * 24 * time.Hour), true},
		{candles.Timeframe1m, now.Add(-10 * 24 * time.Hour), false},
		{candles.Timeframe5m, now.Add(-30 * 24 * time.Hour), true},
		{candles.Timeframe5m, now.Add(-90 * 24 * time.Hour), false},
		{candles.Timeframe1d, now.Add(-5 * 365 * 24 * time.Hour), true},
		{candles.Timeframe1s, now.Add(-time.Hour), false},
	}
	for _, tc := range cases {
		got := router.YFinanceCovers(Request{Timeframe: tc.tf, From: tc.from})
		if got != tc.want {
			t.Errorf("YFinanceCovers(%s, %s) = %v, want %v", tc.tf, tc.from, got, tc.want)
		}
	}
}
