package provider

import (
	"context"
	"log/slog"
	"time"

	"github.com/strategy-street/api/internal/marketdata/fetchflight"
	"github.com/strategy-street/api/internal/requestid"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/upstox/historical"
)

// HistoricalFetcher is the subset of historical.Client used by VendorProvider.
type HistoricalFetcher interface {
	Fetch(ctx context.Context, instrumentKey string, tf candles.Timeframe, from, to time.Time, p historical.Priority) ([]candles.Candle, error)
}

// VendorConfig configures the Upstox-backed provider.
type VendorConfig struct {
	// Priority is the historical scheduler priority (interactive requests use P1UI).
	Priority historical.Priority
	// PreviousLookback overrides the lookback used to find a previous bar when
	// the requested window is empty. Zero means derive it from the timeframe.
	PreviousLookback time.Duration
	// FetchGroup coalesces identical 1m vendor windows with the backfill scheduler.
	FetchGroup *fetchflight.Group
	// WriteBack persists vendor 1m results and refreshes CAGGs.
	WriteBack *WriteBack
	// Circuit is shared with the backfill scheduler.
	Circuit CircuitBreaker
	Logger  *slog.Logger
}

// VendorProvider serves candles from the Upstox historical API.
type VendorProvider struct {
	client HistoricalFetcher
	cfg    VendorConfig
	logger *slog.Logger
}

var _ Provider = (*VendorProvider)(nil)

// NewVendorProvider constructs a vendor-backed provider.
func NewVendorProvider(client HistoricalFetcher, cfg VendorConfig) *VendorProvider {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &VendorProvider{client: client, cfg: cfg, logger: logger}
}

// Fetch reads the requested window from the vendor and maps bars to StockID.
func (p *VendorProvider) Fetch(ctx context.Context, req Request) (Result, error) {
	if p == nil || p.client == nil {
		return Result{}, ErrSourceNotConfigured
	}
	if p.cfg.Circuit != nil && !p.cfg.Circuit.CircuitAllow() {
		return Result{}, ErrCircuitOpen
	}

	fetch := func() ([]candles.Candle, error) {
		return p.client.Fetch(ctx, req.InstrumentKey, req.Timeframe, req.From, req.To, p.cfg.Priority)
	}

	var (
		bars []candles.Candle
		err  error
	)
	if req.Timeframe == candles.Timeframe1m && p.cfg.FetchGroup != nil {
		bars, err = p.cfg.FetchGroup.Do(
			ctx,
			fetchflight.NewKey(req.StockID, req.Timeframe, req.From, req.To),
			fetch,
		)
	} else {
		bars, err = fetch()
	}
	if err != nil {
		if p.cfg.Circuit != nil {
			p.cfg.Circuit.CircuitRecordFailure(err)
		}
		return Result{}, err
	}
	if p.cfg.Circuit != nil {
		p.cfg.Circuit.CircuitRecordSuccess()
	}
	setStockID(bars, req.StockID)
	bars = normalizeBars(bars)

	result := Result{
		Candles:  bars,
		Source:   SourceUpstox,
		DataAsOf: latestBarTime(bars),
	}
	if len(bars) != 0 {
		if req.Timeframe == candles.Timeframe1m && p.cfg.WriteBack != nil {
			if req.Persist {
				persisted, persistErr := p.cfg.WriteBack.Persist(ctx, req, bars)
				if persistErr != nil {
					p.logger.WarnContext(ctx, "synchronous candle write-back failed",
						slog.String("request_id", requestid.Get(ctx)),
						slog.String("symbol", req.Symbol),
						slog.String("error", persistErr.Error()),
					)
					result.Persisted = false
				} else {
					result.Persisted = persisted.Persisted
				}
			} else {
				result.Persisted = p.cfg.WriteBack.Enqueue(req, bars)
			}
		}
		return result, nil
	}

	prev, err := p.previous(ctx, req)
	if err != nil {
		p.logger.WarnContext(ctx, "failed to find previous vendor candle",
			slog.String("request_id", requestid.Get(ctx)),
			slog.String("symbol", req.Symbol),
			slog.String("timeframe", string(req.Timeframe)),
			slog.String("error", err.Error()),
		)
		result.Partial = true
		return result, nil
	}
	if prev != nil {
		result.PreviousBucketTime = prev
		result.DataAsOf = prev
	}
	return result, nil
}

// previous looks back by a timeframe-aware window and returns the newest bar
// strictly before req.From. It is only called for empty windows.
func (p *VendorProvider) previous(ctx context.Context, req Request) (*time.Time, error) {
	lookback := p.cfg.PreviousLookback
	if lookback <= 0 {
		lookback = defaultPreviousLookback(req.Timeframe)
	}
	prevFrom := req.From.Add(-lookback)
	bars, err := p.client.Fetch(ctx, req.InstrumentKey, req.Timeframe, prevFrom, req.From, p.cfg.Priority)
	if err != nil {
		if p.cfg.Circuit != nil {
			p.cfg.Circuit.CircuitRecordFailure(err)
		}
		return nil, err
	}
	if p.cfg.Circuit != nil {
		p.cfg.Circuit.CircuitRecordSuccess()
	}

	var latest *time.Time
	for i := range bars {
		bt := bars[i].BucketTime.UTC()
		if !bt.Before(req.From) {
			continue
		}
		if latest == nil || bt.After(*latest) {
			t := bt
			latest = &t
		}
	}
	return latest, nil
}

// defaultPreviousLookback is at least a week and at least two timeframe
// buckets, so weekends/holidays and macro buckets have a useful predecessor.
// 1s is capped at one day because Upstox limits a 1s request to one day.
func defaultPreviousLookback(tf candles.Timeframe) time.Duration {
	if tf == candles.Timeframe1s {
		return 24 * time.Hour
	}
	lookback := 2 * tf.Duration()
	if lookback < 7*24*time.Hour {
		lookback = 7 * 24 * time.Hour
	}
	return lookback
}
