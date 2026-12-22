package httpx_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/httpx"
	"github.com/strategy-street/api/internal/store/metadata"
	portfoliostore "github.com/strategy-street/api/internal/store/portfolio"
	upstoxportfolio "github.com/strategy-street/api/internal/upstox/portfolio"
)

type stubPortfolioStore struct {
	holdings []portfoliostore.Holding
	added    []portfoliostore.AddInput
	deleted  []int64
	replaced []portfoliostore.AddInput
}

func (s *stubPortfolioStore) List(context.Context, string) ([]portfoliostore.Holding, error) {
	return s.holdings, nil
}

func (s *stubPortfolioStore) Add(_ context.Context, _ string, in portfoliostore.AddInput) (*portfoliostore.Holding, error) {
	s.added = append(s.added, in)
	return &portfoliostore.Holding{
		ID:       1,
		StockID:  in.StockID,
		Quantity: in.Quantity,
		BuyPrice: in.BuyPrice,
		BoughtAt: in.BoughtAt,
		Source:   in.Source,
	}, nil
}

func (s *stubPortfolioStore) Delete(_ context.Context, _ string, id int64) error {
	if id != 42 {
		return portfoliostore.ErrNotFound
	}
	s.deleted = append(s.deleted, id)
	return nil
}

func (s *stubPortfolioStore) ReplaceBySource(_ context.Context, _, source string, in []portfoliostore.AddInput) (int, error) {
	for i := range in {
		in[i].Source = source
	}
	s.replaced = in
	return len(in), nil
}

type stubPortfolioStocks struct{}

func (stubPortfolioStocks) GetStockBySymbol(_ context.Context, symbol string) (*metadata.Stock, error) {
	if symbol == "RELIANCE" {
		return &metadata.Stock{ID: 7, Symbol: "RELIANCE", CompanyName: "Reliance Industries"}, nil
	}
	return nil, &metadata.NotFoundError{Entity: "stock", Key: symbol}
}

type stubHoldingsFetcher struct {
	holdings []upstoxportfolio.Holding
	quotes   map[string]float64
}

func (f stubHoldingsFetcher) FetchHoldings(context.Context) ([]upstoxportfolio.Holding, error) {
	return f.holdings, nil
}

func (f stubHoldingsFetcher) FetchQuotes(context.Context, []string) (map[string]float64, error) {
	return f.quotes, nil
}

