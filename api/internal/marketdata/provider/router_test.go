package provider

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/strategy-street/api/internal/store/candles"
)

type fakeProvider struct {
	fetch func(ctx context.Context, req Request) (Result, error)
	calls []Request
}

func (f *fakeProvider) Fetch(ctx context.Context, req Request) (Result, error) {
	f.calls = append(f.calls, req)
	if f.fetch == nil {
		return Result{}, nil
	}
	return f.fetch(ctx, req)
}

type fakeCoverage struct {
	cov   candles.Coverage
	fn    func(from, to time.Time) candles.Coverage
	err   error
	calls int
}

func (f *fakeCoverage) Coverage(_ context.Context, _ int, _ candles.Timeframe, from, to time.Time) (candles.Coverage, error) {
	f.calls++
	if f.fn != nil {
		return f.fn(from, to), f.err
	}
	return f.cov, f.err
}

func fullCoverage(from, to time.Time) candles.Coverage {
	return candles.Coverage{Rows: 10, Min: timePtr(from), Max: timePtr(to)}
}

func newTestRouter(now time.Time, hotTail time.Duration, db, vendor Provider, cov CoverageChecker) *Router {
	return NewRouter(RouterConfig{
		DB:       db,
		Vendor:   vendor,
		Coverage: cov,
		HotTail:  hotTail,
		Now:      func() time.Time { return now },
	})
}

func TestRouterExplicitSources(t *testing.T) {
	from := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	req := Request{StockID: 7, Timeframe: candles.Timeframe1m, From: from, To: from.Add(time.Hour)}

	db := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
		return Result{Candles: []candles.Candle{testBar(t, 7, from, 100)}}, nil
	}}
	vendor := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
		return Result{Candles: []candles.Candle{testBar(t, 7, from.Add(time.Minute), 200)}}, nil
	}}
	router := newTestRouter(from.Add(24*time.Hour), time.Hour, db, vendor, &fakeCoverage{cov: fullCoverage(from, from.Add(time.Hour))})

	dbResult, err := router.Route(context.Background(), SourceDB, req)
	if err != nil || dbResult.Source != SourceDB || len(db.calls) != 1 || len(vendor.calls) != 0 {
		t.Fatalf("db route failed: result=%+v err=%v dbCalls=%d vendorCalls=%d", dbResult, err, len(db.calls), len(vendor.calls))
	}

	vendorResult, err := router.Route(context.Background(), SourceUpstox, req)
	if err != nil || vendorResult.Source != SourceUpstox || len(vendor.calls) != 1 {
		t.Fatalf("vendor route failed: result=%+v err=%v vendorCalls=%d", vendorResult, err, len(vendor.calls))
	}
}

func TestRouterSourceNotConfigured(t *testing.T) {
	req := Request{StockID: 7, Timeframe: candles.Timeframe1m, From: time.Now().UTC(), To: time.Now().UTC()}
	if _, err := NewRouter(RouterConfig{}).Route(context.Background(), SourceDB, req); !errors.Is(err, ErrSourceNotConfigured) {
		t.Fatalf("db missing: got %v", err)
	}
	if _, err := NewRouter(RouterConfig{DB: &fakeProvider{}}).Route(context.Background(), SourceUpstox, req); !errors.Is(err, ErrSourceNotConfigured) {
		t.Fatalf("vendor missing: got %v", err)
	}
}

