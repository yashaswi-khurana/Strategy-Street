package provider

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/shopspring/decimal"

	"github.com/strategy-street/api/internal/store/candles"
)

func rollupTestBar(t *testing.T, stockID int, at time.Time, open, high, low, closePrice float64, volume, oi int64) candles.Candle {
	t.Helper()
	bar, err := candles.NewCandleFromFloats(stockID, at, open, high, low, closePrice, volume, oi)
	if err != nil {
		t.Fatalf("NewCandleFromFloats: %v", err)
	}
	return bar
}

func TestRollup1mRejectsUnsupportedTimeframes(t *testing.T) {
	for _, tf := range []candles.Timeframe{
		candles.Timeframe1s, candles.Timeframe1m,
		candles.Timeframe15d, candles.Timeframe1mo,
		candles.Timeframe6mo, candles.Timeframe1y,
	} {
		if _, err := Rollup1m(nil, tf); !errors.Is(err, candles.ErrUnsupportedTimeframe) {
			t.Fatalf("Rollup1m(%s) error = %v, want ErrUnsupportedTimeframe", tf, err)
		}
	}
}

func TestRollup1mGroupsByStockAndAggregatesFlags(t *testing.T) {
	start := time.Date(2024, time.June, 3, 9, 15, 0, 0, candles.LocationIST).UTC()
	bars := []candles.Candle{
		rollupTestBar(t, 1, start, 100, 102, 99, 101, 10, 1),
		rollupTestBar(t, 1, start.Add(time.Minute), 101, 105, 100, 104, 20, 2),
		rollupTestBar(t, 1, start.Add(2*time.Minute), 104, 106, 98, 100, 30, 3),
		rollupTestBar(t, 2, start, 200, 202, 199, 201, 40, 4),
	}
	bars[0].IsAdjusted = true
	bars[0].IsFilled = true
	bars[1].IsAdjusted = true
	bars[1].IsFilled = false
	bars[2].IsAdjusted = false
	bars[2].IsFilled = true
	bars[3].IsAdjusted = true
	bars[3].IsFilled = true

	got, err := Rollup1m(bars, candles.Timeframe5m)
	if err != nil {
		t.Fatalf("Rollup1m: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 groups, got %d", len(got))
	}

	first := got[0]
	if first.StockID != 1 || !first.BucketTime.Equal(start) {
		t.Fatalf("unexpected first group: %+v", first)
	}
	assertNumericValue(t, first.Open, "100")
	assertNumericValue(t, first.High, "106")
	assertNumericValue(t, first.Low, "98")
	assertNumericValue(t, first.Close, "100")
	if first.Volume != 60 || first.OI != 3 {
		t.Fatalf("volume/oi = %d/%d, want 60/3", first.Volume, first.OI)
	}
	if first.IsAdjusted || first.IsFilled {
		t.Fatalf("bool_and flags = adjusted:%v filled:%v, want false/false", first.IsAdjusted, first.IsFilled)
	}

	second := got[1]
	if second.StockID != 2 || !second.IsAdjusted || !second.IsFilled || second.Volume != 40 {
		t.Fatalf("unexpected second group: %+v", second)
	}
}

func TestRollup1mEmpty(t *testing.T) {
	got, err := Rollup1m(nil, candles.Timeframe5m)
	if err != nil {
		t.Fatalf("Rollup1m: %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v", got)
	}
}

func assertNumericValue(t *testing.T, got pgtype.Numeric, want string) {
	t.Helper()
	gotD, err := numericToDecimal(got)
	if err != nil {
		t.Fatalf("numeric conversion: %v", err)
	}
	wantD, err := decimal.NewFromString(want)
	if err != nil {
		t.Fatalf("parse want: %v", err)
	}
	if !gotD.Equal(wantD) {
		t.Fatalf("numeric = %s, want %s", gotD, wantD)
	}
}
