package httpx

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/strategy-street/api/internal/backfill"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/store/metadata"
	"github.com/strategy-street/api/internal/upstox/historical"
)

const (
	// DefaultCandlesPath is the HTTP route for querying OHLCV candles with on-demand backfill.
	DefaultCandlesPath    = "/api/v1/candles/{symbol}"
	candlesRequestTimeout = 15 * time.Second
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
}

// PreviousCandleLookup optionally reports the latest bar before a window.
// Implemented by the Postgres and in-memory candle stores.
type PreviousCandleLookup interface {
	PreviousTime(ctx context.Context, stockID int, tf candles.Timeframe, before time.Time) (time.Time, error)
}

// CandlesHandler serves cached candles for a symbol and triggers non-blocking P1UI backfill when gaps exist.
func CandlesHandler(
	stocks StockLookup,
	candleStore candles.CandleStore,
	backfillSvc backfill.Service,
	logger *slog.Logger,
) http.HandlerFunc {
	if logger == nil {
		logger = slog.Default()
	}

	return func(w http.ResponseWriter, r *http.Request) {
		if stocks == nil || candleStore == nil {
			WriteError(w, r, http.StatusServiceUnavailable, "candles_not_configured", "candle service is not configured", nil)
			return
		}

		symbol := strings.ToUpper(strings.TrimSpace(chi.URLParam(r, "symbol")))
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

		bars, err := candleStore.Range(ctx, int(stock.ID), tf, from, to)
		if err != nil {
			logger.Error("failed to query candle range",
				slog.String("request_id", GetRequestID(r.Context())),
				slog.String("symbol", symbol),
				slog.Int64("stock_id", stock.ID),
				slog.String("tf", string(tf)),
				slog.String("error", err.Error()),
			)
			WriteError(w, r, http.StatusInternalServerError, "candle_read_failed", "failed to read candles", nil)
			return
		}
		if bars == nil {
			bars = []candles.Candle{}
		}

		resp := CandlesResponse{
			Candles: bars,
		}

		if len(bars) == 0 {
			if lookup, ok := candleStore.(PreviousCandleLookup); ok {
				prev, prevErr := lookup.PreviousTime(ctx, int(stock.ID), tf, from)
				if prevErr == nil {
					resp.PreviousBucketTime = &prev
				} else {
					var notFound *candles.NotFoundError
					if !errors.As(prevErr, &notFound) {
						logger.Warn("failed to find previous candle time",
							slog.String("request_id", GetRequestID(r.Context())),
							slog.String("symbol", symbol),
							slog.String("tf", string(tf)),
							slog.String("error", prevErr.Error()),
						)
					}
				}
			}
		}

		if backfillSvc != nil && tf != candles.Timeframe1s {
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
