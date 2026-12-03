package provider

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/strategy-street/api/internal/requestid"
	"github.com/strategy-street/api/internal/store/candles"
)

// DefaultHotTail is the default auto-routing DB window: one week.
const DefaultHotTail = 7 * 24 * time.Hour

// RouterConfig wires the DB, vendor, and coverage dependencies.
type RouterConfig struct {
	DB       Provider
	Vendor   Provider
	Coverage CoverageChecker
	Adjuster Adjuster
	HotTail  time.Duration
	Now      func() time.Time
	Logger   *slog.Logger
}

// Adjuster applies corporate-action adjustments to a merged result.
type Adjuster interface {
	Adjust(ctx context.Context, stockID int, tf candles.Timeframe, bars []candles.Candle) ([]candles.Candle, error)
}

// Router chooses a provider for db, upstox, or auto.
type Router struct {
	db       Provider
	vendor   Provider
	coverage CoverageChecker
	adjuster Adjuster
	hotTail  time.Duration
	now      func() time.Time
	logger   *slog.Logger
}

var _ Provider = (*Router)(nil)

// NewRouter constructs a source router. Zero config values use safe defaults.
func NewRouter(cfg RouterConfig) *Router {
	if cfg.HotTail <= 0 {
		cfg.HotTail = DefaultHotTail
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Router{
		db:       cfg.DB,
		vendor:   cfg.Vendor,
		coverage: cfg.Coverage,
		adjuster: cfg.Adjuster,
		hotTail:  cfg.HotTail,
		now:      cfg.Now,
		logger:   cfg.Logger,
	}
}

// Route dispatches one request to the selected source.
func (r *Router) Route(ctx context.Context, source Source, req Request) (Result, error) {
	if r == nil {
		return Result{}, ErrSourceNotConfigured
	}
	var (
		result Result
		err    error
	)
	switch source {
	case SourceDB:
		result, err = r.fetchDB(ctx, req)
	case SourceUpstox:
		result, err = r.fetchVendor(ctx, req)
	case SourceAuto:
		result, err = r.fetchAuto(ctx, req)
	default:
		return Result{}, fmt.Errorf("%w: %q", ErrInvalidSource, source)
	}
	if err != nil {
		return Result{}, err
	}
	if req.Adjust && r.adjuster != nil && len(result.Candles) > 0 {
		adjusted, adjErr := r.adjuster.Adjust(ctx, req.StockID, req.Timeframe, result.Candles)
		if adjErr != nil {
			return Result{}, fmt.Errorf("adjust candles: %w", adjErr)
		}
		result.Candles = adjusted
		result.DataAsOf = latestBarTime(adjusted)
	}
	return result, nil
}

// Coverage reports DB coverage for a request (used by the 202 sync-budget path).
func (r *Router) Coverage(ctx context.Context, req Request) (candles.Coverage, error) {
	if r == nil || r.coverage == nil {
		return candles.Coverage{}, ErrSourceNotConfigured
	}
	return r.coverage.Coverage(ctx, req.StockID, req.Timeframe, req.From, req.To)
}

// CoverageComplete reports whether the DB can satisfy the whole request.
func (r *Router) CoverageComplete(ctx context.Context, req Request) bool {
	if r == nil {
		return false
	}
	return r.coverageComplete(ctx, req, req.From, req.To)
}

// Fetch implements Provider by using auto routing.
func (r *Router) Fetch(ctx context.Context, req Request) (Result, error) {
	return r.Route(ctx, SourceAuto, req)
}

func (r *Router) fetchDB(ctx context.Context, req Request) (Result, error) {
	if r.db == nil {
		return Result{}, ErrSourceNotConfigured
	}
	result, err := r.db.Fetch(ctx, req)
	if err != nil {
		return Result{}, err
	}
	result.Source = SourceDB
	return result, nil
}

func (r *Router) fetchVendor(ctx context.Context, req Request) (Result, error) {
	if r.vendor == nil {
		return Result{}, ErrSourceNotConfigured
	}
	result, err := r.vendor.Fetch(ctx, req)
	if err != nil {
		return Result{}, err
	}
	result.Source = SourceUpstox
	return result, nil
}

// fetchAuto serves DB data inside the hot tail and vendor data outside it.
// A cheap coverage check (not generate_series EXCEPT) decides whether the DB
// hot tail is trustworthy; if not, the vendor serves that part too.
func (r *Router) fetchAuto(ctx context.Context, req Request) (Result, error) {
	if r.db == nil {
		return Result{}, ErrSourceNotConfigured
	}
	if req.From.IsZero() || req.To.IsZero() || req.From.After(req.To) {
		return Result{}, fmt.Errorf("invalid candle range [%s, %s]", req.From.Format(time.RFC3339), req.To.Format(time.RFC3339))
	}

	req.From = req.From.UTC()
	req.To = req.To.UTC()
	hotStart := r.now().UTC().Add(-r.hotTail)

	var (
		parts     []Result
		errs      []error
		partial   bool
		degraded  bool
		persisted = true
	)

	// Cold part: outside the hot tail, DB is preferred when covered; otherwise
	// the vendor tops up the gap and the DB is only a fallback.
	if req.From.Before(hotStart) {
		coldTo := hotStart
		if req.To.Before(hotStart) {
			coldTo = req.To
		}
		if req.From.Before(coldTo) {
			result, fallback, err := r.fetchColdPart(ctx, subRequest(req, req.From, coldTo))
			if err != nil {
				errs = append(errs, err)
			} else {
				parts = append(parts, result)
				partial = partial || fallback || result.Partial
				degraded = degraded || fallback || result.Degraded
				persisted = persisted && result.Persisted
			}
		}
	}

	// Hot part: DB is preferred when coverage is complete; otherwise vendor.
	if !req.To.Before(hotStart) {
		hotFrom := hotStart
		if req.From.After(hotStart) {
			hotFrom = req.From
		}
		if !hotFrom.After(req.To) {
			result, fallback, err := r.fetchHotPart(ctx, subRequest(req, hotFrom, req.To))
			if err != nil {
				errs = append(errs, err)
			} else {
				parts = append(parts, result)
				partial = partial || fallback || result.Partial
				degraded = degraded || fallback || result.Degraded
				persisted = persisted && result.Persisted
			}
		}
	}

	if len(parts) == 0 {
		if len(errs) > 0 {
			return Result{}, errors.Join(errs...)
		}
		return Result{}, ErrSourceNotConfigured
	}
	if len(errs) > 0 {
		partial = true
		persisted = false
	}

	// Cold parts precede hot parts, so a boundary duplicate is won by the hot
	// source (DB when coverage is complete). normalizeBars keeps the last bar.
	var merged []candles.Candle
	for _, part := range parts {
		merged = append(merged, part.Candles...)
	}
	bars := normalizeBars(merged)

	result := Result{
		Candles:   bars,
		Source:    SourceAuto,
		DataAsOf:  latestBarTime(bars),
		Partial:   partial,
		Persisted: persisted,
		Degraded:  degraded,
	}
	if len(bars) == 0 {
		prevs := make([]*time.Time, 0, len(parts))
		for _, part := range parts {
			prevs = append(prevs, part.PreviousBucketTime)
		}
		if prev := latestPointer(prevs...); prev != nil {
			result.PreviousBucketTime = prev
			result.DataAsOf = prev
		}
	}
	return result, nil
}

// fetchColdPart is DB-first: when the DB already covers the cold window it is
// authoritative (fast warm reruns); otherwise the vendor tops up the gap and
// the DB is only a fallback.
func (r *Router) fetchColdPart(ctx context.Context, req Request) (Result, bool, error) {
	if r.db != nil && r.coverageComplete(ctx, req, req.From, req.To) {
		result, err := r.db.Fetch(ctx, req)
		if err == nil {
			return result, false, nil
		}
		if r.vendor == nil {
			return Result{}, false, err
		}
	}
	if r.vendor != nil {
		result, err := r.vendor.Fetch(ctx, req)
		if err == nil {
			return result, false, nil
		}
		vendorErr := err
		if r.db != nil {
			result, dbErr := r.db.Fetch(ctx, req)
			if dbErr == nil {
				r.logDegraded(ctx, req, vendorErr)
				result.Degraded = true
				return result, true, nil
			}
			return Result{}, false, errors.Join(vendorErr, dbErr)
		}
		return Result{}, false, vendorErr
	}
	if r.db != nil {
		result, err := r.db.Fetch(ctx, req)
		if err != nil {
			return Result{}, false, err
		}
		result.Degraded = true
		return result, true, nil
	}
	return Result{}, false, ErrSourceNotConfigured
}

func (r *Router) fetchHotPart(ctx context.Context, req Request) (Result, bool, error) {
	if r.coverageComplete(ctx, req, req.From, req.To) {
		if r.db != nil {
			result, err := r.db.Fetch(ctx, req)
			if err == nil {
				return result, false, nil
			}
			dbErr := err
			if r.vendor != nil {
				result, vendorErr := r.vendor.Fetch(ctx, req)
				if vendorErr == nil {
					return result, true, nil
				}
				return Result{}, false, errors.Join(dbErr, vendorErr)
			}
			return Result{}, false, dbErr
		}
	}

	if r.vendor != nil {
		result, err := r.vendor.Fetch(ctx, req)
		if err == nil {
			return result, false, nil
		}
		vendorErr := err
		if r.db != nil {
			result, dbErr := r.db.Fetch(ctx, req)
			if dbErr == nil {
				r.logDegraded(ctx, req, vendorErr)
				result.Degraded = true
				return result, true, nil
			}
			return Result{}, false, errors.Join(vendorErr, dbErr)
		}
		return Result{}, false, vendorErr
	}
	if r.db != nil {
		result, err := r.db.Fetch(ctx, req)
		if err != nil {
			return Result{}, false, err
		}
		result.Degraded = true
		return result, true, nil
	}
	return Result{}, false, ErrSourceNotConfigured
}

func (r *Router) logDegraded(ctx context.Context, req Request, err error) {
	if r.logger == nil {
		return
	}
	r.logger.WarnContext(ctx, "candle vendor unavailable; serving DB-only",
		slog.String("symbol", req.Symbol),
		slog.String("timeframe", string(req.Timeframe)),
		slog.String("error", err.Error()),
	)
}

// coverageComplete is deliberately cheap: row count plus min/max bucket, with
// a timeframe-aware tolerance for weekends and market closures.
func (r *Router) coverageComplete(ctx context.Context, req Request, from, to time.Time) bool {
	if r.coverage == nil {
		return false
	}
	cov, err := r.coverage.Coverage(ctx, req.StockID, req.Timeframe, from, to)
	if err != nil {
		r.logger.WarnContext(ctx, "candle coverage check failed; using vendor",
			slog.String("request_id", requestid.Get(ctx)),
			slog.String("symbol", req.Symbol),
			slog.String("timeframe", string(req.Timeframe)),
			slog.String("error", err.Error()),
		)
		return false
	}
	if cov.Rows == 0 || cov.Min == nil || cov.Max == nil {
		return false
	}
	tolerance := coverageTolerance(req.Timeframe)
	return !cov.Min.After(from.Add(tolerance)) && !cov.Max.Before(to.Add(-tolerance))
}

func coverageTolerance(tf candles.Timeframe) time.Duration {
	switch tf {
	case candles.Timeframe1s, candles.Timeframe1m, candles.Timeframe5m,
		candles.Timeframe10m, candles.Timeframe15m, candles.Timeframe30m,
		candles.Timeframe1h, candles.Timeframe3h:
		return 72 * time.Hour
	case candles.Timeframe1d:
		return 7 * 24 * time.Hour
	case candles.Timeframe15d:
		return 30 * 24 * time.Hour
	case candles.Timeframe1mo:
		return 62 * 24 * time.Hour
	case candles.Timeframe6mo:
		return 366 * 24 * time.Hour
	case candles.Timeframe1y:
		return 730 * 24 * time.Hour
	default:
		return 72 * time.Hour
	}
}

func subRequest(req Request, from, to time.Time) Request {
	req.From = from
	req.To = to
	return req
}
