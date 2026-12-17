package historical

import (
	"fmt"
	"time"

	"github.com/strategy-street/api/internal/store/candles"
)

type timeframeSpec struct {
	unit        string
	interval    string
	maxSpanDays int
}

var timeframeSpecs = map[candles.Timeframe]timeframeSpec{
	candles.Timeframe1s:  {unit: "seconds", interval: "1", maxSpanDays: 1},
	candles.Timeframe1m:  {unit: "minutes", interval: "1", maxSpanDays: 30},
	candles.Timeframe3m:  {unit: "minutes", interval: "3", maxSpanDays: 30},
	candles.Timeframe5m:  {unit: "minutes", interval: "5", maxSpanDays: 30},
	candles.Timeframe10m: {unit: "minutes", interval: "10", maxSpanDays: 30},
	candles.Timeframe15m: {unit: "minutes", interval: "15", maxSpanDays: 30},
	candles.Timeframe30m: {unit: "minutes", interval: "30", maxSpanDays: 30},
	candles.Timeframe1h:  {unit: "hours", interval: "1", maxSpanDays: 90},
	candles.Timeframe3h:  {unit: "hours", interval: "3", maxSpanDays: 90},
	candles.Timeframe1d:  {unit: "days", interval: "1", maxSpanDays: 365},
	candles.Timeframe15d: {unit: "days", interval: "15", maxSpanDays: 365},
	candles.Timeframe1mo: {unit: "months", interval: "1", maxSpanDays: 5 * 365},
	candles.Timeframe6mo: {unit: "months", interval: "6", maxSpanDays: 10 * 365},
	candles.Timeframe1y:  {unit: "months", interval: "12", maxSpanDays: 10 * 365},
}

func mapTimeframe(tf candles.Timeframe) (timeframeSpec, error) {
	spec, ok := timeframeSpecs[tf]
	if !ok {
		return timeframeSpec{}, fmt.Errorf("%w: unsupported timeframe %q", ErrInvalidRequest, tf)
	}
	return spec, nil
}

type fetchWindow struct {
	fromDate string // YYYY-MM-DD in IST
	toDate   string // YYYY-MM-DD in IST
	intraday bool
}

func istDateOnly(t time.Time) time.Time {
	ist := t.In(candles.LocationIST)
	return time.Date(ist.Year(), ist.Month(), ist.Day(), 0, 0, 0, 0, candles.LocationIST)
}

// splitWindows partitions [from, to] into Upstox-compliant IST date windows.
// For 1m requests covering only today in IST, it routes to the intraday endpoint.
func splitWindows(tf candles.Timeframe, from, to, now time.Time) ([]fetchWindow, error) {
	spec, err := mapTimeframe(tf)
	if err != nil {
		return nil, err
	}
	if from.IsZero() || to.IsZero() || to.Before(from) {
		return nil, fmt.Errorf("%w: invalid time range [%s, %s]", ErrInvalidRequest, from, to)
	}

	startDay := istDateOnly(from)
	endDay := istDateOnly(to)
	today := istDateOnly(now)

	var windows []fetchWindow
	for cur := startDay; !cur.After(endDay); {
		chunkEnd := cur.AddDate(0, 0, spec.maxSpanDays-1)
		if chunkEnd.After(endDay) {
			chunkEnd = endDay
		}

		// If a 1m chunk spans past days and ends on today, split today into its own intraday window.
		if tf == candles.Timeframe1m && chunkEnd.Equal(today) && cur.Before(today) {
			yesterday := today.AddDate(0, 0, -1)
			windows = append(windows, fetchWindow{
				fromDate: cur.Format("2006-01-02"),
				toDate:   yesterday.Format("2006-01-02"),
				intraday: false,
			})
			windows = append(windows, fetchWindow{
				fromDate: today.Format("2006-01-02"),
				toDate:   today.Format("2006-01-02"),
				intraday: true,
			})
			cur = chunkEnd.AddDate(0, 0, 1)
			continue
		}

		isIntraday := tf == candles.Timeframe1m && cur.Equal(today) && chunkEnd.Equal(today)
		windows = append(windows, fetchWindow{
			fromDate: cur.Format("2006-01-02"),
			toDate:   chunkEnd.Format("2006-01-02"),
			intraday: isIntraday,
		})
		cur = chunkEnd.AddDate(0, 0, 1)
	}

	return windows, nil
}
