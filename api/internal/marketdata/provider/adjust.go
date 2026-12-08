package provider

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/shopspring/decimal"

	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/store/corporate"
)

// AdjustBars mirrors the adjusted_candles() SQL function in
// db/migrations/0006_corporate_actions.up.sql:
//
//	for each bar, pick the first adjustment_factors.ex_date strictly after the
//	bar's IST trading date, multiply OHLC by that cumulative factor, round to
//	4 decimals, keep volume unchanged, and mark is_adjusted=true.
//
// Factors are grouped by stock_id and binary-searched by ex_date. A factor with
// StockID 0 is treated as a stock-agnostic fixture so callers can pass a single
// factor list for one series without populating StockID.
func AdjustBars(bars []candles.Candle, factors []corporate.AdjustmentFactor) ([]candles.Candle, error) {
	if len(bars) == 0 {
		return []candles.Candle{}, nil
	}

	byStock := make(map[int][]corporate.AdjustmentFactor)
	for _, factor := range factors {
		byStock[factor.StockID] = append(byStock[factor.StockID], factor)
	}
	for stockID, list := range byStock {
		sort.SliceStable(list, func(i, j int) bool {
			return dateOnlyUTC(list[i].ExDate).Before(dateOnlyUTC(list[j].ExDate))
		})
		byStock[stockID] = list
	}

	out := make([]candles.Candle, len(bars))
	for i, bar := range bars {
		out[i] = bar
		if bar.IsAdjusted {
			continue // already adjusted (e.g. yfinance); never double-apply factors
		}
		barDate := dateOnlyUTC(bar.BucketTime.In(candles.LocationIST))

		list := byStock[bar.StockID]
		if len(list) == 0 {
			list = byStock[0]
		}

		factor := decimal.NewFromInt(1)
		if len(list) > 0 {
			idx := sort.Search(len(list), func(j int) bool {
				return dateOnlyUTC(list[j].ExDate).After(barDate)
			})
			if idx < len(list) {
				var err error
				factor, err = factorToDecimal(list[idx].Factor)
				if err != nil {
					return nil, fmt.Errorf("adjust bar %d factor: %w", i, err)
				}
			}
		}

		open, err := numericToDecimal(bar.Open)
		if err != nil {
			return nil, fmt.Errorf("adjust bar %d open: %w", i, err)
		}
		high, err := numericToDecimal(bar.High)
		if err != nil {
			return nil, fmt.Errorf("adjust bar %d high: %w", i, err)
		}
		low, err := numericToDecimal(bar.Low)
		if err != nil {
			return nil, fmt.Errorf("adjust bar %d low: %w", i, err)
		}
		closePrice, err := numericToDecimal(bar.Close)
		if err != nil {
			return nil, fmt.Errorf("adjust bar %d close: %w", i, err)
		}

		if out[i].Open, err = decimalToNumeric(open.Mul(factor).Round(4)); err != nil {
			return nil, fmt.Errorf("adjust bar %d open result: %w", i, err)
		}
		if out[i].High, err = decimalToNumeric(high.Mul(factor).Round(4)); err != nil {
			return nil, fmt.Errorf("adjust bar %d high result: %w", i, err)
		}
		if out[i].Low, err = decimalToNumeric(low.Mul(factor).Round(4)); err != nil {
			return nil, fmt.Errorf("adjust bar %d low result: %w", i, err)
		}
		if out[i].Close, err = decimalToNumeric(closePrice.Mul(factor).Round(4)); err != nil {
			return nil, fmt.Errorf("adjust bar %d close result: %w", i, err)
		}
		out[i].IsAdjusted = true
	}

	return out, nil
}

// factorToDecimal converts the stored NUMERIC(18,10) factor (represented as
// float64 by the corporate store) into an exact 10-decimal value.
func factorToDecimal(factor float64) (decimal.Decimal, error) {
	if math.IsNaN(factor) || math.IsInf(factor, 0) {
		return decimal.Zero, fmt.Errorf("non-finite adjustment factor %v", factor)
	}
	d, err := decimal.NewFromString(strconv.FormatFloat(factor, 'f', 10, 64))
	if err != nil {
		return decimal.Zero, fmt.Errorf("parse adjustment factor %v: %w", factor, err)
	}
	return d, nil
}

func dateOnlyUTC(t time.Time) time.Time {
	year, month, day := t.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}
