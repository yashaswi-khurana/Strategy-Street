// Package provider implements source-aware candle reads.
//
// The DB provider serves TimescaleDB data, the vendor provider serves the
// Upstox historical REST API, and the router combines them for source=auto.
// Providers are read-only: they never write candles or trigger backfills.
package provider

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/strategy-street/api/internal/store/candles"
)

// Source identifies where a candle response came from.
type Source string

const (
	// SourceDB serves candles only from TimescaleDB.
	SourceDB Source = "db"
	// SourceUpstox serves candles only from the Upstox historical API.
	SourceUpstox Source = "upstox"
	// SourceAuto serves DB data inside the hot tail and vendor data outside it.
	SourceAuto Source = "auto"
	// SourceYFinance serves candles only from the yfinance service.
	SourceYFinance Source = "yfinance"
	// SourceSmart serves yfinance history with DB/Upstox fallback.
	SourceSmart Source = "smart"
)

var (
	// ErrInvalidSource indicates an unknown source query parameter.
	ErrInvalidSource = errors.New("invalid candle source")
	// ErrSourceNotConfigured indicates the requested source has no backing client.
	ErrSourceNotConfigured = errors.New("candle source not configured")
	// ErrCircuitOpen indicates the shared vendor circuit breaker is open.
	ErrCircuitOpen = errors.New("candle vendor circuit open")
	// ErrUnsupportedBySource indicates the source cannot serve this tf/range.
	ErrUnsupportedBySource = errors.New("candle source cannot serve this request")
)

// CircuitBreaker is implemented by the backfill scheduler so the read-through
// provider and background worker share one vendor protection state.
type CircuitBreaker interface {
	CircuitAllow() bool
	CircuitRecordSuccess()
	CircuitRecordFailure(err error)
}

// ParseSource validates a source query parameter. An empty value means db.
func ParseSource(raw string) (Source, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(SourceDB):
		return SourceDB, nil
	case string(SourceUpstox):
		return SourceUpstox, nil
	case string(SourceAuto):
		return SourceAuto, nil
	case string(SourceYFinance):
		return SourceYFinance, nil
	case string(SourceSmart):
		return SourceSmart, nil
	default:
		return "", fmt.Errorf("%w: %q (expected db, upstox, auto, yfinance, or smart)", ErrInvalidSource, raw)
	}
}

// Request is a source-independent candle query.
type Request struct {
	StockID       int
	Symbol        string
	InstrumentKey string
	Exchange      string
	Timeframe     candles.Timeframe
	From          time.Time
	To            time.Time
	// Persist requests the synchronous write-back path (backtests). Chart
	// scrolls leave it false and use the bounded async queue.
	Persist bool
	// Adjust asks the router to apply corporate-action adjustment factors.
	Adjust bool
}

// Result is the normalized output of any provider.
type Result struct {
	Candles            []candles.Candle
	PreviousBucketTime *time.Time
	Source             Source
	DataAsOf           *time.Time
	// Partial is true when the response is degraded: auto fell back from a
	// preferred source, or a vendor gap-hint lookup failed.
	Partial bool
	// Persisted is true when the response data is already stored (db), was
	// written synchronously, or was accepted by the async write-back queue.
	Persisted bool
	// Degraded is true when auto fell back from the vendor (e.g. circuit open)
	// and served DB data instead.
	Degraded bool
}

// Provider serves candles for one source family.
type Provider interface {
	Fetch(ctx context.Context, req Request) (Result, error)
}

// CoverageChecker reports cheap DB coverage for auto routing.
type CoverageChecker interface {
	Coverage(ctx context.Context, stockID int, tf candles.Timeframe, from, to time.Time) (candles.Coverage, error)
}

// normalizeBars sorts ascending and deduplicates by bucket_time, keeping the
// last bar seen for each timestamp.
func normalizeBars(bars []candles.Candle) []candles.Candle {
	if len(bars) == 0 {
		return []candles.Candle{}
	}

	sorted := append([]candles.Candle(nil), bars...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].BucketTime.Before(sorted[j].BucketTime)
	})

	out := make([]candles.Candle, 0, len(sorted))
	for _, bar := range sorted {
		if len(out) > 0 && out[len(out)-1].BucketTime.Equal(bar.BucketTime) {
			out[len(out)-1] = bar
			continue
		}
		out = append(out, bar)
	}
	return out
}

func latestBarTime(bars []candles.Candle) *time.Time {
	if len(bars) == 0 {
		return nil
	}
	t := bars[len(bars)-1].BucketTime.UTC()
	return &t
}

func latestPointer(values ...*time.Time) *time.Time {
	var latest *time.Time
	for _, value := range values {
		if value == nil {
			continue
		}
		if latest == nil || value.After(*latest) {
			t := value.UTC()
			latest = &t
		}
	}
	return latest
}

func setStockID(bars []candles.Candle, stockID int) {
	for i := range bars {
		bars[i].StockID = stockID
	}
}

func isNotFound(err error) bool {
	return errors.Is(err, candles.ErrNotFound)
}