func TestPortfolioHandlers(t *testing.T) {
	price := 120.0
	buyDate := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	store := &stubPortfolioStore{
		holdings: []portfoliostore.Holding{{
			ID: 1, StockID: 7, Symbol: "RELIANCE", CompanyName: "Reliance Industries",
			Quantity: 10, BuyPrice: 100, BoughtAt: &buyDate, Source: "manual", CurrentPrice: &price,
		}},
	}
	fetcher := stubHoldingsFetcher{holdings: []upstoxportfolio.Holding{
		{Symbol: "RELIANCE", Quantity: 5, AveragePrice: 2500, LastPrice: 2600},
		{Symbol: "UNKNOWN", Quantity: 2, AveragePrice: 10},
	}}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := httpx.NewRouter(
		logger, nil,
		httpx.WithBackfill(stubPortfolioStocks{}, nil, nil),
		httpx.WithPortfolio(store, fetcher),
	)

	// Add holding: rejected when quantity <= 0, created when valid.
	badBody, _ := json.Marshal(map[string]any{"symbol": "RELIANCE", "quantity": 0, "buy_price": 100})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/portfolio/holdings", bytes.NewReader(badBody)))
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)

	goodBody, _ := json.Marshal(map[string]any{"symbol": "reliance", "quantity": 10, "buy_price": 100, "bought_at": "2026-01-05"})
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/portfolio/holdings", bytes.NewReader(goodBody)))
	require.Equal(t, http.StatusCreated, rec.Code)
	require.Len(t, store.added, 1)
	require.Equal(t, int64(7), store.added[0].StockID)
	require.Equal(t, "manual", store.added[0].Source)

	// Unknown symbol -> 404.
	missingBody, _ := json.Marshal(map[string]any{"symbol": "NOPE", "quantity": 1, "buy_price": 1})
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/portfolio/holdings", bytes.NewReader(missingBody)))
	require.Equal(t, http.StatusNotFound, rec.Code)

	// List computes invested, current value, P&L and totals.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/portfolio/holdings", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var listResp struct {
		Holdings []struct {
			Invested   float64 `json:"invested"`
			CurrentVal float64 `json:"current_value"`
			Pnl        float64 `json:"pnl"`
			PnlPct     float64 `json:"pnl_pct"`
		} `json:"holdings"`
		Totals struct {
			Invested     float64 `json:"invested"`
			CurrentValue float64 `json:"current_value"`
			Pnl          float64 `json:"pnl"`
			PnlPct       float64 `json:"pnl_pct"`
		} `json:"totals"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listResp))
	require.Len(t, listResp.Holdings, 1)
	require.InDelta(t, 1000, listResp.Holdings[0].Invested, 0.001)
	require.InDelta(t, 1200, listResp.Holdings[0].CurrentVal, 0.001)
	require.InDelta(t, 200, listResp.Holdings[0].Pnl, 0.001)
	require.InDelta(t, 20, listResp.Holdings[0].PnlPct, 0.001)
	require.InDelta(t, 1200, listResp.Totals.CurrentValue, 0.001)
	require.InDelta(t, 200, listResp.Totals.Pnl, 0.001)

	// Import maps matching symbols, skips unknown ones, tags source as upstox.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/portfolio/import-upstox", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var importResp struct {
		Imported int `json:"imported"`
		Skipped  int `json:"skipped"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &importResp))
	require.Equal(t, 1, importResp.Imported)
	require.Equal(t, 1, importResp.Skipped)
	require.Len(t, store.replaced, 1)
	require.Equal(t, "upstox", store.replaced[0].Source)
	require.InDelta(t, 2500, store.replaced[0].BuyPrice, 0.001)
	require.Nil(t, store.replaced[0].BoughtAt)
	require.NotNil(t, store.replaced[0].LastPrice)
	require.InDelta(t, 2600, *store.replaced[0].LastPrice, 0.001)

	// Delete: existing -> 204, missing -> 404.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/v1/portfolio/holdings/42", nil))
	require.Equal(t, http.StatusNoContent, rec.Code)
	require.Equal(t, []int64{42}, store.deleted)

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/v1/portfolio/holdings/999", nil))
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestPortfolioListFetchesTodayCloseForMissingPrice(t *testing.T) {
	store := &stubPortfolioStore{
		holdings: []portfoliostore.Holding{{
			ID: 1, StockID: 7, Symbol: "RELIANCE", CompanyName: "Reliance Industries",
			InstrumentKey: "NSE_EQ|INE002A01018", Quantity: 2, BuyPrice: 100, Source: "manual",
		}},
	}
	fetcher := stubHoldingsFetcher{quotes: map[string]float64{"NSE_EQ|INE002A01018": 50}}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := httpx.NewRouter(
		logger, nil,
		httpx.WithBackfill(stubPortfolioStocks{}, nil, nil),
		httpx.WithPortfolio(store, fetcher),
	)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/portfolio/holdings", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Holdings []struct {
			CurrentPrice *float64 `json:"current_price"`
			Pnl          *float64 `json:"pnl"`
		} `json:"holdings"`
		Totals struct {
			CurrentValue float64 `json:"current_value"`
		} `json:"totals"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Len(t, resp.Holdings, 1)
	require.NotNil(t, resp.Holdings[0].CurrentPrice)
	require.InDelta(t, 50, *resp.Holdings[0].CurrentPrice, 0.001)
	require.NotNil(t, resp.Holdings[0].Pnl)
	require.InDelta(t, -100, *resp.Holdings[0].Pnl, 0.001)
	require.InDelta(t, 100, resp.Totals.CurrentValue, 0.001)
}
