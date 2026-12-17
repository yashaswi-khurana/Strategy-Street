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
	DB              Provider
	Vendor          Provider
	YFinance        Provider
	YFinanceEnabled bool
	Coverage        CoverageChecker
	Adjuster        Adjuster
	HotTail         time.Duration
	Now             func() time.Time
	Logger          *slog.Logger
}

// Adjuster applies corporate-action adjustments to a merged result.
type Adjuster interface {
	Adjust(ctx context.Context, stockID int, tf candles.Timeframe, bars []candles.Candle) ([]candles.Candle, error)
}

// Router chooses a provider for db, upstox, or auto.
type Router struct {
	db        Provider
	vendor    Provider
	yfinance  Provider
	yfEnabled bool
	coverage  CoverageChecker
	adjuster  Adjuster
	hotTail   time.Duration
	now       func() time.Time
	logger    *slog.Logger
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
		db:        cfg.DB,
		vendor:    cfg.Vendor,
		yfinance:  cfg.YFinance,
		yfEnabled: cfg.YFinanceEnabled,
		coverage:  cfg.Coverage,
		adjuster:  cfg.Adjuster,
		hotTail:   cfg.HotTail,
		now:       cfg.Now,
		logger:    cfg.Logger,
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
	case SourceYFinance:
		result, err = r.fetchYFinance(ctx, req)
	case SourceSmart:
		result, err = r.fetchSmart(ctx, req)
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

func (r *Router) fetchYFinance(ctx context.Context, req Request) (Result, error) {
	if r.yfinance == nil {
		return Result{}, ErrSourceNotConfigured
	}
	result, err := r.yfinance.Fetch(ctx, req)
	if err != nil {
		return Result{}, err
	}
	result.Source = SourceYFinance
	return result, nil
}

// YFinanceCovers reports whether yfinance can satisfy the whole request. Used
// by the handler to skip async backfill prep for yfinance-covered ranges.
func (r *Router) YFinanceCovers(req Request) bool {
	if r == nil || !r.yfEnabled || r.yfinance == nil || req.Timeframe == candles.Timeframe1s {
		return false
	}
	lookback := yfinanceLookback(req.Timeframe)
	if lookback <= 0 {
		return true
	}
	return !req.From.UTC().Before(r.now().UTC().Add(-lookback))
}

// fetchSmart serves yfinance history, Upstox for the current IST day, and
// falls back to auto (DB/Upstox) for deep intraday ranges or failures.
func (r *Router) fetchSmart(ctx context.Context, req Request) (Result, error) {
	if r == nil || !r.yfEnabled || r.yfinance == nil || req.Timeframe == candles.Timeframe1s {
		return r.fetchAuto(ctx, req)
	}
	req.From, req.To = req.From.UTC(), req.To.UTC()
	now := r.now().UTC()
	lookback := yfinanceLookback(req.Timeframe)

	var parts []Result
	var errs []error
	partial, degraded, persisted, hasYF := false, false, true, false

	add := func(result Result, err error, fallback bool) {
		if err != nil {
			errs = append(errs, err)
			return
		}
		parts = append(parts, result)
		if fallback || result.Partial {
			partial = true
		}
		if fallback || result.Degraded {
			degraded = true
		}
		persisted = persisted && result.Persisted
	}

	// 1. Deep prefix outside Yahoo coverage: existing DB/Upstox path.
	yfStart := req.From
	if lookback > 0 {
		floor := now.Add(-lookback)
		if floor.After(yfStart) {
			yfStart = floor
		}
		if req.From.Before(floor) {
			deepTo := floor
			if req.To.Before(deepTo) {
				deepTo = req.To
			}
			if req.From.Before(deepTo) {
				if result, err := r.fetchAuto(ctx, subRequest(req, req.From, deepTo)); err == nil {
					add(result, nil, false) // expected fallback, not a degradation
				} else {
					errs = append(errs, err)
				}
			}
		}
	}

	// 2. Historical segment from yfinance, stopping at the current IST day.
	histFrom, histTo := yfStart, req.To
	tail := false
	if isIntradayTF(req.Timeframe) {
		sessionStart := currentISTDayStart(now)
		if sessionStart.Before(histTo) {
			if sessionStart.After(histFrom) {
				histTo = sessionStart
			} else {
				histTo = histFrom
			}
			tail = true
		}
	}
	if histTo.After(histFrom) {
		if result, err := r.yfinance.Fetch(ctx, subRequest(req, histFrom, histTo)); err != nil {
			if fb, fbErr := r.fetchAuto(ctx, subRequest(req, histFrom, histTo)); fbErr == nil {
				add(fb, nil, true)
			} else {
				errs = append(errs, errors.Join(err, fbErr))
			}
		} else if len(result.Candles) == 0 {
			// yfinance answered but none of its bars passed alignment; don't let
			// that blank the chart when DB/Upstox has the window.
			if fb, fbErr := r.fetchAuto(ctx, subRequest(req, histFrom, histTo)); fbErr == nil {
				add(fb, nil, true)
			} else {
				errs = append(errs, fbErr)
			}
		} else {
			result.Source = SourceYFinance
			hasYF = true
			add(result, nil, false)
		}
	}

	// 3. Current IST day from Upstox so the chart tail is realtime.
	if tail {
		tailFrom := currentISTDayStart(now)
		if req.From.After(tailFrom) {
			tailFrom = req.From
		}
		if req.To.After(tailFrom) {
			tailReq := subRequest(req, tailFrom, req.To)
			if r.vendor != nil {
				if result, err := r.vendor.Fetch(ctx, tailReq); err != nil {
					if r.db != nil {
						if dbRes, dbErr := r.db.Fetch(ctx, tailReq); dbErr == nil {
							add(dbRes, nil, true)
						} else {
							errs = append(errs, errors.Join(err, dbErr))
						}
					} else {
						errs = append(errs, err)
					}
				} else {
					add(result, nil, false)
				}
			} else if fb, err := r.fetchAuto(ctx, tailReq); err == nil {
				add(fb, nil, true)
			} else {
				errs = append(errs, err)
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

	var merged []candles.Candle
	for _, part := range parts {
		merged = append(merged, part.Candles...)
	}
	bars := normalizeBars(merged)

	result := Result{
		Candles:   bars,
		Source:    SourceSmart,
		DataAsOf:  latestBarTime(bars),
		Partial:   partial,
		Persisted: persisted && !hasYF,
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

func isIntradayTF(tf candles.Timeframe) bool {
	switch tf {
	case candles.Timeframe1s, candles.Timeframe1m, candles.Timeframe3m, candles.Timeframe5m, candles.Timeframe10m,
		candles.Timeframe15m, candles.Timeframe30m, candles.Timeframe1h, candles.Timeframe3h:
		return true
	default:
		return false
	}
}

func currentISTDayStart(now time.Time) time.Time {
	ist := now.In(candles.LocationIST)
	return time.Date(ist.Year(), ist.Month(), ist.Day(), 0, 0, 0, 0, candles.LocationIST).UTC()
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
	case candles.Timeframe1s, candles.Timeframe1m, candles.Timeframe3m, candles.Timeframe5m,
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
