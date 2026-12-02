package provider

import (
	"context"
	"log/slog"
	"time"

	"github.com/strategy-street/api/internal/requestid"
	"github.com/strategy-street/api/internal/store/candles"
)

// CandleReader is the read subset used by DBProvider. It is implemented by
// *candles.Store and *candles.MemoryStore.
type CandleReader interface {
	Range(ctx context.Context, stockID int, tf candles.Timeframe, from, to time.Time) ([]candles.Candle, error)
	PreviousTime(ctx context.Context, stockID int, tf candles.Timeframe, before time.Time) (time.Time, error)
}

// DBProvider serves candles from TimescaleDB.
type DBProvider struct {
	store  CandleReader
	logger *slog.Logger
}

var _ Provider = (*DBProvider)(nil)

// NewDBProvider constructs a DB-backed provider.
func NewDBProvider(store CandleReader, logger *slog.Logger) *DBProvider {
	if logger == nil {
		logger = slog.Default()
	}
	return &DBProvider{store: store, logger: logger}
}

// Fetch reads the requested range and, when it is empty, the previous bucket.
func (p *DBProvider) Fetch(ctx context.Context, req Request) (Result, error) {
	if p == nil || p.store == nil {
		return Result{}, ErrSourceNotConfigured
	}

	bars, err := p.store.Range(ctx, req.StockID, req.Timeframe, req.From, req.To)
	if err != nil {
		return Result{}, err
	}
	bars = normalizeBars(bars)

	result := Result{
		Candles:   bars,
		Source:    SourceDB,
		DataAsOf:  latestBarTime(bars),
		Persisted: true,
	}
	if len(bars) != 0 {
		return result, nil
	}

	prev, err := p.store.PreviousTime(ctx, req.StockID, req.Timeframe, req.From)
	if err == nil {
		prev = prev.UTC()
		result.PreviousBucketTime = &prev
		result.DataAsOf = &prev
		return result, nil
	}
	if !isNotFound(err) {
		p.logger.WarnContext(ctx, "failed to find previous candle time",
			slog.String("request_id", requestid.Get(ctx)),
			slog.String("symbol", req.Symbol),
			slog.String("timeframe", string(req.Timeframe)),
			slog.String("error", err.Error()),
		)
	}
	return result, nil
}
