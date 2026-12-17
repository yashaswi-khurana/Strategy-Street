package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/strategy-street/api/internal/blob"
	"github.com/strategy-street/api/internal/store/backtestresults"
)

const defaultArtifactPresignTTL = 5 * time.Minute

// MetricRecorder persists a job's stock metrics (and advances counters on success).
type MetricRecorder interface {
	RecordJobMetric(ctx context.Context, m *backtestresults.StockMetric) error
}

// SymbolResultResponse wraps a StockMetric with short-TTL presigned artifact URLs.
type SymbolResultResponse struct {
	*backtestresults.StockMetric
	Trades            []json.RawMessage `json:"trades,omitempty"`
	EquityCurve       []json.RawMessage `json:"equity_curve,omitempty"`
	TradesURL         string            `json:"trades_url,omitempty"`
	EquityURL         string            `json:"equity_url,omitempty"`
	ArtifactExpiresAt *time.Time        `json:"artifact_expires_at,omitempty"`
}

// BacktestResultsHandler serves /api/v1/backtests/{run_id}/results, /summary, /compare, and artifacts.
type BacktestResultsHandler struct {
	results    backtestresults.Store
	recorder   MetricRecorder
	blobs      blob.Storage
	presignTTL time.Duration
	logger     *slog.Logger
}

// NewBacktestResultsHandler constructs a BacktestResultsHandler.
func NewBacktestResultsHandler(
	results backtestresults.Store,
	recorder MetricRecorder,
	blobs blob.Storage,
	logger *slog.Logger,
) *BacktestResultsHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &BacktestResultsHandler{
		results:    results,
		recorder:   recorder,
		blobs:      blobs,
		presignTTL: defaultArtifactPresignTTL,
		logger:     logger,
	}
}

func (h *BacktestResultsHandler) ensureReady(w http.ResponseWriter, r *http.Request) bool {
	if h.results == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "service_unavailable", "backtest results store is not configured", nil)
		return false
	}
	return true
}

// ListResults handles GET /api/v1/backtests/{run_id}/results.
func (h *BacktestResultsHandler) ListResults(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	runID := strings.TrimSpace(chi.URLParam(r, "run_id"))
	if _, err := uuid.Parse(runID); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_id", "run_id must be a valid UUID", nil)
		return
	}

	q := r.URL.Query()
	query := backtestresults.ListQuery{
		Sort:   strings.TrimSpace(q.Get("sort")),
		Order:  strings.TrimSpace(q.Get("order")),
		Cursor: strings.TrimSpace(q.Get("cursor")),
	}
	if l := strings.TrimSpace(q.Get("limit")); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 1 {
			WriteError(w, r, http.StatusBadRequest, "invalid_limit", "limit must be a positive integer", nil)
			return
		}
		query.Limit = n
	}

	page, err := h.results.ListResults(r.Context(), runID, query)
	if err != nil {
		if errors.Is(err, backtestresults.ErrInvalidSort) || errors.Is(err, backtestresults.ErrInvalidInput) {
			WriteError(w, r, http.StatusBadRequest, "invalid_query", err.Error(), nil)
			return
		}
		h.logger.Error("failed to list backtest results", slog.String("run_id", runID), slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "failed to list backtest results", nil)
		return
	}
	_ = WriteJSON(w, http.StatusOK, page)
}

// GetResultBySymbol handles GET /api/v1/backtests/{run_id}/results/{symbol}.
func (h *BacktestResultsHandler) GetResultBySymbol(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	runID := strings.TrimSpace(chi.URLParam(r, "run_id"))
	if _, err := uuid.Parse(runID); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_id", "run_id must be a valid UUID", nil)
		return
	}
	symbol := strings.TrimSpace(decodedURLParam(r, "symbol"))
	if symbol == "" {
		WriteError(w, r, http.StatusBadRequest, "invalid_symbol", "symbol is required", nil)
		return
	}

	m, err := h.results.GetResultBySymbol(r.Context(), runID, symbol)
	if err != nil {
		if errors.Is(err, backtestresults.ErrNotFound) {
			WriteError(w, r, http.StatusNotFound, "not_found", "backtest result not found", nil)
			return
		}
		h.logger.Error("failed to get symbol result", slog.String("run_id", runID), slog.String("symbol", symbol), slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "failed to fetch symbol result", nil)
		return
	}

	resp := &SymbolResultResponse{StockMetric: m}
	if m.TradesURI != "" {
		resp.Trades, resp.EquityCurve = readLocalTradesArtifact(m.TradesURI)
	}
	if h.blobs != nil {
		if m.TradesURI != "" {
			if u, exp, err := h.blobs.PresignGet(r.Context(), m.TradesURI, h.presignTTL); err == nil {
				resp.TradesURL = u
				resp.ArtifactExpiresAt = &exp
			}
		}
		if m.EquityURI != "" {
			if u, exp, err := h.blobs.PresignGet(r.Context(), m.EquityURI, h.presignTTL); err == nil {
				resp.EquityURL = u
				if resp.ArtifactExpiresAt == nil {
					resp.ArtifactExpiresAt = &exp
				}
			}
		}
	}
	_ = WriteJSON(w, http.StatusOK, resp)
}

