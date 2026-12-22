package httpx_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/strategy-street/api/internal/backfill"
	"github.com/strategy-street/api/internal/blob"
	"github.com/strategy-street/api/internal/dataset"
	"github.com/strategy-street/api/internal/httpx"
	marketprovider "github.com/strategy-street/api/internal/marketdata/provider"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/store/metadata"
	"github.com/strategy-street/api/internal/upstox/historical"
)

type fakeStockLookup struct {
	stocks map[string]*metadata.Stock
	err    error
}

func (f *fakeStockLookup) GetStockBySymbol(_ context.Context, symbol string) (*metadata.Stock, error) {
	if f.err != nil {
		return nil, f.err
	}
	st, ok := f.stocks[symbol]
	if !ok {
		return nil, &metadata.NotFoundError{Entity: "stock", Key: symbol}
	}
	return st, nil
}

type ensureCall struct {
	stockID       int
	instrumentKey string
	tf            candles.Timeframe
	from          time.Time
	to            time.Time
	priority      historical.Priority
}

type fakeBackfillService struct {
	result backfill.EnsureResult
	err    error
	calls  []ensureCall
}

func (f *fakeBackfillService) Plan(_ context.Context, _ int, _ candles.Timeframe, _, _ time.Time) ([]backfill.Gap, error) {
	return nil, nil
}

func (f *fakeBackfillService) Run(_ context.Context, _ int, _ string, _ candles.Timeframe, _ []backfill.Gap, _ historical.Priority) error {
	return nil
}

func (f *fakeBackfillService) EnsureFresh(
	_ context.Context,
	stockID int,
	instrumentKey string,
	tf candles.Timeframe,
	from, to time.Time,
	p historical.Priority,
) (backfill.EnsureResult, error) {
	f.calls = append(f.calls, ensureCall{
		stockID:       stockID,
		instrumentKey: instrumentKey,
		tf:            tf,
		from:          from,
		to:            to,
		priority:      p,
	})
	if f.err != nil {
		return backfill.EnsureResult{}, f.err
	}
	return f.result, nil
}

func (f *fakeBackfillService) Start(_ context.Context) {}
func (f *fakeBackfillService) Close() error            { return nil }

type fakeCandleProvider struct {
	result           marketprovider.Result
	err              error
	coverageComplete bool
	sources          []marketprovider.Source
	calls            []marketprovider.Request
}

func (f *fakeCandleProvider) Route(_ context.Context, source marketprovider.Source, req marketprovider.Request) (marketprovider.Result, error) {
	f.sources = append(f.sources, source)
	f.calls = append(f.calls, req)
	if f.err != nil {
		return marketprovider.Result{}, f.err
	}
	return f.result, nil
}

func (f *fakeCandleProvider) CoverageComplete(context.Context, marketprovider.Request) bool {
	return f.coverageComplete
}

func mustNumeric(t *testing.T, v float64) candles.Candle {
	t.Helper()
	o, err := candles.Float64ToNumeric(v)
	if err != nil {
		t.Fatalf("Float64ToNumeric: %v", err)
	}
	h, err := candles.Float64ToNumeric(v + 2)
	if err != nil {
		t.Fatalf("Float64ToNumeric: %v", err)
	}
	l, err := candles.Float64ToNumeric(v - 1)
	if err != nil {
		t.Fatalf("Float64ToNumeric: %v", err)
	}
	c, err := candles.Float64ToNumeric(v + 1)
	if err != nil {
		t.Fatalf("Float64ToNumeric: %v", err)
	}
	return candles.Candle{
		Open:  o,
		High:  h,
		Low:   l,
		Close: c,
	}
}

