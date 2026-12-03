package provider

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/upstox/historical"
)

func testBar(t *testing.T, stockID int, at time.Time, closePrice float64) candles.Candle {
	t.Helper()
	bar, err := candles.NewCandleFromFloats(stockID, at.UTC(), closePrice, closePrice+1, closePrice-1, closePrice, 100, 5)
	if err != nil {
		t.Fatalf("NewCandleFromFloats: %v", err)
	}
	return bar
}

func timePtr(t time.Time) *time.Time {
	t = t.UTC()
	return &t
}

type fakeReader struct {
	bars      []candles.Candle
	rangeErr  error
	prev      time.Time
	prevErr   error
	prevCalls []time.Time
}

func (f *fakeReader) Range(_ context.Context, _ int, _ candles.Timeframe, _, _ time.Time) ([]candles.Candle, error) {
	if f.rangeErr != nil {
		return nil, f.rangeErr
	}
	return f.bars, nil
}

func (f *fakeReader) PreviousTime(_ context.Context, _ int, _ candles.Timeframe, before time.Time) (time.Time, error) {
	f.prevCalls = append(f.prevCalls, before)
	if f.prevErr != nil {
		return time.Time{}, f.prevErr
	}
	return f.prev, nil
}

type vendorCall struct {
	instrumentKey string
	tf            candles.Timeframe
	from          time.Time
	to            time.Time
	priority      historical.Priority
}

type fakeHistorical struct {
	fetch func(ctx context.Context, instrumentKey string, tf candles.Timeframe, from, to time.Time, p historical.Priority) ([]candles.Candle, error)
	calls []vendorCall
}

func (f *fakeHistorical) Fetch(ctx context.Context, instrumentKey string, tf candles.Timeframe, from, to time.Time, p historical.Priority) ([]candles.Candle, error) {
	f.calls = append(f.calls, vendorCall{instrumentKey: instrumentKey, tf: tf, from: from, to: to, priority: p})
	if f.fetch == nil {
		return []candles.Candle{}, nil
	}
	return f.fetch(ctx, instrumentKey, tf, from, to, p)
}

func TestParseSource(t *testing.T) {
	cases := []struct {
		raw  string
		want Source
		ok   bool
	}{
		{"", SourceDB, true},
		{"db", SourceDB, true},
		{" DB ", SourceDB, true},
		{"upstox", SourceUpstox, true},
		{"AUTO", SourceAuto, true},
		{"binance", "", false},
	}
	for _, tc := range cases {
		got, err := ParseSource(tc.raw)
		if tc.ok {
			if err != nil || got != tc.want {
				t.Fatalf("ParseSource(%q) = %q, %v; want %q, nil", tc.raw, got, err, tc.want)
			}
		} else if !errors.Is(err, ErrInvalidSource) {
			t.Fatalf("ParseSource(%q) error = %v, want ErrInvalidSource", tc.raw, err)
		}
	}
}

