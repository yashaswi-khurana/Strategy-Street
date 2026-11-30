package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/strategy-street/api/internal/backtest"
	"github.com/strategy-street/api/internal/store/backtests"
)

// BacktestService defines the orchestration operations exposed by HTTP handlers.
type BacktestService interface {
	StartRun(ctx context.Context, req backtest.StartRunRequest) (*backtest.StartRunResponse, error)
	GetRun(ctx context.Context, runID string) (*backtest.RunStatusResponse, error)
	ListRuns(ctx context.Context, filter backtests.ListFilter) ([]*backtests.Run, error)
	CancelRun(ctx context.Context, runID string) (*backtests.Run, error)
	DeleteRun(ctx context.Context, runID string) error
}

// BacktestHandler serves /api/v1/backtests endpoints.
type BacktestHandler struct {
	svc    BacktestService
	logger *slog.Logger
}

// NewBacktestHandler constructs a BacktestHandler.
func NewBacktestHandler(svc BacktestService, logger *slog.Logger) *BacktestHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &BacktestHandler{svc: svc, logger: logger}
}

func (h *BacktestHandler) ensureReady(w http.ResponseWriter, r *http.Request) bool {
	if h.svc == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "service_unavailable", "backtest orchestration service is not configured", nil)
		return false
	}
	return true
}

// StartRun handles POST /api/v1/backtests/run.
func (h *BacktestHandler) StartRun(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	var req backtest.StartRunRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_json", "invalid JSON request body", nil)
		return
	}
	req.UserID = UserIDFromContext(r.Context())

	resp, err := h.svc.StartRun(r.Context(), req)
	if err != nil {
		var covErr *backtest.InsufficientCoverageError
		switch {
		case errors.As(err, &covErr):
			WriteError(w, r, http.StatusUnprocessableEntity, "insufficient_coverage", covErr.Error(), covErr)
		case errors.Is(err, backtest.ErrInvalidRequest):
			WriteError(w, r, http.StatusBadRequest, "invalid_request", err.Error(), nil)
		case errors.Is(err, backtest.ErrVersionNotFound):
			WriteError(w, r, http.StatusNotFound, "not_found", err.Error(), nil)
		case errors.Is(err, backtest.ErrEmptyUniverse):
			WriteError(w, r, http.StatusUnprocessableEntity, "empty_universe", err.Error(), nil)
		default:
			h.logger.Error("failed to start backtest run", slog.String("error", err.Error()))
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "failed to start backtest run", nil)
		}
		return
	}

	statusCode := http.StatusAccepted
	if resp.Reused {
		statusCode = http.StatusOK
	}
	_ = WriteJSON(w, statusCode, resp)
}

// GetRun handles GET /api/v1/backtests/{run_id}.
func (h *BacktestHandler) GetRun(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	runID := strings.TrimSpace(chi.URLParam(r, "run_id"))
	if _, err := uuid.Parse(runID); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_id", "run_id must be a valid UUID", nil)
		return
	}

	run, err := h.svc.GetRun(r.Context(), runID)
	if err != nil {
		if errors.Is(err, backtests.ErrNotFound) {
			WriteError(w, r, http.StatusNotFound, "not_found", "backtest run not found", nil)
			return
		}
		h.logger.Error("failed to get backtest run", slog.String("run_id", runID), slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "failed to fetch backtest run", nil)
		return
	}
	_ = WriteJSON(w, http.StatusOK, run)
}

// CancelRun handles POST /api/v1/backtests/{run_id}/cancel.
func (h *BacktestHandler) CancelRun(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	runID := strings.TrimSpace(chi.URLParam(r, "run_id"))
	if _, err := uuid.Parse(runID); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_id", "run_id must be a valid UUID", nil)
		return
	}

	run, err := h.svc.CancelRun(r.Context(), runID)
	if err != nil {
		if errors.Is(err, backtests.ErrNotFound) {
			WriteError(w, r, http.StatusNotFound, "not_found", "backtest run not found", nil)
			return
		}
		h.logger.Error("failed to cancel backtest run", slog.String("run_id", runID), slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "failed to cancel backtest run", nil)
		return
	}
	_ = WriteJSON(w, http.StatusOK, run)
}

// ListRuns handles GET /api/v1/backtests.
func (h *BacktestHandler) ListRuns(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	q := r.URL.Query()
	filter := backtests.ListFilter{
		StrategyVersionID: strings.TrimSpace(q.Get("strategy_version_id")),
		Status:            backtests.Status(strings.TrimSpace(q.Get("status"))),
	}
	if filter.StrategyVersionID != "" {
		if _, err := uuid.Parse(filter.StrategyVersionID); err != nil {
			WriteError(w, r, http.StatusBadRequest, "invalid_id", "strategy_version_id must be a valid UUID", nil)
			return
		}
	}
	if l := strings.TrimSpace(q.Get("limit")); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 1 {
			WriteError(w, r, http.StatusBadRequest, "invalid_limit", "limit must be a positive integer", nil)
			return
		}
		filter.Limit = n
	}
	if o := strings.TrimSpace(q.Get("offset")); o != "" {
		n, err := strconv.Atoi(o)
		if err != nil || n < 0 {
			WriteError(w, r, http.StatusBadRequest, "invalid_offset", "offset must be a non-negative integer", nil)
			return
		}
		filter.Offset = n
	}

	runs, err := h.svc.ListRuns(r.Context(), filter)
	if err != nil {
		h.logger.Error("failed to list backtest runs", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "failed to list backtest runs", nil)
		return
	}
	_ = WriteJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

// DeleteRun handles DELETE /api/v1/backtests/{run_id}.
func (h *BacktestHandler) DeleteRun(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	runID := strings.TrimSpace(chi.URLParam(r, "run_id"))
	if _, err := uuid.Parse(runID); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_id", "run_id must be a valid UUID", nil)
		return
	}

	if err := h.svc.DeleteRun(r.Context(), runID); err != nil {
		if errors.Is(err, backtests.ErrNotFound) {
			WriteError(w, r, http.StatusNotFound, "not_found", "backtest run not found", nil)
			return
		}
		h.logger.Error("failed to delete backtest run", slog.String("run_id", runID), slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "failed to delete backtest run", nil)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
