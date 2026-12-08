package provider

import (
	"testing"
	"time"

	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/store/corporate"
)

func adjustTestDate(year int, month time.Month, day int) time.Time {
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

func TestAdjustBarsBinarySearchAndStockAgnosticFactors(t *testing.T) {
	bars := []candles.Candle{
		rollupTestBar(t, 7, time.Date(2024, time.June, 13, 3, 45, 0, 0, time.UTC), 100, 101, 99, 100, 1000, 5),
		rollupTestBar(t, 7, time.Date(2024, time.June, 14, 3, 45, 0, 0, time.UTC), 200, 201, 199, 200, 1000, 6),
		rollupTestBar(t, 7, time.Date(2024, time.June, 17, 3, 45, 0, 0, time.UTC), 300, 301, 299, 300, 1000, 7),
	}
	// Deliberately unsorted, and StockID=0 to exercise the stock-agnostic path.
	factors := []corporate.AdjustmentFactor{
		{ExDate: adjustTestDate(2024, time.June, 17), Factor: 0.5},
		{ExDate: adjustTestDate(2024, time.June, 14), Factor: 0.2},
	}

	got, err := AdjustBars(bars, factors)
	if err != nil {
		t.Fatalf("AdjustBars: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 bars, got %d", len(got))
	}

	// 2024-06-13: first factor strictly after is 2024-06-14 -> 0.2.
	assertNumericValue(t, got[0].Open, "20")
	assertNumericValue(t, got[0].High, "20.2")
	assertNumericValue(t, got[0].Low, "19.8")
	assertNumericValue(t, got[0].Close, "20")
	// 2024-06-14: first factor strictly after is 2024-06-17 -> 0.5.
	assertNumericValue(t, got[1].Open, "100")
	assertNumericValue(t, got[1].Close, "100")
	// 2024-06-17: no factor strictly after -> 1.0.
	assertNumericValue(t, got[2].Open, "300")
	assertNumericValue(t, got[2].Close, "300")

	for i := range got {
		if !got[i].IsAdjusted {
			t.Fatalf("bar %d: IsAdjusted=false, want true", i)
		}
		if got[i].Volume != 1000 || got[i].OI != bars[i].OI {
			t.Fatalf("bar %d: volume/oi changed: %d/%d", i, got[i].Volume, got[i].OI)
		}
	}
}

func TestAdjustBarsFiltersByStock(t *testing.T) {
	bars := []candles.Candle{
		rollupTestBar(t, 7, time.Date(2024, time.June, 13, 3, 45, 0, 0, time.UTC), 100, 101, 99, 100, 10, 0),
	}
	factors := []corporate.AdjustmentFactor{
		{StockID: 8, ExDate: adjustTestDate(2024, time.June, 14), Factor: 0.5},
	}
	got, err := AdjustBars(bars, factors)
	if err != nil {
		t.Fatalf("AdjustBars: %v", err)
	}
	assertNumericValue(t, got[0].Open, "100")
	if !got[0].IsAdjusted {
		t.Fatal("IsAdjusted=false, want true")
	}
}

func TestAdjustBarsRoundsToFourDecimals(t *testing.T) {
	bars := []candles.Candle{
		rollupTestBar(t, 7, time.Date(2024, time.June, 13, 3, 45, 0, 0, time.UTC), 100, 101, 99, 100, 10, 0),
	}
	factors := []corporate.AdjustmentFactor{
		{StockID: 7, ExDate: adjustTestDate(2024, time.June, 14), Factor: 0.3333333333},
	}
	got, err := AdjustBars(bars, factors)
	if err != nil {
		t.Fatalf("AdjustBars: %v", err)
	}
	assertNumericValue(t, got[0].Open, "33.3333")
	assertNumericValue(t, got[0].High, "33.6667")
	assertNumericValue(t, got[0].Low, "33")
	assertNumericValue(t, got[0].Close, "33.3333")
}

func TestAdjustBarsSkipsAlreadyAdjusted(t *testing.T) {
	bar := rollupTestBar(t, 7, time.Date(2024, time.June, 13, 3, 45, 0, 0, time.UTC), 100, 101, 99, 100, 1000, 5)
	bar.IsAdjusted = true
	factors := []corporate.AdjustmentFactor{
		{ExDate: adjustTestDate(2024, time.June, 14), Factor: 0.5},
	}

	got, err := AdjustBars([]candles.Candle{bar}, factors)
	if err != nil {
		t.Fatalf("AdjustBars: %v", err)
	}
	assertNumericValue(t, got[0].Open, "100")
	assertNumericValue(t, got[0].Close, "100")
	if !got[0].IsAdjusted {
		t.Fatalf("IsAdjusted should remain true")
	}
}

func TestAdjustBarsEmpty(t *testing.T) {
	got, err := AdjustBars(nil, nil)
	if err != nil {
		t.Fatalf("AdjustBars: %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v", got)
	}
}
