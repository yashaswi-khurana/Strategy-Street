package provider

import (
	"context"

	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/store/corporate"
)

// FactorSource supplies corporate-action factors for a stock.
type FactorSource interface {
	GetFactors(ctx context.Context, stockID int) ([]corporate.AdjustmentFactor, error)
}

// CorporateAdjuster applies the same adjustment semantics as the
// adjusted_candles() SQL function to provider results.
type CorporateAdjuster struct {
	factors FactorSource
}

// NewCorporateAdjuster constructs an adjuster backed by the corporate store.
func NewCorporateAdjuster(factors FactorSource) *CorporateAdjuster {
	return &CorporateAdjuster{factors: factors}
}

// Adjust multiplies OHLC by the cumulative factor for each bar's trading date.
func (a *CorporateAdjuster) Adjust(
	ctx context.Context,
	stockID int,
	_ candles.Timeframe,
	bars []candles.Candle,
) ([]candles.Candle, error) {
	if a == nil || a.factors == nil || len(bars) == 0 {
		return bars, nil
	}
	factors, err := a.factors.GetFactors(ctx, stockID)
	if err != nil {
		return nil, err
	}
	return AdjustBars(bars, factors)
}
