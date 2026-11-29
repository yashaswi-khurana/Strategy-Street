package agg

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/strategy-street/api/internal/store/candles"
)

type jsonTick struct {
	StockID int32   `json:"stock_id"`
	TS      string  `json:"ts"`
	LTP     float64 `json:"ltp"`
	Volume  int64   `json:"volume"`
	OI      float64 `json:"oi"`
}

type jsonBar struct {
	StockID    int32   `json:"stock_id"`
	TF         string  `json:"tf"`
	BucketTime string  `json:"bucket_time"`
	Open       float64 `json:"open"`
	High       float64 `json:"high"`
	Low        float64 `json:"low"`
	Close      float64 `json:"close"`
	Volume     int64   `json:"volume"`
	OI         int64   `json:"oi"`
}

// ReplayJSONL reads newline-delimited JSON ticks from r, feeds them through a,
// force-closes any open bars at endTime (if non-zero), and returns all closed bars in deterministic order.
func ReplayJSONL(r io.Reader, a *BarAggregator, endTime time.Time) ([]BarClosed, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	var out []BarClosed
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var jt jsonTick
		if err := json.Unmarshal(line, &jt); err != nil {
			return nil, fmt.Errorf("replay line %d: %w", lineNum, err)
		}
		ts, err := time.Parse(time.RFC3339Nano, jt.TS)
		if err != nil {
			return nil, fmt.Errorf("replay line %d ts: %w", lineNum, err)
		}
		closed := a.OnTick(Tick{
			StockID: jt.StockID,
			TS:      ts,
			LTP:     jt.LTP,
			Volume:  jt.Volume,
			OI:      jt.OI,
		})
		out = append(out, closed...)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("replay scan: %w", err)
	}

	if !endTime.IsZero() {
		out = append(out, a.ForceCloseAll(endTime)...)
	}
	return out, nil
}

// EncodeBarsJSONL serializes closed bars as deterministic newline-delimited JSON.
func EncodeBarsJSONL(w io.Writer, bars []BarClosed) error {
	for _, b := range bars {
		o, err := candles.NumericToFloat64(b.Candle.Open)
		if err != nil {
			return err
		}
		h, err := candles.NumericToFloat64(b.Candle.High)
		if err != nil {
			return err
		}
		l, err := candles.NumericToFloat64(b.Candle.Low)
		if err != nil {
			return err
		}
		c, err := candles.NumericToFloat64(b.Candle.Close)
		if err != nil {
			return err
		}
		jb := jsonBar{
			StockID:    b.StockID,
			TF:         string(b.TF),
			BucketTime: b.Candle.BucketTime.UTC().Format(time.RFC3339Nano),
			Open:       o,
			High:       h,
			Low:        l,
			Close:      c,
			Volume:     b.Candle.Volume,
			OI:         b.Candle.OI,
		}
		raw, err := json.Marshal(jb)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "%s\n", raw); err != nil {
			return err
		}
	}
	return nil
}
