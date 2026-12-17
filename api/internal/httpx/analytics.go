package httpx

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/strategy-street/api/internal/analytics"
	"github.com/strategy-street/api/internal/analytics/scoring"
)

// AnalyticsHandler serves /api/v1/analytics endpoints.
type AnalyticsHandler struct {
	store  analytics.Store
	cfg    scoring.Config
	logger *slog.Logger
}

// NewAnalyticsHandler constructs an AnalyticsHandler.
func NewAnalyticsHandler(store analytics.Store, cfg scoring.Config, logger *slog.Logger) *AnalyticsHandler {
	if cfg.MinTradesFloor <= 0 {
		cfg = scoring.DefaultConfig()
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &AnalyticsHandler{store: store, cfg: cfg, logger: logger}
}

func (h *AnalyticsHandler) ensureReady(w http.ResponseWriter, r *http.Request) bool {
	if h.store == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "service_unavailable", "analytics store is not configured", nil)
		return false
	}
	return true
}

// GetSectorLeaderboard handles GET /api/v1/analytics/sectors/{strategy_id}?timeframe=&run_id=.
func (h *AnalyticsHandler) GetSectorLeaderboard(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	strategyID := strings.TrimSpace(chi.URLParam(r, "strategy_id"))
	if _, err := uuid.Parse(strategyID); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_id", "strategy_id must be a valid UUID", nil)
		return
	}
	q := r.URL.Query()
	tf := strings.TrimSpace(q.Get("timeframe"))
	runID := strings.TrimSpace(q.Get("run_id"))
	if runID != "" {
		if _, err := uuid.Parse(runID); err != nil {
			WriteError(w, r, http.StatusBadRequest, "invalid_id", "run_id must be a valid UUID", nil)
			return
		}
	}

	resp, err := h.store.GetSectorLeaderboard(r.Context(), strategyID, tf, runID)
	if err != nil {
		if errors.Is(err, analytics.ErrNotFound) {
			WriteError(w, r, http.StatusNotFound, "not_found", "no finalised backtest run found for strategy", nil)
			return
		}
		h.logger.Error("failed to get sector leaderboard", slog.String("strategy_id", strategyID), slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "failed to fetch sector leaderboard", nil)
		return
	}
	_ = WriteJSON(w, http.StatusOK, resp)
}

// GetBestStrategies handles GET /api/v1/analytics/stocks/{symbol}/best-strategies?timeframe=&limit=.
func (h *AnalyticsHandler) GetBestStrategies(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	symbol := strings.TrimSpace(decodedURLParam(r, "symbol"))
	if symbol == "" {
		WriteError(w, r, http.StatusBadRequest, "invalid_symbol", "symbol is required", nil)
		return
	}
	q := r.URL.Query()
	tf := strings.TrimSpace(q.Get("timeframe"))
	if tf == "" {
		WriteError(w, r, http.StatusBadRequest, "invalid_timeframe", "timeframe query parameter is required", nil)
		return
	}
	limit := 20
	if l := strings.TrimSpace(q.Get("limit")); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 1 {
			WriteError(w, r, http.StatusBadRequest, "invalid_limit", "limit must be a positive integer", nil)
			return
		}
		limit = n
	}

	resp, err := h.store.GetBestStrategies(r.Context(), symbol, tf, limit)
	if err != nil {
		switch {
		case errors.Is(err, analytics.ErrInvalidInput):
			WriteError(w, r, http.StatusBadRequest, "invalid_query", err.Error(), nil)
		case errors.Is(err, analytics.ErrNotFound):
			WriteError(w, r, http.StatusNotFound, "not_found", "stock symbol not found", nil)
		default:
			h.logger.Error("failed to get best strategies", slog.String("symbol", symbol), slog.String("error", err.Error()))
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "failed to fetch best strategies", nil)
		}
		return
	}
	_ = WriteJSON(w, http.StatusOK, resp)
}

// GetScoringConfig handles GET /api/v1/analytics/scoring-config.
func (h *AnalyticsHandler) GetScoringConfig(w http.ResponseWriter, r *http.Request) {
	_ = WriteJSON(w, http.StatusOK, h.cfg)
}