func TestRouterAutoHotAndColdBoundaries(t *testing.T) {
	now := time.Date(2024, 1, 10, 12, 0, 0, 0, time.UTC)
	hotStart := now.Add(-2 * time.Hour)

	t.Run("inside hot tail uses DB only", func(t *testing.T) {
		from := hotStart.Add(30 * time.Minute)
		to := hotStart.Add(90 * time.Minute)
		db := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
			return Result{Candles: []candles.Candle{testBar(t, 7, from.Add(10*time.Minute), 100)}}, nil
		}}
		vendor := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
			t.Fatal("vendor called inside hot tail")
			return Result{}, nil
		}}
		cov := &fakeCoverage{cov: fullCoverage(from, to)}
		router := newTestRouter(now, 2*time.Hour, db, vendor, cov)

		result, err := router.Route(context.Background(), SourceAuto, Request{StockID: 7, Timeframe: candles.Timeframe1m, From: from, To: to})
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		if result.Source != SourceAuto || result.Partial {
			t.Fatalf("unexpected source/partial: %s/%v", result.Source, result.Partial)
		}
		if len(db.calls) != 1 || len(vendor.calls) != 0 {
			t.Fatalf("dbCalls=%d vendorCalls=%d", len(db.calls), len(vendor.calls))
		}
	})

	t.Run("outside hot tail uses DB when coverage is complete", func(t *testing.T) {
		from := hotStart.Add(-3 * time.Hour)
		to := hotStart.Add(-time.Hour)
		db := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
			return Result{Candles: []candles.Candle{testBar(t, 7, from.Add(10*time.Minute), 100)}}, nil
		}}
		vendor := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
			t.Fatal("vendor called for a DB-covered cold range")
			return Result{}, nil
		}}
		router := newTestRouter(now, 2*time.Hour, db, vendor, &fakeCoverage{cov: fullCoverage(from, to)})

		result, err := router.Route(context.Background(), SourceAuto, Request{StockID: 7, Timeframe: candles.Timeframe1m, From: from, To: to})
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		if result.Source != SourceAuto || result.Partial {
			t.Fatalf("unexpected source/partial: %s/%v", result.Source, result.Partial)
		}
		if len(vendor.calls) != 0 || len(db.calls) != 1 {
			t.Fatalf("dbCalls=%d vendorCalls=%d", len(db.calls), len(vendor.calls))
		}
	})
}

func TestRouterAutoCoverageIncompleteUsesVendor(t *testing.T) {
	now := time.Date(2024, 1, 10, 12, 0, 0, 0, time.UTC)
	from := now.Add(-time.Hour)
	to := now
	db := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
		t.Fatal("db called when coverage is incomplete")
		return Result{}, nil
	}}
	vendor := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
		return Result{Candles: []candles.Candle{testBar(t, 7, from.Add(10*time.Minute), 100)}}, nil
	}}
	cov := &fakeCoverage{cov: candles.Coverage{Rows: 0}}
	router := newTestRouter(now, 7*24*time.Hour, db, vendor, cov)

	result, err := router.Route(context.Background(), SourceAuto, Request{StockID: 7, Timeframe: candles.Timeframe1m, From: from, To: to})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.Partial {
		t.Fatalf("vendor is the intended source when coverage is incomplete; partial should be false")
	}
	if len(vendor.calls) != 1 || len(db.calls) != 0 {
		t.Fatalf("dbCalls=%d vendorCalls=%d", len(db.calls), len(vendor.calls))
	}
}

func TestRouterAutoMergesAndDedupesLastWins(t *testing.T) {
	now := time.Date(2024, 1, 10, 12, 0, 0, 0, time.UTC)
	hotStart := now.Add(-2 * time.Hour) // 10:00
	from := hotStart.Add(-time.Hour)    // 09:00
	to := hotStart.Add(time.Hour)       // 11:00

	vendor := &fakeProvider{fetch: func(_ context.Context, req Request) (Result, error) {
		return Result{Candles: []candles.Candle{
			testBar(t, 7, hotStart.Add(-30*time.Minute), 100),
			testBar(t, 7, hotStart, 111), // boundary duplicate
		}}, nil
	}}
	db := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
		return Result{Candles: []candles.Candle{
			testBar(t, 7, hotStart, 222), // boundary duplicate, DB is last
			testBar(t, 7, hotStart.Add(30*time.Minute), 300),
		}}, nil
	}}
	cov := &fakeCoverage{fn: func(from, to time.Time) candles.Coverage {
		if !from.Before(hotStart) {
			return fullCoverage(from, to)
		}
		return candles.Coverage{}
	}}
	router := newTestRouter(now, 2*time.Hour, db, vendor, cov)

	result, err := router.Route(context.Background(), SourceAuto, Request{StockID: 7, Timeframe: candles.Timeframe1m, From: from, To: to})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(result.Candles) != 3 {
		t.Fatalf("expected 3 merged bars, got %d: %+v", len(result.Candles), result.Candles)
	}
	closeAtBoundary, _ := result.Candles[1].CloseFloat()
	if !result.Candles[1].BucketTime.Equal(hotStart) || closeAtBoundary != 222 {
		t.Fatalf("boundary bar = %s close=%v, want %s close=222", result.Candles[1].BucketTime, closeAtBoundary, hotStart)
	}
	if result.Partial {
		t.Fatalf("successful merge should not be partial")
	}
	if len(vendor.calls) != 1 || len(db.calls) != 1 {
		t.Fatalf("dbCalls=%d vendorCalls=%d", len(db.calls), len(vendor.calls))
	}
}

