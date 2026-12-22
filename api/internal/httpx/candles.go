package httpx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/strategy-street/api/internal/backfill"
	"github.com/strategy-street/api/internal/blob"
	"github.com/strategy-street/api/internal/dataset"
	marketprovider "github.com/strategy-street/api/internal/marketdata/provider"
	"github.com/strategy-street/api/internal/metrics"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/store/metadata"
	"github.com/strategy-street/api/internal/upstox/historical"
)

const (
	// DefaultCandlesPath is the HTTP route for querying OHLCV candles with on-demand backfill.
	DefaultCandlesPath    = "/api/v1/candles/{symbol}"
	candlesRequestTimeout = 15 * time.Second
	// maxSynchronousColdSpan is the API sync-fetch budget for persist=1
	// auto requests. Cold ranges beyond it enqueue a backfill and return 202
	// so the engine can poll instead of holding an HTTP request open.
	maxSynchronousColdSpan = 62 * 24 * time.Hour
	prepRetryAfterSeconds  = 2
	// coldPrepareTimeout bounds the SQL gap plan for multi-year ranges.
	coldPrepareTimeout = 30 * time.Second
)

// StockLookup resolves a trading symbol to its metadata record.
// Satisfied by *metadata.Store.
type StockLookup interface {
	GetStockBySymbol(ctx context.Context, symbol string) (*metadata.Stock, error)
}

// StockUniverseLister lists active stocks for navbar watchlist and symbol search.
type StockUniverseLister interface {
	ResolveActiveUniverse(ctx context.Context, sectorIDs []int64, symbols []string) ([]*metadata.Stock, error)
}

type stockListItem struct {
	ID     int64  `json:"id"`
	Symbol string `json:"symbol"`
	Name   string `json:"name,omitempty"`
	Sector string `json:"sector,omitempty"`
}

// StocksHandler serves GET /api/v1/stocks?q= from the active stocks table in TimescaleDB.
func StocksHandler(stocks StockLookup, logger *slog.Logger) http.HandlerFunc {
	if logger == nil {
		logger = slog.Default()
	}
	return func(w http.ResponseWriter, r *http.Request) {
		lister, ok := stocks.(StockUniverseLister)
		if !ok || stocks == nil {
			_ = WriteJSON(w, http.StatusOK, map[string]any{"stocks": []stockListItem{}})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()

		all, err := lister.ResolveActiveUniverse(ctx, nil, nil)
		if err != nil {
			logger.Error("failed to list active stocks", slog.String("error", err.Error()))
			WriteError(w, r, http.StatusInternalServerError, "stocks_list_failed", "failed to list active stocks", nil)
			return
		}

		q := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("q")))
		items := make([]stockListItem, 0, len(all))
		for _, s := range all {
			if q != "" && !strings.Contains(strings.ToUpper(s.Symbol), q) && !strings.Contains(strings.ToUpper(s.CompanyName), q) {
				continue
			}
			var sector string
			if s.SectorName != nil {
				sector = *s.SectorName
			}
			items = append(items, stockListItem{
				ID:     s.ID,
				Symbol: s.Symbol,
				Name:   s.CompanyName,
				Sector: sector,
			})
		}
		_ = WriteJSON(w, http.StatusOK, map[string]any{"stocks": items})
	}
}

// CandleProgress reports background backfill progress for the requested range.
type CandleProgress struct {
	BarsFetched  int64 `json:"bars_fetched"`
	BarsExpected int64 `json:"bars_expected"`
}

