package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/strategy-street/api/internal/store/metadata"
	portfoliostore "github.com/strategy-street/api/internal/store/portfolio"
	upstoxportfolio "github.com/strategy-street/api/internal/upstox/portfolio"
)

// UpstoxHoldingsFetcher fetches long-term holdings from Upstox.
type UpstoxHoldingsFetcher interface {
	FetchHoldings(ctx context.Context) ([]upstoxportfolio.Holding, error)
}

// UpstoxQuoteFetcher fetches latest close quotes keyed by instrument key.
type UpstoxQuoteFetcher interface {
	FetchQuotes(ctx context.Context, instrumentKeys []string) (map[string]float64, error)
}

// PortfolioHandler serves /api/v1/portfolio endpoints.
type PortfolioHandler struct {
	store   portfoliostore.Store
	stocks  StockLookup
	fetcher UpstoxHoldingsFetcher
	logger  *slog.Logger
}

// NewPortfolioHandler constructs a PortfolioHandler.
func NewPortfolioHandler(
	store portfoliostore.Store,
	stocks StockLookup,
	fetcher UpstoxHoldingsFetcher,
	logger *slog.Logger,
) *PortfolioHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &PortfolioHandler{store: store, stocks: stocks, fetcher: fetcher, logger: logger}
}

type portfolioRow struct {
	portfoliostore.Holding
	Invested     float64  `json:"invested"`
	CurrentValue *float64 `json:"current_value"`
	Pnl          *float64 `json:"pnl"`
	PnlPct       *float64 `json:"pnl_pct"`
}

type portfolioTotals struct {
	Invested     float64 `json:"invested"`
	CurrentValue float64 `json:"current_value"`
	Pnl          float64 `json:"pnl"`
	PnlPct       float64 `json:"pnl_pct"`
}

type addHoldingRequest struct {
	Symbol   string  `json:"symbol"`
	Quantity float64 `json:"quantity"`
	BuyPrice float64 `json:"buy_price"`
	BoughtAt string  `json:"bought_at"`
}

func (h *PortfolioHandler) ensureReady(w http.ResponseWriter, r *http.Request) bool {
	if h.store == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "portfolio_not_configured", "portfolio store is not configured", nil)
		return false
	}
	return true
}