func TestCandlesHandlerCachedResponse(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)

	stocks := &fakeStockLookup{
		stocks: map[string]*metadata.Stock{
			"TCS": {
				ID:            42,
				Symbol:        "TCS",
				InstrumentKey: "NSE_EQ|INE467B01029",
			},
		},
	}

	store := candles.NewMemoryStore()
	barTime := time.Date(2024, 1, 2, 3, 45, 0, 0, time.UTC) // 09:15 IST
	base := mustNumeric(t, 3800.5)
	base.StockID = 42
	base.BucketTime = barTime
	base.Volume = 1500
	if err := store.UpsertBatch(context.Background(), candles.Timeframe1m, []candles.Candle{base}); err != nil {
		t.Fatalf("UpsertBatch failed: %v", err)
	}

	bf := &fakeBackfillService{
		result: backfill.EnsureResult{
			BackfillPending: false,
			Status:          backfill.JobStatusCompleted,
		},
	}

	router := httpx.NewRouter(logger, &mockReadinessChecker{}, httpx.WithBackfill(stocks, store, bf))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/candles/tcs?tf=1m&from=2024-01-02T03:45:00Z&to=2024-01-02T04:00:00Z", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp httpx.CandlesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}

	if len(resp.Candles) != 1 {
		t.Fatalf("expected 1 cached candle, got %d", len(resp.Candles))
	}
	if resp.Candles[0].StockID != 42 || resp.Candles[0].Volume != 1500 {
		t.Fatalf("unexpected candle returned: %+v", resp.Candles[0])
	}
	if resp.BackfillPending {
		t.Fatalf("expected backfill_pending=false, got true")
	}
	if resp.Progress.BarsFetched != 0 || resp.Progress.BarsExpected != 0 {
		t.Fatalf("expected zero progress, got %+v", resp.Progress)
	}
	if resp.Source != "db" {
		t.Fatalf("expected default source db, got %q", resp.Source)
	}
	if resp.DataAsOf == nil || !resp.DataAsOf.Equal(barTime) {
		t.Fatalf("expected data_as_of=%s, got %v", barTime, resp.DataAsOf)
	}
	if resp.Partial {
		t.Fatalf("expected partial=false for source=db")
	}
	if !resp.Persisted {
		t.Fatalf("expected persisted=true for source=db")
	}

	if len(bf.calls) != 1 {
		t.Fatalf("expected 1 EnsureFresh call, got %d", len(bf.calls))
	}
	if bf.calls[0].priority != historical.P1UI {
		t.Fatalf("expected historical.P1UI priority, got %v", bf.calls[0].priority)
	}
	if bf.calls[0].instrumentKey != "NSE_EQ|INE467B01029" {
		t.Fatalf("unexpected instrument key: %q", bf.calls[0].instrumentKey)
	}
}

func TestCandlesHandlerBackfillPendingAndProgress(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)

	stocks := &fakeStockLookup{
		stocks: map[string]*metadata.Stock{
			"RELIANCE": {
				ID:            7,
				Symbol:        "RELIANCE",
				InstrumentKey: "NSE_EQ|INE002A01018",
			},
		},
	}
	store := candles.NewMemoryStore()
	bf := &fakeBackfillService{
		result: backfill.EnsureResult{
			JobID:           99,
			BackfillPending: true,
			BarsFetched:     120,
			BarsExpected:    375,
			Status:          backfill.JobStatusRunning,
		},
	}

	router := httpx.NewRouter(logger, &mockReadinessChecker{}, httpx.WithBackfill(stocks, store, bf))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/candles/RELIANCE?tf=1m&from=2024-01-02&to=2024-01-02", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp httpx.CandlesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}

	if resp.Candles == nil || len(resp.Candles) != 0 {
		t.Fatalf("expected empty non-nil candles slice, got %v", resp.Candles)
	}
	if !resp.BackfillPending {
		t.Fatalf("expected backfill_pending=true, got false")
	}
	if resp.Progress.BarsFetched != 120 || resp.Progress.BarsExpected != 375 {
		t.Fatalf("expected progress 120/375, got %+v", resp.Progress)
	}
}