func TestRouterAutoVendorFailureFallsBackToDB(t *testing.T) {
	now := time.Date(2024, 1, 10, 12, 0, 0, 0, time.UTC)
	from := now.Add(-5 * time.Hour)
	to := now.Add(-4 * time.Hour)
	vendor := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
		return Result{}, errors.New("vendor down")
	}}
	db := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
		return Result{Candles: []candles.Candle{testBar(t, 7, from.Add(10*time.Minute), 100)}}, nil
	}}
	router := newTestRouter(now, 2*time.Hour, db, vendor, &fakeCoverage{cov: candles.Coverage{Rows: 0}})

	result, err := router.Route(context.Background(), SourceAuto, Request{StockID: 7, Timeframe: candles.Timeframe1m, From: from, To: to})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if !result.Partial || !result.Degraded || len(result.Candles) != 1 {
		t.Fatalf("expected degraded partial DB fallback, got partial=%v degraded=%v bars=%d", result.Partial, result.Degraded, len(result.Candles))
	}
}

func TestRouterAutoDBFailureFallsBackToVendor(t *testing.T) {
	now := time.Date(2024, 1, 10, 12, 0, 0, 0, time.UTC)
	from := now.Add(-time.Hour)
	to := now
	db := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
		return Result{}, errors.New("db down")
	}}
	vendor := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
		return Result{Candles: []candles.Candle{testBar(t, 7, from.Add(10*time.Minute), 100)}}, nil
	}}
	cov := &fakeCoverage{cov: fullCoverage(from, to)}
	router := newTestRouter(now, 7*24*time.Hour, db, vendor, cov)

	result, err := router.Route(context.Background(), SourceAuto, Request{StockID: 7, Timeframe: candles.Timeframe1m, From: from, To: to})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if !result.Partial || len(result.Candles) != 1 {
		t.Fatalf("expected partial vendor fallback, got partial=%v bars=%d", result.Partial, len(result.Candles))
	}
}

func TestRouterAutoEmptyWindowReturnsLatestPrevious(t *testing.T) {
	now := time.Date(2024, 1, 10, 12, 0, 0, 0, time.UTC)
	hotStart := now.Add(-2 * time.Hour)
	from := hotStart.Add(-time.Hour)
	to := hotStart.Add(time.Hour)
	vendorPrev := from.Add(30 * time.Minute)
	dbPrev := hotStart.Add(30 * time.Minute)

	vendor := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
		return Result{PreviousBucketTime: timePtr(vendorPrev)}, nil
	}}
	db := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
		return Result{PreviousBucketTime: timePtr(dbPrev)}, nil
	}}
	cov := &fakeCoverage{cov: fullCoverage(hotStart, to)}
	router := newTestRouter(now, 2*time.Hour, db, vendor, cov)

	result, err := router.Route(context.Background(), SourceAuto, Request{StockID: 7, Timeframe: candles.Timeframe1m, From: from, To: to})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.PreviousBucketTime == nil || !result.PreviousBucketTime.Equal(dbPrev) {
		t.Fatalf("PreviousBucketTime = %v, want latest previous %s", result.PreviousBucketTime, dbPrev)
	}
	if result.DataAsOf == nil || !result.DataAsOf.Equal(dbPrev) {
		t.Fatalf("DataAsOf = %v, want %s", result.DataAsOf, dbPrev)
	}
}

