package provider

import (
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/shopspring/decimal"

	"github.com/strategy-street/api/internal/store/candles"
)

// Rollup1m aggregates raw 1-minute bars into one of the 1m-derived candle
// timeframes. It mirrors the TimescaleDB continuous aggregate definitions in
// db/migrations/0005_is_filled.up.sql exactly:
//
//	open       = first(open, bucket_time)
//	high       = max(high)
//	low        = min(low)
//	close      = last(close, bucket_time)
//	volume     = sum(volume)
//	oi         = last(oi, bucket_time)
//	is_adjusted = bool_and(is_adjusted)
//	is_filled   = bool_and(is_filled)
//	bucket_time = time_bucket(tf, bucket_time, 2015-01-01 09:15 IST)
//
// The CAGG columns are NUMERIC(12,4); all price arithmetic here stays in
// decimal/pgtype.Numeric and never passes through float64.
func Rollup1m(bars []candles.Candle, tf candles.Timeframe) ([]candles.Candle, error) {
	switch tf {
	case candles.Timeframe3m, candles.Timeframe5m, candles.Timeframe10m, candles.Timeframe15m,
		candles.Timeframe30m, candles.Timeframe1h, candles.Timeframe3h,
		candles.Timeframe1d:
	default:
		return nil, fmt.Errorf("%w: Rollup1m does not support %s", candles.ErrUnsupportedTimeframe, tf)
	}

	if len(bars) == 0 {
		return []candles.Candle{}, nil
	}

	sorted := append([]candles.Candle(nil), bars...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].StockID != sorted[j].StockID {
			return sorted[i].StockID < sorted[j].StockID
		}
		return sorted[i].BucketTime.Before(sorted[j].BucketTime)
	})

	type groupKey struct {
		stockID int
		bucket  time.Time
	}

	var (
		out     []candles.Candle
		current *candles.Candle
		key     groupKey
		high    decimal.Decimal
		low     decimal.Decimal
	)

	for _, bar := range sorted {
		bucket := tf.Align(bar.BucketTime).UTC()
		nextKey := groupKey{stockID: bar.StockID, bucket: bucket}

		barHigh, err := numericToDecimal(bar.High)
		if err != nil {
			return nil, fmt.Errorf("rollup %s high: %w", tf, err)
		}
		barLow, err := numericToDecimal(bar.Low)
		if err != nil {
			return nil, fmt.Errorf("rollup %s low: %w", tf, err)
		}

		if current == nil || nextKey != key {
			if current != nil {
				out = append(out, *current)
			}
			current = &candles.Candle{
				StockID:    bar.StockID,
				BucketTime: bucket,
				Open:       bar.Open,
				High:       bar.High,
				Low:        bar.Low,
				Close:      bar.Close,
				Volume:     bar.Volume,
				OI:         bar.OI,
				IsAdjusted: bar.IsAdjusted,
				IsFilled:   bar.IsFilled,
			}
			key = nextKey
			high = barHigh
			low = barLow
			continue
		}

		if barHigh.GreaterThan(high) {
			high = barHigh
			current.High = bar.High
		}
		if barLow.LessThan(low) {
			low = barLow
			current.Low = bar.Low
		}
		// sorted is ascending by bucket_time, so this is last(...) semantics.
		current.Close = bar.Close
		current.Volume += bar.Volume
		current.OI = bar.OI
		current.IsAdjusted = current.IsAdjusted && bar.IsAdjusted
		current.IsFilled = current.IsFilled && bar.IsFilled
	}

	if current != nil {
		out = append(out, *current)
	}
	return out, nil
}

// numericToDecimal converts a NUMERIC value into an exact decimal.
func numericToDecimal(n pgtype.Numeric) (decimal.Decimal, error) {
	if !n.Valid {
		return decimal.Zero, fmt.Errorf("%w: numeric value is NULL or invalid", candles.ErrInvalidNumeric)
	}
	value, err := n.Value()
	if err != nil {
		return decimal.Zero, fmt.Errorf("numeric value: %w", err)
	}
	text, ok := value.(string)
	if !ok {
		return decimal.Zero, fmt.Errorf("unexpected numeric value type %T", value)
	}
	d, err := decimal.NewFromString(text)
	if err != nil {
		return decimal.Zero, fmt.Errorf("parse numeric %q: %w", text, err)
	}
	return d, nil
}

// decimalToNumeric converts an exact decimal back into pgtype.Numeric.
func decimalToNumeric(d decimal.Decimal) (pgtype.Numeric, error) {
	n, err := candles.TextToNumeric(d.String())
	if err != nil {
		return pgtype.Numeric{}, fmt.Errorf("decimal %s to numeric: %w", d.String(), err)
	}
	return n, nil
}