func TestCandlesHandlerInvalidTimeframeAndRange(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)

	stocks := &fakeStockLookup{stocks: map[string]*metadata.Stock{}}
	store := candles.NewMemoryStore()
	bf := &fakeBackfillService{}
	router := httpx.NewRouter(logger, &mockReadinessChecker{}, httpx.WithBackfill(stocks, store, bf))

	cases := []struct {
		name string
		url  string
		code string
	}{
		{
			name: "invalid timeframe",
			url:  "/api/v1/candles/TCS?tf=2m&from=2024-01-01&to=2024-01-02",
			code: "invalid_timeframe",
		},
		{
			name: "missing timeframe",
			url:  "/api/v1/candles/TCS?from=2024-01-01&to=2024-01-02",
			code: "invalid_timeframe",
		},
		{
			name: "missing from",
			url:  "/api/v1/candles/TCS?tf=1m&to=2024-01-02",
			code: "invalid_time_range",
		},
		{
			name: "invalid from",
			url:  "/api/v1/candles/TCS?tf=1m&from=not-a-date",
			code: "invalid_time_range",
		},
		{
			name: "from after to",
			url:  "/api/v1/candles/TCS?tf=1m&from=2024-01-05&to=2024-01-02",
			code: "invalid_time_range",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.url, nil)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected status 400, got %d: %s", rec.Code, rec.Body.String())
			}

			var env httpx.ErrorEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("unmarshal error envelope: %v", err)
			}
			if env.Error.Code != tc.code {
				t.Fatalf("expected error code %q, got %q", tc.code, env.Error.Code)
			}
		})
	}
}

func TestCandlesHandlerUnknownSymbol(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)

	stocks := &fakeStockLookup{stocks: map[string]*metadata.Stock{}}
	store := candles.NewMemoryStore()
	bf := &fakeBackfillService{}
	router := httpx.NewRouter(logger, &mockReadinessChecker{}, httpx.WithBackfill(stocks, store, bf))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/candles/UNKNOWN?tf=1m&from=2024-01-01&to=2024-01-02", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected status 404, got %d: %s", rec.Code, rec.Body.String())
	}

	var env httpx.ErrorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal error envelope: %v", err)
	}
	if env.Error.Code != "symbol_not_found" {
		t.Fatalf("expected error code 'symbol_not_found', got %q", env.Error.Code)
	}
}

func TestCandlesHandlerEnsureFreshFailureDegradesGracefully(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)

	stocks := &fakeStockLookup{
		stocks: map[string]*metadata.Stock{
			"INFY": {
				ID:            11,
				Symbol:        "INFY",
				InstrumentKey: "NSE_EQ|INE009A01021",
			},
		},
	}
	store := candles.NewMemoryStore()
	bf := &fakeBackfillService{
		err: errors.New("circuit open"),
	}
	router := httpx.NewRouter(logger, &mockReadinessChecker{}, httpx.WithBackfill(stocks, store, bf))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/candles/INFY?tf=1m&from=2024-01-01&to=2024-01-02", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200 on graceful degradation, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp httpx.CandlesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.BackfillPending {
		t.Fatalf("expected backfill_pending=false when EnsureFresh fails")
	}
}

func TestCandlesHandlerReturnsPreviousBucketForEmptyWindow(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)

	stocks := &fakeStockLookup{
		stocks: map[string]*metadata.Stock{
			"TCS": {
				ID:            42,
				Symbol:        "TCS",
				InstrumentKey: "NSE_EQ|INE467B01029",
			},
		},
	}

	store := candles.NewMemoryStore()
	barTime := time.Date(2024, 1, 2, 3, 45, 0, 0, time.UTC)
	bar := mustNumeric(t, 3800.5)
	bar.StockID = 42
	bar.BucketTime = barTime
	bar.Volume = 1500
	if err := store.UpsertBatch(context.Background(), candles.Timeframe1m, []candles.Candle{bar}); err != nil {
		t.Fatalf("UpsertBatch failed: %v", err)
	}

	router := httpx.NewRouter(
		logger,
		&mockReadinessChecker{},
		httpx.WithBackfill(stocks, store, &fakeBackfillService{}),
	)

	// Window after the only bar: empty, but previous_bucket_time points at it.
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/candles/TCS?tf=1m&from=2024-01-10T00:00:00Z&to=2024-01-11T00:00:00Z", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp httpx.CandlesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if len(resp.Candles) != 0 {
		t.Fatalf("expected empty window, got %d candles", len(resp.Candles))
	}
	if resp.PreviousBucketTime == nil || !resp.PreviousBucketTime.Equal(barTime) {
		t.Fatalf("expected previous_bucket_time=%s, got %v", barTime, resp.PreviousBucketTime)
	}

	// A window containing the bar must not include the gap hint.
	req = httptest.NewRequest(http.MethodGet,
		"/api/v1/candles/TCS?tf=1m&from=2024-01-02T03:45:00Z&to=2024-01-02T04:00:00Z", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	resp = httpx.CandlesResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if len(resp.Candles) != 1 {
		t.Fatalf("expected 1 candle, got %d", len(resp.Candles))
	}
	if resp.PreviousBucketTime != nil {
		t.Fatalf("expected no previous_bucket_time, got %v", resp.PreviousBucketTime)
	}
}