func TestDBProviderFetchNormalizesAndReportsDataAsOf(t *testing.T) {
	from := time.Date(2024, 1, 2, 3, 45, 0, 0, time.UTC)
	bars := []candles.Candle{
		testBar(t, 7, from.Add(time.Minute), 102),
		testBar(t, 7, from, 100),
		testBar(t, 7, from, 101), // duplicate timestamp: last wins
	}
	reader := &fakeReader{bars: bars}
	p := NewDBProvider(reader, nil)

	result, err := p.Fetch(context.Background(), Request{
		StockID:   7,
		Symbol:    "TCS",
		Timeframe: candles.Timeframe1m,
		From:      from,
		To:        from.Add(2 * time.Minute),
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.Source != SourceDB || result.Partial {
		t.Fatalf("unexpected source/partial: %s/%v", result.Source, result.Partial)
	}
	if len(result.Candles) != 2 {
		t.Fatalf("expected 2 deduped bars, got %d", len(result.Candles))
	}
	if !result.Candles[0].BucketTime.Equal(from) || !result.Candles[1].BucketTime.Equal(from.Add(time.Minute)) {
		t.Fatalf("bars not sorted ascending: %+v", result.Candles)
	}
	close0, _ := result.Candles[0].CloseFloat()
	if close0 != 101 {
		t.Fatalf("expected last duplicate close 101, got %v", close0)
	}
	if result.DataAsOf == nil || !result.DataAsOf.Equal(from.Add(time.Minute)) {
		t.Fatalf("DataAsOf = %v, want %s", result.DataAsOf, from.Add(time.Minute))
	}
	if len(reader.prevCalls) != 0 {
		t.Fatalf("PreviousTime called for non-empty result")
	}
}

func TestDBProviderEmptyReturnsPrevious(t *testing.T) {
	from := time.Date(2024, 1, 10, 0, 0, 0, 0, time.UTC)
	prev := time.Date(2024, 1, 9, 9, 15, 0, 0, time.UTC)
	reader := &fakeReader{bars: []candles.Candle{}, prev: prev}
	p := NewDBProvider(reader, nil)

	result, err := p.Fetch(context.Background(), Request{
		StockID:   7,
		Symbol:    "TCS",
		Timeframe: candles.Timeframe1m,
		From:      from,
		To:        from.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.PreviousBucketTime == nil || !result.PreviousBucketTime.Equal(prev) {
		t.Fatalf("PreviousBucketTime = %v, want %s", result.PreviousBucketTime, prev)
	}
	if result.DataAsOf == nil || !result.DataAsOf.Equal(prev) {
		t.Fatalf("DataAsOf = %v, want previous %s", result.DataAsOf, prev)
	}
}

func TestDBProviderPreviousNotFound(t *testing.T) {
	reader := &fakeReader{bars: []candles.Candle{}, prevErr: candles.ErrNotFound}
	p := NewDBProvider(reader, nil)
	result, err := p.Fetch(context.Background(), Request{StockID: 7, Timeframe: candles.Timeframe1m, From: time.Now().UTC(), To: time.Now().UTC()})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.PreviousBucketTime != nil || result.DataAsOf != nil {
		t.Fatalf("expected no previous/data_as_of, got %v/%v", result.PreviousBucketTime, result.DataAsOf)
	}
}

func TestVendorProviderMapsStockIDAndNormalizes(t *testing.T) {
	from := time.Date(2024, 1, 2, 3, 45, 0, 0, time.UTC)
	client := &fakeHistorical{fetch: func(context.Context, string, candles.Timeframe, time.Time, time.Time, historical.Priority) ([]candles.Candle, error) {
		return []candles.Candle{
			testBar(t, 0, from.Add(time.Minute), 102),
			testBar(t, 0, from, 100),
			testBar(t, 0, from, 101),
		}, nil
	}}
	p := NewVendorProvider(client, VendorConfig{Priority: historical.P1UI})

	result, err := p.Fetch(context.Background(), Request{
		StockID:       7,
		Symbol:        "TCS",
		InstrumentKey: "NSE_EQ|INE467B01029",
		Timeframe:     candles.Timeframe1m,
		From:          from,
		To:            from.Add(2 * time.Minute),
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.Source != SourceUpstox || result.Partial {
		t.Fatalf("unexpected source/partial: %s/%v", result.Source, result.Partial)
	}
	if len(result.Candles) != 2 {
		t.Fatalf("expected 2 deduped bars, got %d", len(result.Candles))
	}
	for _, bar := range result.Candles {
		if bar.StockID != 7 {
			t.Fatalf("StockID = %d, want 7", bar.StockID)
		}
	}
	close0, _ := result.Candles[0].CloseFloat()
	if close0 != 101 {
		t.Fatalf("expected last duplicate close 101, got %v", close0)
	}
	if result.DataAsOf == nil || !result.DataAsOf.Equal(from.Add(time.Minute)) {
		t.Fatalf("DataAsOf = %v, want %s", result.DataAsOf, from.Add(time.Minute))
	}
	if len(client.calls) != 1 || client.calls[0].priority != historical.P1UI {
		t.Fatalf("unexpected vendor calls: %+v", client.calls)
	}
}

func TestVendorProviderEmptyReturnsPrevious(t *testing.T) {
	from := time.Date(2024, 1, 10, 0, 0, 0, 0, time.UTC)
	prev := time.Date(2024, 1, 9, 9, 15, 0, 0, time.UTC)
	client := &fakeHistorical{}
	client.fetch = func(_ context.Context, _ string, _ candles.Timeframe, reqFrom, reqTo time.Time, _ historical.Priority) ([]candles.Candle, error) {
		if reqFrom.Equal(from) {
			return []candles.Candle{}, nil
		}
		return []candles.Candle{testBar(t, 0, prev, 100)}, nil
	}
	p := NewVendorProvider(client, VendorConfig{PreviousLookback: 7 * 24 * time.Hour})

	result, err := p.Fetch(context.Background(), Request{
		StockID:       7,
		Symbol:        "TCS",
		InstrumentKey: "NSE_EQ|INE467B01029",
		Timeframe:     candles.Timeframe1m,
		From:          from,
		To:            from.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if result.PreviousBucketTime == nil || !result.PreviousBucketTime.Equal(prev) {
		t.Fatalf("PreviousBucketTime = %v, want %s", result.PreviousBucketTime, prev)
	}
	if len(client.calls) != 2 {
		t.Fatalf("expected main + lookback calls, got %d", len(client.calls))
	}
}

func TestVendorProviderServes1sReadThrough(t *testing.T) {
	from := time.Date(2024, 1, 2, 3, 45, 0, 0, time.UTC)
	client := &fakeHistorical{fetch: func(context.Context, string, candles.Timeframe, time.Time, time.Time, historical.Priority) ([]candles.Candle, error) {
		return []candles.Candle{testBar(t, 0, from, 100)}, nil
	}}
	p := NewVendorProvider(client, VendorConfig{})
	result, err := p.Fetch(context.Background(), Request{
		StockID:       7,
		InstrumentKey: "NSE_EQ|INE467B01029",
		Timeframe:     candles.Timeframe1s,
		From:          from,
		To:            from.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(result.Candles) != 1 || result.Candles[0].StockID != 7 {
		t.Fatalf("unexpected 1s result: %+v", result)
	}
}

type fakeCircuit struct {
	allow     bool
	successes int
	failures  int
}

func (f *fakeCircuit) CircuitAllow() bool { return f.allow }
func (f *fakeCircuit) CircuitRecordSuccess() {
	f.successes++
}
func (f *fakeCircuit) CircuitRecordFailure(error) { f.failures++ }

func TestVendorProviderRespectsCircuit(t *testing.T) {
	from := time.Date(2024, 1, 2, 3, 45, 0, 0, time.UTC)
	calls := 0
	client := &fakeHistorical{fetch: func(context.Context, string, candles.Timeframe, time.Time, time.Time, historical.Priority) ([]candles.Candle, error) {
		calls++
		return []candles.Candle{testBar(t, 0, from, 100)}, nil
	}}

	open := &fakeCircuit{allow: false}
	p := NewVendorProvider(client, VendorConfig{Circuit: open})
	_, err := p.Fetch(context.Background(), Request{
		StockID: 7, InstrumentKey: "NSE_EQ|INE467B01029",
		Timeframe: candles.Timeframe1m, From: from, To: from.Add(time.Hour),
	})
	if !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("expected ErrCircuitOpen, got %v", err)
	}
	if calls != 0 {
		t.Fatalf("vendor called while circuit open")
	}

	closed := &fakeCircuit{allow: true}
	p = NewVendorProvider(client, VendorConfig{Circuit: closed})
	if _, err := p.Fetch(context.Background(), Request{
		StockID: 7, InstrumentKey: "NSE_EQ|INE467B01029",
		Timeframe: candles.Timeframe1m, From: from, To: from.Add(time.Hour),
	}); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if closed.successes != 1 || closed.failures != 0 {
		t.Fatalf("circuit successes=%d failures=%d", closed.successes, closed.failures)
	}
}

func TestDefaultPreviousLookback(t *testing.T) {
	cases := map[candles.Timeframe]time.Duration{
		candles.Timeframe1s:  24 * time.Hour,
		candles.Timeframe1m:  7 * 24 * time.Hour,
		candles.Timeframe1d:  7 * 24 * time.Hour,
		candles.Timeframe15d: 30 * 24 * time.Hour,
		candles.Timeframe1y:  730 * 24 * time.Hour,
	}
	for tf, want := range cases {
		if got := defaultPreviousLookback(tf); got != want {
			t.Errorf("defaultPreviousLookback(%s) = %s, want %s", tf, got, want)
		}
	}
}
