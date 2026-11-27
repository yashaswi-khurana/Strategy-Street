package historical

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/strategy-street/api/internal/store/candles"
)

type upstoxCandleResponse struct {
	Status string `json:"status"`
	Data   struct {
		Candles [][]json.RawMessage `json:"candles"`
	} `json:"data"`
}

func decodeCandles(body []byte) ([]candles.Candle, error) {
	var payload upstoxCandleResponse
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&payload); err != nil {
		return nil, fmt.Errorf("%w: decode response json: %v", ErrUpstream, err)
	}
	if payload.Status != "" && payload.Status != "success" {
		return nil, fmt.Errorf("%w: upstream status %q", ErrUpstream, payload.Status)
	}

	out := make([]candles.Candle, 0, len(payload.Data.Candles))
	for i, row := range payload.Data.Candles {
		if len(row) < 7 {
			return nil, fmt.Errorf("%w: candle row %d has %d fields, want >=7", ErrUpstream, i, len(row))
		}
		var tsStr string
		if err := json.Unmarshal(row[0], &tsStr); err != nil {
			return nil, fmt.Errorf("%w: candle row %d timestamp: %v", ErrUpstream, i, err)
		}
		ts, err := time.Parse(time.RFC3339Nano, tsStr)
		if err != nil {
			return nil, fmt.Errorf("%w: candle row %d invalid timestamp %q: %v", ErrUpstream, i, tsStr, err)
		}

		o, err := parseJSONFloat(row[1])
		if err != nil {
			return nil, fmt.Errorf("%w: candle row %d open: %v", ErrUpstream, i, err)
		}
		h, err := parseJSONFloat(row[2])
		if err != nil {
			return nil, fmt.Errorf("%w: candle row %d high: %v", ErrUpstream, i, err)
		}
		l, err := parseJSONFloat(row[3])
		if err != nil {
			return nil, fmt.Errorf("%w: candle row %d low: %v", ErrUpstream, i, err)
		}
		c, err := parseJSONFloat(row[4])
		if err != nil {
			return nil, fmt.Errorf("%w: candle row %d close: %v", ErrUpstream, i, err)
		}
		v, err := parseJSONInt64(row[5])
		if err != nil {
			return nil, fmt.Errorf("%w: candle row %d volume: %v", ErrUpstream, i, err)
		}
		oi, err := parseJSONInt64(row[6])
		if err != nil {
			return nil, fmt.Errorf("%w: candle row %d oi: %v", ErrUpstream, i, err)
		}

		bar, err := candles.NewCandleFromFloats(0, ts.UTC(), o, h, l, c, v, oi)
		if err != nil {
			return nil, fmt.Errorf("%w: candle row %d numeric conversion: %v", ErrUpstream, i, err)
		}
		out = append(out, bar)
	}
	return out, nil
}

func parseJSONFloat(raw json.RawMessage) (float64, error) {
	var num json.Number
	if err := json.Unmarshal(raw, &num); err != nil {
		return 0, err
	}
	f, err := num.Float64()
	if err != nil {
		return 0, err
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("non-finite float")
	}
	return f, nil
}

func parseJSONInt64(raw json.RawMessage) (int64, error) {
	var num json.Number
	if err := json.Unmarshal(raw, &num); err != nil {
		return 0, err
	}
	if i, err := num.Int64(); err == nil {
		return i, nil
	}
	f, err := strconv.ParseFloat(num.String(), 64)
	if err != nil {
		return 0, err
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f {
		return 0, fmt.Errorf("non-integer value %q", num.String())
	}
	return int64(f), nil
}

// normalizeCandles sorts bars oldest-first and deterministically deduplicates
// identical BucketTime values by keeping the last occurrence.
func normalizeCandles(bars []candles.Candle, metrics *Metrics) []candles.Candle {
	if len(bars) == 0 {
		return []candles.Candle{}
	}

	sort.SliceStable(bars, func(i, j int) bool {
		return bars[i].BucketTime.Before(bars[j].BucketTime)
	})

	out := make([]candles.Candle, 0, len(bars))
	var dupCount int64
	for _, bar := range bars {
		if len(out) > 0 && out[len(out)-1].BucketTime.Equal(bar.BucketTime) {
			out[len(out)-1] = bar
			dupCount++
			continue
		}
		out = append(out, bar)
	}

	if dupCount > 0 && metrics != nil {
		metrics.DuplicateBarsTotal.Add(dupCount)
	}
	return out
}