func readLocalTradesArtifact(uri string) ([]json.RawMessage, []json.RawMessage) {
	if !strings.HasPrefix(uri, "file://") {
		return nil, nil
	}
	rawPath, err := url.PathUnescape(strings.TrimPrefix(uri, "file://"))
	if err != nil {
		return nil, nil
	}
	clean := filepath.Clean(rawPath)
	if !strings.HasPrefix(clean, "/tmp/strategy-street-artifacts/") {
		return nil, nil
	}
	data, err := os.ReadFile(clean)
	if err != nil {
		return nil, nil
	}
	var payload struct {
		Trades []json.RawMessage `json:"trades"`
		Equity []json.RawMessage `json:"equity"`
	}
	if err := json.Unmarshal(data, &payload); err == nil {
		return payload.Trades, payload.Equity
	}
	var list []json.RawMessage
	if err := json.Unmarshal(data, &list); err == nil {
		return list, nil
	}
	return nil, nil
}

// GetSummary handles GET /api/v1/backtests/{run_id}/summary.
func (h *BacktestResultsHandler) GetSummary(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	runID := strings.TrimSpace(chi.URLParam(r, "run_id"))
	if _, err := uuid.Parse(runID); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_id", "run_id must be a valid UUID", nil)
		return
	}

	summary, err := h.results.GetSummary(r.Context(), runID)
	if err != nil {
		if errors.Is(err, backtestresults.ErrNotFound) {
			WriteError(w, r, http.StatusNotFound, "not_found", "backtest run not found", nil)
			return
		}
		h.logger.Error("failed to get backtest summary", slog.String("run_id", runID), slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "failed to fetch backtest summary", nil)
		return
	}
	_ = WriteJSON(w, http.StatusOK, summary)
}

// CompareRuns handles GET /api/v1/backtests/compare?run_ids=a,b,c.
func (h *BacktestResultsHandler) CompareRuns(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("run_ids"))
	if raw == "" {
		WriteError(w, r, http.StatusBadRequest, "invalid_run_ids", "run_ids query parameter is required", nil)
		return
	}
	parts := strings.Split(raw, ",")
	runIDs := make([]string, 0, len(parts))
	for _, p := range parts {
		id := strings.TrimSpace(p)
		if id == "" {
			continue
		}
		if _, err := uuid.Parse(id); err != nil {
			WriteError(w, r, http.StatusBadRequest, "invalid_id", "all run_ids must be valid UUIDs", nil)
			return
		}
		runIDs = append(runIDs, id)
	}
	if len(runIDs) == 0 {
		WriteError(w, r, http.StatusBadRequest, "invalid_run_ids", "at least one valid run_id is required", nil)
		return
	}

	res, err := h.results.CompareRuns(r.Context(), runIDs)
	if err != nil {
		if errors.Is(err, backtestresults.ErrInvalidInput) {
			WriteError(w, r, http.StatusBadRequest, "invalid_query", err.Error(), nil)
			return
		}
		h.logger.Error("failed to compare runs", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "failed to compare runs", nil)
		return
	}
	_ = WriteJSON(w, http.StatusOK, res)
}

// UpsertMetric handles POST /internal/runs/{run_id}/metrics for worker metric callbacks.
func (h *BacktestResultsHandler) UpsertMetric(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	runID := strings.TrimSpace(chi.URLParam(r, "run_id"))
	if _, err := uuid.Parse(runID); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_id", "run_id must be a valid UUID", nil)
		return
	}

	var m backtestresults.StockMetric
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&m); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_json", "invalid JSON request body", nil)
		return
	}
	m.BacktestRunID = runID

	var err error
	if h.recorder != nil {
		err = h.recorder.RecordJobMetric(r.Context(), &m)
	} else {
		err = h.results.UpsertStockMetric(r.Context(), &m)
	}
	if err != nil {
		switch {
		case errors.Is(err, backtestresults.ErrInvalidInput):
			WriteError(w, r, http.StatusBadRequest, "invalid_request", err.Error(), nil)
		case errors.Is(err, backtestresults.ErrNotFound):
			WriteError(w, r, http.StatusNotFound, "not_found", "backtest run not found", nil)
		case errors.Is(err, backtestresults.ErrRunFinalised):
			WriteError(w, r, http.StatusConflict, "run_finalised", err.Error(), nil)
		default:
			h.logger.Error("failed to upsert metric", slog.String("run_id", runID), slog.String("error", err.Error()))
			WriteError(w, r, http.StatusInternalServerError, "internal_error", "failed to persist metric", nil)
		}
		return
	}
	_ = WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// DownloadArtifact handles GET /api/v1/artifacts?key=...&expires=...&sig=...
func (h *BacktestResultsHandler) DownloadArtifact(w http.ResponseWriter, r *http.Request) {
	if h.blobs == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "service_unavailable", "artifact storage is not configured", nil)
		return
	}
	q := r.URL.Query()
	key := strings.TrimSpace(q.Get("key"))
	sig := strings.TrimSpace(q.Get("sig"))
	exp, err := strconv.ParseInt(strings.TrimSpace(q.Get("expires")), 10, 64)
	if key == "" || sig == "" || err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_artifact_request", "key, expires, and sig are required", nil)
		return
	}
	if err := h.blobs.VerifyPresigned(key, exp, sig); err != nil {
		WriteError(w, r, http.StatusForbidden, "invalid_or_expired_signature", err.Error(), nil)
		return
	}

	rc, ct, err := h.blobs.Open(r.Context(), key)
	if err != nil {
		if errors.Is(err, blob.ErrNotFound) {
			WriteError(w, r, http.StatusNotFound, "not_found", "artifact not found", nil)
			return
		}
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "failed to open artifact", nil)
		return
	}
	defer rc.Close()

	w.Header().Set("Content-Type", ct)
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
}