func TestCandlesHandlerDataUnavailableReturns422(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	stocks := &fakeStockLookup{
		stocks: map[string]*metadata.Stock{
			"TCS": {ID: 42, Symbol: "TCS", InstrumentKey: "NSE_EQ|INE467B01029"},
		},
	}
	provider := &fakeCandleProvider{coverageComplete: false}
	bf := &fakeBackfillService{err: backfill.ErrDataUnavailable}
	router := httpx.NewRouter(
		logger,
		&mockReadinessChecker{},
		httpx.WithBackfill(stocks, candles.NewMemoryStore(), bf),
		httpx.WithCandleProvider(provider),
	)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/candles/TCS?tf=1m&from=2024-01-01T00:00:00Z&to=2024-06-01T00:00:00Z&source=smart&persist=1", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected status 422, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "data_unavailable") {
		t.Fatalf("expected data_unavailable error code, got %s", rec.Body.String())
	}
}

func TestCandlesHandlerUnconfiguredReturns503(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	router := httpx.NewRouter(logger, &mockReadinessChecker{})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/candles/TCS?tf=1m&from=2024-01-01", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected status 503, got %d", rec.Code)
	}
}

func TestCandlesHandlerInvalidSource(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	stocks := &fakeStockLookup{
		stocks: map[string]*metadata.Stock{
			"TCS": {ID: 42, Symbol: "TCS", InstrumentKey: "NSE_EQ|INE467B01029"},
		},
	}
	provider := &fakeCandleProvider{}
	router := httpx.NewRouter(
		logger,
		&mockReadinessChecker{},
		httpx.WithBackfill(stocks, candles.NewMemoryStore(), &fakeBackfillService{}),
		httpx.WithCandleProvider(provider),
	)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/candles/TCS?tf=1m&from=2024-01-01&source=binance", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d: %s", rec.Code, rec.Body.String())
	}
	var env httpx.ErrorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal error envelope: %v", err)
	}
	if env.Error.Code != "invalid_source" {
		t.Fatalf("expected invalid_source, got %q", env.Error.Code)
	}
	if len(provider.calls) != 0 {
		t.Fatalf("provider should not be called for an invalid source")
	}
}

func TestCandlesHandlerVendorSourceSkipsBackfill(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	barTime := time.Date(2024, 1, 2, 3, 45, 0, 0, time.UTC)
	bar := mustNumeric(t, 3800.5)
	bar.StockID = 42
	bar.BucketTime = barTime
	bar.Volume = 1500

	stocks := &fakeStockLookup{
		stocks: map[string]*metadata.Stock{
			"TCS": {ID: 42, Symbol: "TCS", InstrumentKey: "NSE_EQ|INE467B01029"},
		},
	}
	bf := &fakeBackfillService{result: backfill.EnsureResult{BackfillPending: true}}
	provider := &fakeCandleProvider{result: marketprovider.Result{
		Candles:  []candles.Candle{bar},
		Source:   marketprovider.SourceUpstox,
		DataAsOf: &barTime,
	}}
	router := httpx.NewRouter(
		logger,
		&mockReadinessChecker{},
		httpx.WithBackfill(stocks, candles.NewMemoryStore(), bf),
		httpx.WithCandleProvider(provider),
	)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/candles/TCS?tf=1m&from=2024-01-02T03:45:00Z&to=2024-01-02T04:00:00Z&source=upstox", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp httpx.CandlesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.Source != "upstox" || resp.Partial {
		t.Fatalf("unexpected source/partial: %q/%v", resp.Source, resp.Partial)
	}
	if len(resp.Candles) != 1 || resp.Candles[0].StockID != 42 {
		t.Fatalf("unexpected candles: %+v", resp.Candles)
	}
	if resp.DataAsOf == nil || !resp.DataAsOf.Equal(barTime) {
		t.Fatalf("DataAsOf = %v, want %s", resp.DataAsOf, barTime)
	}
	if len(bf.calls) != 0 {
		t.Fatalf("backfill must not run for source=upstox, got %d calls", len(bf.calls))
	}
	if len(provider.sources) != 1 || provider.sources[0] != marketprovider.SourceUpstox {
		t.Fatalf("unexpected provider sources: %v", provider.sources)
	}
}