// CandlesResponse is the JSON envelope returned by GET /api/v1/candles/{symbol}.
type CandlesResponse struct {
	Candles         []candles.Candle `json:"candles"`
	BackfillPending bool             `json:"backfill_pending"`
	Progress        CandleProgress   `json:"progress"`
	// PreviousBucketTime is set when the requested window is empty: it is the
	// newest available bar before the window, so clients can jump data gaps.
	PreviousBucketTime *time.Time `json:"previous_bucket_time,omitempty"`
	// Source reports which provider served the bars: db, upstox, or auto.
	Source string `json:"source"`
	// DataAsOf is the newest bar timestamp in the response (or the previous
	// bucket when the window is empty).
	DataAsOf *time.Time `json:"data_as_of"`
	// DataFrom is the oldest bar timestamp returned, used to flag truncated history.
	DataFrom *time.Time `json:"data_from,omitempty"`
	// Partial is true when auto could not fully satisfy the request from its
	// preferred sources and returned a best-effort subset.
	Partial bool `json:"partial"`
	// Persisted is true when the 1m response data is already in the DB, was
	// written synchronously, or was accepted by the async write-back queue.
	Persisted bool `json:"persisted"`
	// JobID is set on 202 responses when a cold range was queued for backfill.
	JobID int64 `json:"job_id,omitempty"`
	// Status is the backfill job status for 202 responses (pending/running).
	Status string `json:"status,omitempty"`
	// RetryAfterSeconds advises the poll interval for 202 responses.
	RetryAfterSeconds int `json:"retry_after_seconds,omitempty"`
	// DatasetHash is the canonical SHA-256 of the served bars when pin=1.
	DatasetHash string `json:"dataset_hash,omitempty"`
	// DatasetURI points at the content-addressed JSON artifact.
	DatasetURI string `json:"dataset_uri,omitempty"`
}

// CandleCoverageProbe reports whether the DB covers a request; implemented by
// the source-aware provider router.
type CandleCoverageProbe interface {
	CoverageComplete(ctx context.Context, req marketprovider.Request) bool
}

// CandleProvider routes a source-aware candle request.
// Implemented by *marketprovider.Router.
type CandleProvider interface {
	Route(ctx context.Context, source marketprovider.Source, req marketprovider.Request) (marketprovider.Result, error)
}

// caggRefresher materializes derived candle timeframes from stored 1m bars.
// Asserted optionally so test fakes and alternate services need not implement it.
type caggRefresher interface {
	RefreshCAGGs(ctx context.Context, tf candles.Timeframe, from, to time.Time) error
}

