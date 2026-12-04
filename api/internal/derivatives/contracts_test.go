package derivatives

import (
	"errors"
	"math"
	"testing"
	"time"
)

var fixture = []map[string]any{
	{
		"instrument_key":    "NSE_FO|NIFTY25JANFUT",
		"underlying_symbol": "NIFTY",
		"expiry":            "2025-01-30",
		"instrument_type":   "FUT",
		"lot_size":          float64(50),
		"tick_size":         "0.05",
	},
	{
		"instrument_key":    "NSE_FO|NIFTY25JAN20000CE",
		"underlying_symbol": "NIFTY",
		"expiry":            "2025-01-30",
		"instrument_type":   "CE",
		"strike_price":      "20000",
		"lot_size":          float64(50),
		"tick_size":         "0.05",
	},
	{
		"instrument_key":  "NSE_EQ|INE002A01018",
		"trading_symbol":  "RELIANCE",
		"instrument_type": "EQ",
		"lot_size":        float64(1),
	},
}

func master(t *testing.T) Master {
	t.Helper()
	contracts, err := ParseInstruments(fixture)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return Master{Contracts: contracts}
}

func TestParseIgnoresEquityAndResolvesFutures(t *testing.T) {
	m := master(t)
	expiry := time.Date(2025, 1, 30, 0, 0, 0, 0, time.UTC)
	contract, err := m.Resolve("nifty", expiry, nil, "")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if contract.Kind != KindFuture || contract.LotSize != 50 {
		t.Fatalf("unexpected contract: %+v", contract)
	}
	if contract.Segment() != "fno_futures_intraday" {
		t.Fatalf("unexpected segment: %s", contract.Segment())
	}
}

func TestResolveOptionsAndExpiries(t *testing.T) {
	m := master(t)
	expiry := time.Date(2025, 1, 30, 0, 0, 0, 0, time.UTC)
	strike := 20000.0
	contract, err := m.Resolve("NIFTY", expiry, &strike, "CE")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if contract.Kind != KindCall || contract.Strike == nil || *contract.Strike != strike {
		t.Fatalf("unexpected option: %+v", contract)
	}
	if got := m.Expiries("NIFTY"); len(got) != 1 || !got[0].Equal(expiry) {
		t.Fatalf("unexpected expiries: %v", got)
	}
}

func TestUnresolvedContract(t *testing.T) {
	m := master(t)
	expiry := time.Date(2025, 1, 30, 0, 0, 0, 0, time.UTC)
	strike := 21000.0
	_, err := m.Resolve("NIFTY", expiry, &strike, "CE")
	if !errors.Is(err, ErrInvalidContract) {
		t.Fatalf("expected ErrInvalidContract, got %v", err)
	}
}

func TestLotTickRounding(t *testing.T) {
	if got := RoundToLot(127, 50); got != 100 {
		t.Fatalf("RoundToLot = %d", got)
	}
	if got := RoundToLot(49, 50); got != 0 {
		t.Fatalf("RoundToLot = %d", got)
	}
	price, err := RoundToTick(100.07, 0.05)
	if err != nil || math.Abs(price-100.05) > 1e-9 {
		t.Fatalf("RoundToTick = %v, %v", price, err)
	}
}

func TestFuturesMarginAndEnforcement(t *testing.T) {
	m := master(t)
	expiry := time.Date(2025, 1, 30, 0, 0, 0, 0, time.UTC)
	contract, err := m.Resolve("NIFTY", expiry, nil, "")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	model := MarginModel{FuturesPct: 0.12, OptionsPct: 0.10}
	required, err := model.RequiredMargin(contract, 2, 20000, nil)
	if err != nil {
		t.Fatalf("margin: %v", err)
	}
	if math.Abs(required-240000) > 1e-6 {
		t.Fatalf("required margin = %f", required)
	}
	if _, err := model.Enforce(contract, 2, 20000, 100000, nil); !errors.Is(err, ErrInsufficientMargin) {
		t.Fatalf("expected ErrInsufficientMargin, got %v", err)
	}
}

func TestOptionsMarginUsesUnderlyingRisk(t *testing.T) {
	m := master(t)
	expiry := time.Date(2025, 1, 30, 0, 0, 0, 0, time.UTC)
	strike := 20000.0
	contract, err := m.Resolve("NIFTY", expiry, &strike, "CE")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	model := MarginModel{FuturesPct: 0.12, OptionsPct: 0.10}
	underlying := 20000.0
	required, err := model.RequiredMargin(contract, 1, 100, &underlying)
	if err != nil {
		t.Fatalf("margin: %v", err)
	}
	if math.Abs(required-100000) > 1e-6 {
		t.Fatalf("required margin = %f", required)
	}
}