func TestRouterAutoVendorNotConfiguredFallsBackToDB(t *testing.T) {
	now := time.Date(2024, 1, 10, 12, 0, 0, 0, time.UTC)
	from := now.Add(-5 * time.Hour)
	to := now.Add(-4 * time.Hour)
	db := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
		return Result{Candles: []candles.Candle{testBar(t, 7, from.Add(10*time.Minute), 100)}}, nil
	}}
	router := newTestRouter(now, 2*time.Hour, db, nil, &fakeCoverage{cov: candles.Coverage{Rows: 0}})

	result, err := router.Route(context.Background(), SourceAuto, Request{StockID: 7, Timeframe: candles.Timeframe1m, From: from, To: to})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if !result.Partial || !result.Degraded || len(result.Candles) != 1 {
		t.Fatalf("expected degraded partial DB fallback, got partial=%v degraded=%v bars=%d", result.Partial, result.Degraded, len(result.Candles))
	}
}

func TestRouterAuto1sUsesCoveredDB(t *testing.T) {
	now := time.Date(2024, 1, 10, 12, 0, 0, 0, time.UTC)
	from := now.Add(-3 * time.Hour)
	to := now.Add(-2 * time.Hour)
	db := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
		return Result{Candles: []candles.Candle{testBar(t, 7, from.Add(30*time.Minute), 100)}}, nil
	}}
	vendor := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
		t.Fatal("vendor called for a DB-covered 1s range")
		return Result{}, nil
	}}
	router := newTestRouter(now, time.Hour, db, vendor, &fakeCoverage{cov: fullCoverage(from, to)})

	result, err := router.Route(context.Background(), SourceAuto, Request{StockID: 7, Timeframe: candles.Timeframe1s, From: from, To: to})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.Source != SourceAuto || len(result.Candles) != 1 || len(db.calls) != 1 || len(vendor.calls) != 0 {
		t.Fatalf("unexpected result: %+v dbCalls=%d vendorCalls=%d", result, len(db.calls), len(vendor.calls))
	}
}

type fakeAdjuster struct{ calls int }

func (f *fakeAdjuster) Adjust(_ context.Context, _ int, _ candles.Timeframe, bars []candles.Candle) ([]candles.Candle, error) {
	f.calls++
	out := append([]candles.Candle(nil), bars...)
	if len(out) > 0 {
		out[0].Close = out[0].Open
	}
	return out, nil
}

func TestRouterAppliesAdjusterWhenRequested(t *testing.T) {
	now := time.Date(2024, 1, 10, 12, 0, 0, 0, time.UTC)
	from := now.Add(-time.Hour)
	to := now
	db := &fakeProvider{fetch: func(context.Context, Request) (Result, error) {
		return Result{Candles: []candles.Candle{testBar(t, 7, from.Add(time.Minute), 100)}}, nil
	}}
	adjuster := &fakeAdjuster{}
	router := NewRouter(RouterConfig{
		DB:       db,
		Coverage: &fakeCoverage{cov: fullCoverage(from, to)},
		Adjuster: adjuster,
		HotTail:  7 * 24 * time.Hour,
		Now:      func() time.Time { return now },
	})

	if _, err := router.Route(context.Background(), SourceDB, Request{
		StockID: 7, Timeframe: candles.Timeframe1m, From: from, To: to,
	}); err != nil {
		t.Fatalf("Route without adjust: %v", err)
	}
	if adjuster.calls != 0 {
		t.Fatalf("adjuster called without adjust=true")
	}

	result, err := router.Route(context.Background(), SourceDB, Request{
		StockID: 7, Timeframe: candles.Timeframe1m, From: from, To: to, Adjust: true,
	})
	if err != nil {
		t.Fatalf("Route with adjust: %v", err)
	}
	if adjuster.calls != 1 || len(result.Candles) != 1 {
		t.Fatalf("adjuster calls=%d bars=%d", adjuster.calls, len(result.Candles))
	}
	closeValue, _ := result.Candles[0].CloseFloat()
	if closeValue != 100 {
		t.Fatalf("adjusted close = %v, want 100", closeValue)
	}
}