// CandlesHandler serves candles for a symbol. source=db (default) keeps the
// original cached behavior and non-blocking P1UI backfill; source=upstox is
// vendor-only; source=auto uses DB inside the hot tail and vendor outside it.
func CandlesHandler(
	stocks StockLookup,
	candleProvider CandleProvider,
	backfillSvc backfill.Service,
	datasetStore blob.Storage,
	reg *metrics.Registry,
	logger *slog.Logger,
) http.HandlerFunc {
	if logger == nil {
		logger = slog.Default()
	}

	return func(w http.ResponseWriter, r *http.Request) {
		sourceRaw := strings.TrimSpace(r.URL.Query().Get("source"))
		source, err := marketprovider.ParseSource(sourceRaw)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, "invalid_source", "invalid source (expected db, upstox, auto, yfinance, or smart)", map[string]string{"source": sourceRaw})
			return
		}
		persist, persistErr := parsePersistParam(r.URL.Query().Get("persist"))
		if persistErr != nil {
			WriteError(w, r, http.StatusBadRequest, "invalid_persist", "invalid persist flag (expected 0, 1, true, or false)", map[string]string{"persist": r.URL.Query().Get("persist")})
			return
		}
		adjust, adjustErr := parsePersistParam(r.URL.Query().Get("adjust"))
		if adjustErr != nil {
			WriteError(w, r, http.StatusBadRequest, "invalid_adjust", "invalid adjust flag (expected 0, 1, true, or false)", map[string]string{"adjust": r.URL.Query().Get("adjust")})
			return
		}
		pin, pinErr := parsePersistParam(r.URL.Query().Get("pin"))
		if pinErr != nil {
			WriteError(w, r, http.StatusBadRequest, "invalid_pin", "invalid pin flag (expected 0, 1, true, or false)", map[string]string{"pin": r.URL.Query().Get("pin")})
			return
		}
		if pin && datasetStore == nil {
			WriteError(w, r, http.StatusServiceUnavailable, "pin_not_configured", "dataset pinning storage is not configured", nil)
			return
		}

		if stocks == nil || candleProvider == nil {
			WriteError(w, r, http.StatusServiceUnavailable, "candles_not_configured", "candle service is not configured", nil)
			return
		}

		symbol := strings.ToUpper(strings.TrimSpace(decodedURLParam(r, "symbol")))
		if symbol == "" {
			WriteError(w, r, http.StatusBadRequest, "invalid_symbol", "symbol path parameter is required", nil)
			return
		}

		tfRaw := strings.TrimSpace(r.URL.Query().Get("tf"))
		tf, err := candles.ParseTimeframe(tfRaw)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, "invalid_timeframe", "invalid or unsupported timeframe", map[string]string{"tf": tfRaw})
			return
		}

		fromRaw := strings.TrimSpace(r.URL.Query().Get("from"))
		if fromRaw == "" {
			WriteError(w, r, http.StatusBadRequest, "invalid_time_range", "from query parameter is required", nil)
			return
		}
		from, err := parseCandleTimeParam(fromRaw, false)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, "invalid_time_range", "invalid from timestamp (expected RFC3339 or YYYY-MM-DD)", map[string]string{"from": fromRaw})
			return
		}

		toRaw := strings.TrimSpace(r.URL.Query().Get("to"))
		var to time.Time
		if toRaw == "" {
			to = time.Now().UTC()
		} else {
			to, err = parseCandleTimeParam(toRaw, true)
			if err != nil {
				WriteError(w, r, http.StatusBadRequest, "invalid_time_range", "invalid to timestamp (expected RFC3339 or YYYY-MM-DD)", map[string]string{"to": toRaw})
				return
			}
		}

		if from.After(to) {
			WriteError(w, r, http.StatusBadRequest, "invalid_time_range", "from must not be after to", map[string]string{
				"from": from.Format(time.RFC3339),
				"to":   to.Format(time.RFC3339),
			})
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), candlesRequestTimeout)
		defer cancel()
		started := time.Now()

		stock, err := stocks.GetStockBySymbol(ctx, symbol)
		if err != nil {
			if errors.Is(err, metadata.ErrNotFound) {
				WriteError(w, r, http.StatusNotFound, "symbol_not_found", "unknown stock symbol", map[string]string{"symbol": symbol})
				return
			}
			logger.Error("failed to lookup stock symbol",
				slog.String("request_id", GetRequestID(r.Context())),
				slog.String("symbol", symbol),
				slog.String("error", err.Error()),
			)
			WriteError(w, r, http.StatusInternalServerError, "metadata_lookup_failed", "failed to lookup stock symbol", nil)
			return
		}

		providerReq := marketprovider.Request{
			StockID:       int(stock.ID),
			Symbol:        stock.Symbol,
			InstrumentKey: stock.InstrumentKey,
			Exchange:      stock.Exchange,
			Timeframe:     tf,
			From:          from,
			To:            to,
			Persist:       persist,
			Adjust:        adjust,
		}
		if floorSvc, ok := backfillSvc.(interface {
			DataFloor(ctx context.Context, stockID int, from, to time.Time) (*time.Time, error)
		}); ok {
			if floor, floorErr := floorSvc.DataFloor(ctx, int(stock.ID), from, to); floorErr == nil && floor != nil && floor.After(from) && floor.Before(to) {
				from = floor.UTC()
				providerReq.From = from
			}
		}

		// Cold, persisted (backtest) ranges beyond the API's sync-fetch budget
		// are prepared asynchronously. The engine polls this same URL with
		// backoff until DB coverage is complete or its data-prep timeout fires.
		// yfinance-covered smart ranges skip prep.
		// shortcut: smart prep covers the whole span, not just the deep prefix;
		// upgrade if deep 1m backtests start wasting vendor budget.
		needsPrep := source == marketprovider.SourceAuto
		if source == marketprovider.SourceSmart {
			needsPrep = true
			if covered, ok := candleProvider.(interface {
				YFinanceCovers(marketprovider.Request) bool
			}); ok && covered.YFinanceCovers(providerReq) {
				needsPrep = false
			}
		}
		if persist && backfillSvc != nil && needsPrep &&
			to.Sub(from) > maxSynchronousColdSpan {
			if probe, ok := candleProvider.(CandleCoverageProbe); ok {
				if !probe.CoverageComplete(ctx, providerReq) {
					prepCtx, prepCancel := context.WithTimeout(r.Context(), coldPrepareTimeout)
					res, bfErr := backfillSvc.EnsureFresh(prepCtx, int(stock.ID), stock.InstrumentKey, tf, from, to, historical.P2PaperWarmup)
					if bfErr == nil && !res.BackfillPending {
						// 1m is complete, so the gap is a missing aggregate: build
						// the requested timeframe from the rows already in the DB.
						if refresher, ok := backfillSvc.(caggRefresher); ok {
							if refreshErr := refresher.RefreshCAGGs(prepCtx, tf, from, to); refreshErr != nil {
								logger.Warn("failed to refresh cold-range candle aggregates",
									slog.String("request_id", GetRequestID(r.Context())),
									slog.String("symbol", symbol),
									slog.String("tf", string(tf)),
									slog.String("error", refreshErr.Error()),
								)
							}
						}
					}
					prepCancel()
					if bfErr != nil && !errors.Is(bfErr, backfill.ErrNotBackfillable) {
						logger.Warn("failed to enqueue cold-range backfill",
							slog.String("request_id", GetRequestID(r.Context())),
							slog.String("symbol", symbol),
							slog.String("tf", string(tf)),
							slog.String("error", bfErr.Error()),
						)
					}
					if errors.Is(bfErr, backfill.ErrDataUnavailable) {
						recordCandles(reg, string(source), tf, "unavailable", started)
						WriteError(w, r, http.StatusUnprocessableEntity, "data_unavailable",
							fmt.Sprintf("market data not available for %s (%s) in the requested range", symbol, tf), nil)
						return
					}
					if bfErr == nil && res.BackfillPending {
						recordCandles(reg, string(source), tf, "preparing", started)
						_ = WriteJSON(w, http.StatusAccepted, CandlesResponse{
							Candles:         []candles.Candle{},
							BackfillPending: true,
							Progress: CandleProgress{
								BarsFetched:  res.BarsFetched,
								BarsExpected: res.BarsExpected,
							},
							Source:            string(source),
							Partial:           true,
							JobID:             res.JobID,
							Status:            string(res.Status),
							RetryAfterSeconds: prepRetryAfterSeconds,
						})
						return
					}
				}
			}
		}

		result, err := candleProvider.Route(ctx, source, providerReq)
		if err != nil {
			logger.Error("failed to read candles",
				slog.String("request_id", GetRequestID(r.Context())),
				slog.String("symbol", symbol),
				slog.Int64("stock_id", stock.ID),
				slog.String("tf", string(tf)),
				slog.String("source", string(source)),
				slog.String("error", err.Error()),
			)
			outcome := "error"
			if errors.Is(err, marketprovider.ErrCircuitOpen) {
				outcome = "circuit_open"
			}
			recordCandles(reg, string(source), tf, outcome, started)
			switch {
			case errors.Is(err, marketprovider.ErrInvalidSource):
				WriteError(w, r, http.StatusBadRequest, "invalid_source", err.Error(), map[string]string{"source": string(source)})
			case errors.Is(err, marketprovider.ErrCircuitOpen):
				WriteError(w, r, http.StatusServiceUnavailable, "candle_source_unavailable", "candle vendor circuit is open", map[string]string{"source": string(source)})
			case errors.Is(err, marketprovider.ErrSourceNotConfigured):
				WriteError(w, r, http.StatusServiceUnavailable, "candle_source_unavailable", "requested candle source is not configured", map[string]string{"source": string(source)})
			case errors.Is(err, marketprovider.ErrUnsupportedBySource):
				WriteError(w, r, http.StatusUnprocessableEntity, "unsupported_by_source", err.Error(), map[string]string{"source": string(source)})
			case errors.Is(err, context.DeadlineExceeded):
				WriteError(w, r, http.StatusGatewayTimeout, "candle_source_timeout", "candle source timed out", map[string]string{"source": string(source)})
			case source == marketprovider.SourceDB:
				WriteError(w, r, http.StatusInternalServerError, "candle_read_failed", "failed to read candles", nil)
			default:
				WriteError(w, r, http.StatusBadGateway, "candle_source_failed", "failed to read candles from the requested source", map[string]string{"source": string(source)})
			}
			return
		}

		bars := result.Candles
		if bars == nil {
			bars = []candles.Candle{}
		}
		respSource := result.Source
		if respSource == "" {
			respSource = source
		}

		var dataFrom *time.Time
		for _, b := range bars {
			if dataFrom == nil || b.BucketTime.Before(*dataFrom) {
				t := b.BucketTime.UTC()
				dataFrom = &t
			}
		}

		var datasetHash, datasetURI string
		if pin {
			datasetHash, datasetURI, err = dataset.Write(ctx, datasetStore, bars)
			if err != nil {
				recordCandles(reg, string(source), tf, "error", started)
				logger.Error("failed to pin candle dataset",
					slog.String("request_id", GetRequestID(r.Context())),
					slog.String("symbol", symbol),
					slog.String("tf", string(tf)),
					slog.String("error", err.Error()),
				)
				WriteError(w, r, http.StatusInternalServerError, "dataset_pin_failed", "failed to persist candle dataset", nil)
				return
			}
			if reg != nil {
				reg.DatasetPinTotal.Inc()
			}
		}
		dataAsOf := result.DataAsOf
		if pin && dataAsOf == nil {
			boundary := to.UTC()
			dataAsOf = &boundary
		}

		outcome := "success"
		if result.Degraded {
			outcome = "degraded"
		} else if result.Partial {
			outcome = "partial"
		}
		recordCandles(reg, string(respSource), tf, outcome, started)

		resp := CandlesResponse{
			Candles:            bars,
			PreviousBucketTime: result.PreviousBucketTime,
			Source:             string(respSource),
			DataAsOf:           dataAsOf,
			DataFrom:           dataFrom,
			Partial:            result.Partial,
			Persisted:          result.Persisted,
			DatasetHash:        datasetHash,
			DatasetURI:         datasetURI,
		}

		if source == marketprovider.SourceDB && backfillSvc != nil && tf != candles.Timeframe1s {
			res, err := backfillSvc.EnsureFresh(ctx, int(stock.ID), stock.InstrumentKey, tf, from, to, historical.P1UI)
			if err != nil {
				if !errors.Is(err, backfill.ErrNotBackfillable) {
					logger.Warn("backfill ensure fresh failed; returning cached candles",
						slog.String("request_id", GetRequestID(r.Context())),
						slog.String("symbol", symbol),
						slog.Int64("stock_id", stock.ID),
						slog.String("tf", string(tf)),
						slog.String("error", err.Error()),
					)
				}
			} else {
				resp.BackfillPending = res.BackfillPending
				resp.Progress = CandleProgress{
					BarsFetched:  res.BarsFetched,
					BarsExpected: res.BarsExpected,
				}
			}
		}

		if err := WriteJSON(w, http.StatusOK, resp); err != nil {
			logger.Warn("failed to encode candles response",
				slog.String("request_id", GetRequestID(r.Context())),
				slog.String("symbol", symbol),
				slog.String("error", err.Error()),
			)
		}
	}
}

func recordCandles(reg *metrics.Registry, source string, tf candles.Timeframe, outcome string, started time.Time) {
	if reg == nil {
		return
	}
	if reg.CandlesRequestsTotal != nil {
		reg.CandlesRequestsTotal.WithLabelValues(source, outcome).Inc()
	}
	if reg.CandlesFetchSeconds != nil {
		reg.CandlesFetchSeconds.WithLabelValues(source, string(tf)).Observe(time.Since(started).Seconds())
	}
	if reg.CandlesPartialTotal != nil && (outcome == "partial" || outcome == "degraded" || outcome == "preparing") {
		reg.CandlesPartialTotal.Inc()
	}
}

func parsePersistParam(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "0", "false":
		return false, nil
	case "1", "true":
		return true, nil
	default:
		return false, fmt.Errorf("invalid persist flag %q", raw)
	}
}

func parseCandleTimeParam(raw string, endOfDay bool) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), nil
	}
	d, err := time.ParseInLocation("2006-01-02", raw, metadata.LocationIST)
	if err != nil {
		return time.Time{}, err
	}
	if endOfDay {
		d = time.Date(d.Year(), d.Month(), d.Day(), 23, 59, 59, 0, metadata.LocationIST)
	}
	return d.UTC(), nil
}