func TestCandlesHandlerDecodesPercentEncodedSymbol(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	barTime := time.Date(2024, 1, 2, 3, 45, 0, 0, time.UTC)
	bar := mustNumeric(t, 100.0)
	bar.StockID = 7
	bar.BucketTime = barTime

	stocks := &fakeStockLookup{
		stocks: map[string]*metadata.Stock{
			"M&M": {ID: 7, Symbol: "M&M", InstrumentKey: "NSE_EQ|INE101A01026"},
		},
	}
	provider := &fakeCandleProvider{result: marketprovider.Result{
		Candles:  []candles.Candle{bar},
		Source:   marketprovider.SourceUpstox,
		DataAsOf: &barTime,
	}}
	router := httpx.NewRouter(
		logger,
		&mockReadinessChecker{},
		httpx.WithBackfill(stocks, candles.NewMemoryStore(), &fakeBackfillService{}),
		httpx.WithCandleProvider(provider),
	)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/candles/M%26M?tf=1m&from=2024-01-02T03:45:00Z&to=2024-01-02T04:00:00Z&source=upstox", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(provider.calls) != 1 || provider.calls[0].Symbol != "M&M" {
		t.Fatalf("expected decoded symbol M&M, got calls: %+v", provider.calls)
	}
}

func TestCandlesHandlerAutoSourceFields(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	barTime := time.Date(2024, 1, 2, 3, 45, 0, 0, time.UTC)
	bar := mustNumeric(t, 3800.5)
	bar.StockID = 42
	bar.BucketTime = barTime

	stocks := &fakeStockLookup{
		stocks: map[string]*metadata.Stock{
			"TCS": {ID: 42, Symbol: "TCS", InstrumentKey: "NSE_EQ|INE467B01029"},
		},
	}
	provider := &fakeCandleProvider{result: marketprovider.Result{
		Candles:  []candles.Candle{bar},
		Source:   marketprovider.SourceAuto,
		DataAsOf: &barTime,
		Partial:  true,
	}}
	router := httpx.NewRouter(
		logger,
		&mockReadinessChecker{},
		httpx.WithBackfill(stocks, candles.NewMemoryStore(), &fakeBackfillService{}),
		httpx.WithCandleProvider(provider),
	)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/candles/TCS?tf=1m&from=2024-01-02T03:45:00Z&to=2024-01-02T04:00:00Z&source=auto", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp httpx.CandlesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.Source != "auto" || !resp.Partial {
		t.Fatalf("unexpected source/partial: %q/%v", resp.Source, resp.Partial)
	}
	if len(provider.sources) != 1 || provider.sources[0] != marketprovider.SourceAuto {
		t.Fatalf("unexpected provider sources: %v", provider.sources)
	}
}

func TestCandlesHandlerVendor1sReadThrough(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	barTime := time.Date(2024, 1, 2, 3, 45, 0, 0, time.UTC)
	bar := mustNumeric(t, 3800.5)
	bar.StockID = 42
	bar.BucketTime = barTime

	stocks := &fakeStockLookup{
		stocks: map[string]*metadata.Stock{
			"TCS": {ID: 42, Symbol: "TCS", InstrumentKey: "NSE_EQ|INE467B01029"},
		},
	}
	provider := &fakeCandleProvider{result: marketprovider.Result{
		Candles:  []candles.Candle{bar},
		Source:   marketprovider.SourceUpstox,
		DataAsOf: &barTime,
	}}
	router := httpx.NewRouter(
		logger,
		&mockReadinessChecker{},
		httpx.WithBackfill(stocks, candles.NewMemoryStore(), &fakeBackfillService{}),
		httpx.WithCandleProvider(provider),
	)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/candles/TCS?tf=1s&from=2024-01-02T03:45:00Z&to=2024-01-02T04:00:00Z&source=upstox", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp httpx.CandlesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.Source != "upstox" || len(resp.Candles) != 1 {
		t.Fatalf("unexpected response: source=%q candles=%d", resp.Source, len(resp.Candles))
	}
}