// ListHoldings handles GET /api/v1/portfolio/holdings.
func (h *PortfolioHandler) ListHoldings(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	holdings, err := h.store.List(r.Context(), UserIDFromContext(r.Context()))
	if err != nil {
		h.logger.Error("list portfolio holdings failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "portfolio_list_failed", "failed to list holdings", nil)
		return
	}
	h.fillMissingPrices(r.Context(), holdings)

	rows := make([]portfolioRow, 0, len(holdings))
	var totalInvested, totalValue, pricedInvested float64
	for _, holding := range holdings {
		invested := holding.Quantity * holding.BuyPrice
		row := portfolioRow{Holding: holding, Invested: invested}
		totalInvested += invested
		if holding.CurrentPrice != nil {
			value := holding.Quantity * *holding.CurrentPrice
			pnl := value - invested
			pnlPct := 0.0
			if invested > 0 {
				pnlPct = pnl / invested * 100
			}
			row.CurrentValue = &value
			row.Pnl = &pnl
			row.PnlPct = &pnlPct
			totalValue += value
			pricedInvested += invested
		}
		rows = append(rows, row)
	}
	totals := portfolioTotals{Invested: totalInvested, CurrentValue: totalValue, Pnl: totalValue - pricedInvested}
	if pricedInvested > 0 {
		totals.PnlPct = totals.Pnl / pricedInvested * 100
	}

	_ = WriteJSON(w, http.StatusOK, map[string]any{"holdings": rows, "totals": totals})
}

// fillMissingPrices fetches today's close from Upstox for holdings with no stored or candle price.
func (h *PortfolioHandler) fillMissingPrices(ctx context.Context, holdings []portfoliostore.Holding) {
	quotes, ok := h.fetcher.(UpstoxQuoteFetcher)
	if !ok {
		return
	}
	keys := make([]string, 0)
	seen := make(map[string]struct{})
	for _, holding := range holdings {
		if holding.CurrentPrice != nil || holding.InstrumentKey == "" {
			continue
		}
		if _, dup := seen[holding.InstrumentKey]; !dup {
			seen[holding.InstrumentKey] = struct{}{}
			keys = append(keys, holding.InstrumentKey)
		}
	}
	if len(keys) == 0 {
		return
	}
	prices, err := quotes.FetchQuotes(ctx, keys)
	if err != nil {
		h.logger.Warn("fetch fallback quotes failed", slog.String("error", err.Error()))
		return
	}
	for i := range holdings {
		if holdings[i].CurrentPrice != nil {
			continue
		}
		if price, found := prices[holdings[i].InstrumentKey]; found && price > 0 {
			p := price
			holdings[i].CurrentPrice = &p
		}
	}
}

// AddHolding handles POST /api/v1/portfolio/holdings.
func (h *PortfolioHandler) AddHolding(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	var req addHoldingRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_json", "invalid JSON request body", nil)
		return
	}
	symbol := strings.ToUpper(strings.TrimSpace(req.Symbol))
	if symbol == "" {
		WriteError(w, r, http.StatusUnprocessableEntity, "invalid_symbol", "symbol is required", nil)
		return
	}
	if math.IsNaN(req.Quantity) || math.IsInf(req.Quantity, 0) || req.Quantity <= 0 {
		WriteError(w, r, http.StatusUnprocessableEntity, "invalid_quantity", "quantity must be greater than 0", nil)
		return
	}
	if math.IsNaN(req.BuyPrice) || math.IsInf(req.BuyPrice, 0) || req.BuyPrice <= 0 {
		WriteError(w, r, http.StatusUnprocessableEntity, "invalid_buy_price", "buy_price must be greater than 0", nil)
		return
	}
	boughtAt := metadata.ISTDate(time.Now())
	if raw := strings.TrimSpace(req.BoughtAt); raw != "" {
		parsed, err := time.ParseInLocation("2006-01-02", raw, metadata.LocationIST)
		if err != nil {
			WriteError(w, r, http.StatusUnprocessableEntity, "invalid_bought_at", "bought_at must be YYYY-MM-DD", nil)
			return
		}
		if parsed.After(boughtAt) {
			WriteError(w, r, http.StatusUnprocessableEntity, "invalid_bought_at", "bought_at cannot be in the future", nil)
			return
		}
		boughtAt = parsed
	}
	if h.stocks == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "stocks_not_configured", "stock lookup is not configured", nil)
		return
	}
	stock, err := h.stocks.GetStockBySymbol(r.Context(), symbol)
	if err != nil {
		if errors.Is(err, metadata.ErrNotFound) {
			WriteError(w, r, http.StatusNotFound, "stock_not_found", "stock symbol not found", map[string]string{"symbol": symbol})
			return
		}
		h.logger.Error("stock lookup for holding failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "stock_lookup_failed", "failed to look up stock", nil)
		return
	}

	created, err := h.store.Add(r.Context(), UserIDFromContext(r.Context()), portfoliostore.AddInput{
		StockID:  stock.ID,
		Quantity: req.Quantity,
		BuyPrice: req.BuyPrice,
		BoughtAt: &boughtAt,
		Source:   "manual",
	})
	if err != nil {
		h.logger.Error("add portfolio holding failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "portfolio_add_failed", "failed to add holding", nil)
		return
	}
	created.Symbol = stock.Symbol
	created.CompanyName = stock.CompanyName
	_ = WriteJSON(w, http.StatusCreated, created)
}

// DeleteHolding handles DELETE /api/v1/portfolio/holdings/{id}.
func (h *PortfolioHandler) DeleteHolding(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		WriteError(w, r, http.StatusBadRequest, "invalid_id", "holding id must be a positive integer", nil)
		return
	}
	if err := h.store.Delete(r.Context(), UserIDFromContext(r.Context()), id); err != nil {
		if errors.Is(err, portfoliostore.ErrNotFound) {
			WriteError(w, r, http.StatusNotFound, "holding_not_found", "holding not found", nil)
			return
		}
		h.logger.Error("delete portfolio holding failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "portfolio_delete_failed", "failed to delete holding", nil)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ImportUpstox handles POST /api/v1/portfolio/import-upstox.
func (h *PortfolioHandler) ImportUpstox(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	if h.fetcher == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "upstox_not_configured", "upstox portfolio access is not configured", nil)
		return
	}
	if h.stocks == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "stocks_not_configured", "stock lookup is not configured", nil)
		return
	}
	fetched, err := h.fetcher.FetchHoldings(r.Context())
	if err != nil {
		switch {
		case errors.Is(err, upstoxportfolio.ErrNotConfigured):
			WriteError(w, r, http.StatusServiceUnavailable, "upstox_not_configured", "upstox portfolio access is not configured", nil)
		case errors.Is(err, upstoxportfolio.ErrUnauthorized):
			WriteError(w, r, http.StatusServiceUnavailable, "upstox_auth_required", "upstox authentication required", map[string]string{
				"login_url": DefaultUpstoxLoginPath,
			})
		default:
			h.logger.Warn("fetch upstox holdings failed", slog.String("error", err.Error()))
			WriteError(w, r, http.StatusBadGateway, "upstox_fetch_failed", "failed to fetch holdings from upstox", nil)
		}
		return
	}

	inputs := make([]portfoliostore.AddInput, 0, len(fetched))
	skipped := 0
	for _, f := range fetched {
		symbol := strings.ToUpper(strings.TrimSpace(f.Symbol))
		if symbol == "" || f.Quantity <= 0 || f.AveragePrice <= 0 {
			skipped++
			continue
		}
		stock, lookupErr := h.stocks.GetStockBySymbol(r.Context(), symbol)
		if lookupErr != nil {
			if !errors.Is(lookupErr, metadata.ErrNotFound) {
				h.logger.Warn("stock lookup during upstox import failed", slog.String("symbol", symbol), slog.String("error", lookupErr.Error()))
			}
			skipped++
			continue
		}
		var lastPrice *float64
		if f.LastPrice > 0 {
			lastPrice = &f.LastPrice
		}
		inputs = append(inputs, portfoliostore.AddInput{
			StockID:   stock.ID,
			Quantity:  f.Quantity,
			BuyPrice:  f.AveragePrice,
			LastPrice: lastPrice,
			Source:    "upstox", // no purchase date from Upstox: BoughtAt stays NULL
		})
	}

	imported, err := h.store.ReplaceBySource(r.Context(), UserIDFromContext(r.Context()), "upstox", inputs)
	if err != nil {
		h.logger.Error("replace upstox holdings failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "portfolio_import_failed", "failed to save imported holdings", nil)
		return
	}
	_ = WriteJSON(w, http.StatusOK, map[string]int{"imported": imported, "skipped": skipped})
}