func TestCandlesHandlerAutoUsesRealProviderHotTail(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	stocks := &fakeStockLookup{
		stocks: map[string]*metadata.Stock{
			"TCS": {ID: 42, Symbol: "TCS", InstrumentKey: "NSE_EQ|INE467B01029"},
		},
	}
	store := candles.NewMemoryStore()
	barTime := time.Date(2024, 1, 2, 3, 45, 0, 0, time.UTC)
	bar := mustNumeric(t, 3800.5)
	bar.StockID = 42
	bar.BucketTime = barTime
	if err := store.UpsertBatch(context.Background(), candles.Timeframe1m, []candles.Candle{bar}); err != nil {
		t.Fatalf("UpsertBatch: %v", err)
	}

	bf := &fakeBackfillService{}
	provider := marketprovider.NewRouter(marketprovider.RouterConfig{
		DB:       marketprovider.NewDBProvider(store, logger),
		Coverage: store,
		HotTail:  7 * 24 * time.Hour,
		Now:      func() time.Time { return barTime.Add(time.Minute) },
		Logger:   logger,
	})
	router := httpx.NewRouter(
		logger,
		&mockReadinessChecker{},
		httpx.WithBackfill(stocks, store, bf),
		httpx.WithCandleProvider(provider),
	)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/candles/TCS?tf=1m&from=2024-01-02T03:45:00Z&to=2024-01-02T03:46:00Z&source=auto", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp httpx.CandlesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.Source != "auto" || resp.Partial {
		t.Fatalf("unexpected source/partial: %q/%v", resp.Source, resp.Partial)
	}
	if len(resp.Candles) != 1 {
		t.Fatalf("expected 1 candle, got %d", len(resp.Candles))
	}
	if len(bf.calls) != 0 {
		t.Fatalf("backfill must not run for source=auto, got %d calls", len(bf.calls))
	}
}

func TestCandlesHandlerPersistFlag(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	stocks := &fakeStockLookup{
		stocks: map[string]*metadata.Stock{
			"TCS": {ID: 42, Symbol: "TCS", InstrumentKey: "NSE_EQ|INE467B01029"},
		},
	}
	barTime := time.Date(2024, 1, 2, 3, 45, 0, 0, time.UTC)
	bar := mustNumeric(t, 3800.5)
	bar.StockID = 42
	bar.BucketTime = barTime
	provider := &fakeCandleProvider{result: marketprovider.Result{
		Candles:   []candles.Candle{bar},
		Source:    marketprovider.SourceUpstox,
		DataAsOf:  &barTime,
		Persisted: true,
	}}
	router := httpx.NewRouter(
		logger,
		&mockReadinessChecker{},
		httpx.WithBackfill(stocks, candles.NewMemoryStore(), &fakeBackfillService{}),
		httpx.WithCandleProvider(provider),
	)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/candles/TCS?tf=1m&from=2024-01-02T03:45:00Z&to=2024-01-02T04:00:00Z&source=upstox&persist=1", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp httpx.CandlesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !resp.Persisted {
		t.Fatalf("expected persisted=true")
	}
	if len(provider.calls) != 1 || !provider.calls[0].Persist {
		t.Fatalf("expected per-request persist=true, got %+v", provider.calls)
	}
}

func TestCandlesHandlerInvalidPersistFlag(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	stocks := &fakeStockLookup{
		stocks: map[string]*metadata.Stock{
			"TCS": {ID: 42, Symbol: "TCS", InstrumentKey: "NSE_EQ|INE467B01029"},
		},
	}
	provider := &fakeCandleProvider{}
	router := httpx.NewRouter(
		logger,
		&mockReadinessChecker{},
		httpx.WithBackfill(stocks, candles.NewMemoryStore(), &fakeBackfillService{}),
		httpx.WithCandleProvider(provider),
	)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/candles/TCS?tf=1m&from=2024-01-02T03:45:00Z&to=2024-01-02T04:00:00Z&persist=yes", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d: %s", rec.Code, rec.Body.String())
	}
	var env httpx.ErrorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal error envelope: %v", err)
	}
	if env.Error.Code != "invalid_persist" {
		t.Fatalf("expected invalid_persist, got %q", env.Error.Code)
	}
	if len(provider.calls) != 0 {
		t.Fatalf("provider should not be called for invalid persist flag")
	}
}

func TestCandlesHandlerAutoSourceUnavailable(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	stocks := &fakeStockLookup{
		stocks: map[string]*metadata.Stock{
			"TCS": {ID: 42, Symbol: "TCS", InstrumentKey: "NSE_EQ|INE467B01029"},
		},
	}
	provider := &fakeCandleProvider{err: marketprovider.ErrSourceNotConfigured}
	router := httpx.NewRouter(
		logger,
		&mockReadinessChecker{},
		httpx.WithBackfill(stocks, candles.NewMemoryStore(), &fakeBackfillService{}),
		httpx.WithCandleProvider(provider),
	)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/candles/TCS?tf=1m&from=2024-01-02T03:45:00Z&to=2024-01-02T04:00:00Z&source=auto", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected status 503, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestCandlesHandlerColdPersistReturns202Preparing(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	stocks := &fakeStockLookup{
		stocks: map[string]*metadata.Stock{
			"TCS": {ID: 42, Symbol: "TCS", InstrumentKey: "NSE_EQ|INE467B01029"},
		},
	}
	provider := &fakeCandleProvider{coverageComplete: false}
	bf := &fakeBackfillService{result: backfill.EnsureResult{
		JobID:           123,
		BackfillPending: true,
		BarsFetched:     0,
		BarsExpected:    90000,
		Status:          backfill.JobStatusPending,
	}}
	router := httpx.NewRouter(
		logger,
		&mockReadinessChecker{},
		httpx.WithBackfill(stocks, candles.NewMemoryStore(), bf),
		httpx.WithCandleProvider(provider),
	)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/candles/TCS?tf=1m&from=2024-01-01&to=2024-06-01&source=auto&persist=1&adjust=1", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected status 202, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp httpx.CandlesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !resp.Partial || resp.JobID != 123 || resp.Status != "pending" {
		t.Fatalf("unexpected preparing response: %+v", resp)
	}
	if resp.RetryAfterSeconds <= 0 {
		t.Fatalf("expected retry_after_seconds, got %d", resp.RetryAfterSeconds)
	}
	if len(provider.calls) != 0 {
		t.Fatalf("provider must not be called while preparing, got %d calls", len(provider.calls))
	}
	if len(bf.calls) != 1 {
		t.Fatalf("expected 1 EnsureFresh call, got %d", len(bf.calls))
	}
	if bf.calls[0].priority != historical.P2PaperWarmup {
		t.Fatalf("expected P2 priority, got %v", bf.calls[0].priority)
	}
}

func TestCandlesHandlerWarmPersistPassesAdjustAndServesDB(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	barTime := time.Date(2024, 1, 2, 3, 45, 0, 0, time.UTC)
	bar := mustNumeric(t, 100)
	bar.StockID = 42
	bar.BucketTime = barTime
	bar.Volume = 10

	stocks := &fakeStockLookup{
		stocks: map[string]*metadata.Stock{
			"TCS": {ID: 42, Symbol: "TCS", InstrumentKey: "NSE_EQ|INE467B01029"},
		},
	}
	provider := &fakeCandleProvider{
		coverageComplete: true,
		result: marketprovider.Result{
			Candles:   []candles.Candle{bar},
			Source:    marketprovider.SourceDB,
			DataAsOf:  &barTime,
			Persisted: true,
		},
	}
	router := httpx.NewRouter(
		logger,
		&mockReadinessChecker{},
		httpx.WithBackfill(stocks, candles.NewMemoryStore(), &fakeBackfillService{}),
		httpx.WithCandleProvider(provider),
	)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/candles/TCS?tf=1m&from=2024-01-01&to=2024-06-01&source=auto&persist=1&adjust=1", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(provider.calls) != 1 {
		t.Fatalf("expected provider call, got %d", len(provider.calls))
	}
	if !provider.calls[0].Adjust || !provider.calls[0].Persist {
		t.Fatalf("adjust/persist not forwarded: %+v", provider.calls[0])
	}
}

func TestCandlesHandlerInvalidAdjust(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	router := httpx.NewRouter(
		logger,
		&mockReadinessChecker{},
		httpx.WithBackfill(&fakeStockLookup{}, candles.NewMemoryStore(), &fakeBackfillService{}),
		httpx.WithCandleProvider(&fakeCandleProvider{}),
	)
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/candles/TCS?tf=1m&from=2024-01-01&adjust=maybe", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestCandlesHandlerPinsDatasetAndDedupes(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	stocks := &fakeStockLookup{
		stocks: map[string]*metadata.Stock{
			"TCS": {ID: 42, Symbol: "TCS", InstrumentKey: "NSE_EQ|INE467B01029"},
		},
	}

	first := mustNumeric(t, 100)
	first.StockID = 42
	first.BucketTime = time.Date(2024, 1, 2, 3, 45, 0, 0, time.UTC)
	first.Volume = 1000
	second := mustNumeric(t, 101)
	second.StockID = 42
	second.BucketTime = first.BucketTime.Add(time.Minute)
	second.Volume = 1200
	bars := []candles.Candle{first, second}
	lastBar := second.BucketTime

	provider := &fakeCandleProvider{result: marketprovider.Result{
		Candles:   bars,
		Source:    marketprovider.SourceAuto,
		DataAsOf:  &lastBar,
		Persisted: true,
	}}
	dir := t.TempDir()
	store, err := blob.NewLocalStorage(blob.LocalConfig{BaseDir: dir})
	if err != nil {
		t.Fatalf("blob store: %v", err)
	}
	router := httpx.NewRouter(
		logger,
		&mockReadinessChecker{},
		httpx.WithBackfill(stocks, candles.NewMemoryStore(), &fakeBackfillService{}),
		httpx.WithCandleProvider(provider),
		httpx.WithCandlesDatasetStore(store),
	)

	call := func() httpx.CandlesResponse {
		req := httptest.NewRequest(http.MethodGet,
			"/api/v1/candles/TCS?tf=1m&from=2024-01-02T03:45:00Z&to=2024-01-02T04:00:00Z&pin=1", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var resp httpx.CandlesResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return resp
	}

	resp1 := call()
	wantHash, err := dataset.Hash(bars)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if resp1.DatasetHash != wantHash {
		t.Fatalf("dataset_hash = %q, want %q", resp1.DatasetHash, wantHash)
	}
	if resp1.DatasetURI != "local://datasets/"+wantHash+".json" {
		t.Fatalf("dataset_uri = %q", resp1.DatasetURI)
	}
	if resp1.DataAsOf == nil || !resp1.DataAsOf.Equal(lastBar) {
		t.Fatalf("data_as_of = %v, want %s", resp1.DataAsOf, lastBar)
	}
	exists, err := store.Exists(context.Background(), "datasets/"+wantHash+".json")
	if err != nil || !exists {
		t.Fatalf("dataset artifact missing: exists=%v err=%v", exists, err)
	}

	resp2 := call()
	if resp2.DatasetHash != resp1.DatasetHash || resp2.DatasetURI != resp1.DatasetURI {
		t.Fatalf("rerun changed dataset identity: %+v vs %+v", resp1, resp2)
	}
}

func TestCandlesHandlerPinRequiresStorage(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	stocks := &fakeStockLookup{
		stocks: map[string]*metadata.Stock{
			"TCS": {ID: 42, Symbol: "TCS", InstrumentKey: "NSE_EQ|INE467B01029"},
		},
	}
	router := httpx.NewRouter(
		logger,
		&mockReadinessChecker{},
		httpx.WithBackfill(stocks, candles.NewMemoryStore(), &fakeBackfillService{}),
		httpx.WithCandleProvider(&fakeCandleProvider{}),
	)
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/candles/TCS?tf=1m&from=2024-01-02T03:45:00Z&to=2024-01-02T04:00:00Z&pin=1", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d: %s", rec.Code, rec.Body.String())
	}
}
