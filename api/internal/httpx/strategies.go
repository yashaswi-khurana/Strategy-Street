package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/strategy-street/api/internal/store/strategies"
)

const (
	defaultDevUserID = "dev-user"
	maxParamKeys     = 32
)

type userIDContextKey struct{}

// UserIDFromContext returns the authenticated user ID, falling back to dev-user.
func UserIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(userIDContextKey{}).(string); ok && v != "" {
		return v
	}
	return defaultDevUserID
}

// WithUserID attaches a user ID to the request context.
func WithUserID(ctx context.Context, userID string) context.Context {
	return context.WithValue(ctx, userIDContextKey{}, userID)
}

// DevAuthMiddleware extracts X-User-ID in development or defaults to "dev-user".
func DevAuthMiddleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			uid := strings.TrimSpace(r.Header.Get("X-User-ID"))
			if uid == "" {
				uid = defaultDevUserID
			}
			next.ServeHTTP(w, r.WithContext(WithUserID(r.Context(), uid)))
		})
	}
}

// DefaultStrategyTemplate matches SS-013 engine/sdk/template.py STRATEGY_TEMPLATE.
const DefaultStrategyTemplate = `from sdk.base_strategy import BaseStrategy
import pandas as pd
import pandas_ta as ta


class UserStrategy(BaseStrategy):

    # Optional tunable parameters
    params = {
        "ema_fast": 9,
        "ema_slow": 21,
        "rsi_period": 14
    }

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        """
        Input df columns:
        ['bucket_time', 'open', 'high', 'low', 'close', 'volume']

        Must return df with:
          - 'signal': 1 (BUY / LONG), -1 (SELL / EXIT / SHORT), 0 (HOLD)
          - Optional indicator columns to plot on the Angular chart
        """

        df["ema_fast"] = ta.ema(
            df["close"],
            length=self.params["ema_fast"]
        )

        df["ema_slow"] = ta.ema(
            df["close"],
            length=self.params["ema_slow"]
        )

        df["rsi"] = ta.rsi(
            df["close"],
            length=self.params["rsi_period"]
        )

        df["signal"] = 0

        buy_cond = (
            (df["ema_fast"] > df["ema_slow"]) &
            (df["ema_fast"].shift(1) <= df["ema_slow"].shift(1)) &
            (df["rsi"] > 50)
        )

        sell_cond = (
            (df["ema_fast"] < df["ema_slow"]) &
            (df["ema_fast"].shift(1) >= df["ema_slow"].shift(1))
        )

        df.loc[buy_cond, "signal"] = 1
        df.loc[sell_cond, "signal"] = -1

        # Specify which columns should be overlaid on the stock chart
        self.plot_overlays = ["ema_fast", "ema_slow"]
        self.plot_subcharts = ["rsi"]

        return df
`

type createStrategyRequest struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	PythonCode  string         `json:"python_code"`
	Parameters  map[string]any `json:"parameters"`
}

type createVersionRequest struct {
	PythonCode string         `json:"python_code"`
	Parameters map[string]any `json:"parameters"`
}

type updateStrategyRequest struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
}

type validateStrategyRequest struct {
	PythonCode string `json:"python_code"`
}

type createStrategyResponse struct {
	StrategyID    string       `json:"strategy_id"`
	VersionID     string       `json:"version_id"`
	VersionNumber int          `json:"version_number"`
	ASTHash       string       `json:"ast_hash"`
	Diagnostics   []Diagnostic `json:"diagnostics"`
}

type createVersionResponse struct {
	StrategyID    string       `json:"strategy_id"`
	VersionID     string       `json:"version_id"`
	VersionNumber int          `json:"version_number"`
	ASTHash       string       `json:"ast_hash"`
	Idempotent    bool         `json:"idempotent"`
	Diagnostics   []Diagnostic `json:"diagnostics"`
}

func validateParameters(params map[string]any) error {
	if len(params) > maxParamKeys {
		return errors.New("parameters must have at most 32 keys")
	}
	for k, v := range params {
		if strings.TrimSpace(k) == "" {
			return errors.New("parameter keys must be non-empty")
		}
		switch v.(type) {
		case float64, float32, int, int64, string, bool:
		default:
			return errors.New("parameter values must be number, string, or boolean")
		}
	}
	return nil
}

// StrategyHandler serves SS-021 Strategy CRUD and immutable versioning endpoints.
type StrategyHandler struct {
	store            strategies.Store
	validator        ValidatorClient
	indicatorsURL    string
	httpClient       *http.Client
	robustnessClient *http.Client
	logger           *slog.Logger
}

// NewStrategyHandler constructs a StrategyHandler.
func NewStrategyHandler(store strategies.Store, validator ValidatorClient, indicatorsURL string, logger *slog.Logger) *StrategyHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &StrategyHandler{
		store:         store,
		validator:     validator,
		indicatorsURL: strings.TrimRight(strings.TrimSpace(indicatorsURL), "/"),
		httpClient:    &http.Client{Timeout: 30 * time.Second},
		// Walk-forward sweeps are heavier than one overlay computation.
		robustnessClient: &http.Client{Timeout: 120 * time.Second},
		logger:           logger,
	}
}

func (h *StrategyHandler) requireConfigured(w http.ResponseWriter, r *http.Request) bool {
	if h.store == nil || h.validator == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "strategies_not_configured", "strategy service is not configured", nil)
		return false
	}
	return true
}

func (h *StrategyHandler) CreateStrategy(w http.ResponseWriter, r *http.Request) {
	if !h.requireConfigured(w, r) {
		return
	}
	var req createStrategyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_json", "invalid JSON request body", nil)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 120 {
		WriteError(w, r, http.StatusBadRequest, "invalid_name", "name must be 1..120 characters", nil)
		return
	}
	if strings.TrimSpace(req.PythonCode) == "" {
		WriteError(w, r, http.StatusBadRequest, "invalid_code", "python_code is required", nil)
		return
	}
	if req.Parameters == nil {
		req.Parameters = map[string]any{}
	}
	if err := validateParameters(req.Parameters); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_parameters", err.Error(), nil)
		return
	}

	valRes, err := h.validator.ValidateCode(r.Context(), req.PythonCode)
	if err != nil {
		h.logger.Error("validator failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "validation_error", "failed to validate strategy code", nil)
		return
	}
	if !valRes.Valid {
		WriteError(w, r, http.StatusUnprocessableEntity, "strategy_validation_failed", "strategy code failed AST validation", map[string]any{
			"rules_version": valRes.RulesVersion,
			"diagnostics":   valRes.Diagnostics,
		})
		return
	}

	diagBytes, _ := json.Marshal(valRes.Diagnostics)
	statsBytes, _ := json.Marshal(valRes.Stats)
	out, err := h.store.CreateStrategy(r.Context(), strategies.CreateStrategyInput{
		UserID:          UserIDFromContext(r.Context()),
		Name:            req.Name,
		Description:     req.Description,
		PythonCode:      req.PythonCode,
		Parameters:      req.Parameters,
		ASTHash:         valRes.ASTHash,
		RulesVersion:    valRes.RulesVersion,
		DiagnosticsJSON: diagBytes,
		StatsJSON:       statsBytes,
	})
	if err != nil {
		if errors.Is(err, strategies.ErrDuplicateStrategyName) {
			WriteError(w, r, http.StatusConflict, "duplicate_strategy_name", "strategy with this name already exists", nil)
			return
		}
		h.logger.Error("create strategy failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "strategy_create_failed", "failed to create strategy", nil)
		return
	}

	WriteJSON(w, http.StatusCreated, createStrategyResponse{
		StrategyID:    out.StrategyID,
		VersionID:     out.VersionID,
		VersionNumber: out.VersionNumber,
		ASTHash:       out.ASTHash,
		Diagnostics:   valRes.Diagnostics,
	})
}

func (h *StrategyHandler) CreateVersion(w http.ResponseWriter, r *http.Request) {
	if !h.requireConfigured(w, r) {
		return
	}
	strategyID := chi.URLParam(r, "id")
	var req createVersionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_json", "invalid JSON request body", nil)
		return
	}
	if strings.TrimSpace(req.PythonCode) == "" {
		WriteError(w, r, http.StatusBadRequest, "invalid_code", "python_code is required", nil)
		return
	}
	if req.Parameters == nil {
		req.Parameters = map[string]any{}
	}
	if err := validateParameters(req.Parameters); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_parameters", err.Error(), nil)
		return
	}

	valRes, err := h.validator.ValidateCode(r.Context(), req.PythonCode)
	if err != nil {
		h.logger.Error("validator failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "validation_error", "failed to validate strategy code", nil)
		return
	}
	if !valRes.Valid {
		WriteError(w, r, http.StatusUnprocessableEntity, "strategy_validation_failed", "strategy code failed AST validation", map[string]any{
			"rules_version": valRes.RulesVersion,
			"diagnostics":   valRes.Diagnostics,
		})
		return
	}

	diagBytes, _ := json.Marshal(valRes.Diagnostics)
	statsBytes, _ := json.Marshal(valRes.Stats)
	out, err := h.store.CreateVersion(r.Context(), strategies.CreateVersionInput{
		UserID:          UserIDFromContext(r.Context()),
		StrategyID:      strategyID,
		PythonCode:      req.PythonCode,
		Parameters:      req.Parameters,
		ASTHash:         valRes.ASTHash,
		RulesVersion:    valRes.RulesVersion,
		DiagnosticsJSON: diagBytes,
		StatsJSON:       statsBytes,
	})
	if err != nil {
		if errors.Is(err, strategies.ErrNotFound) {
			WriteError(w, r, http.StatusNotFound, "strategy_not_found", "strategy not found", nil)
			return
		}
		h.logger.Error("create version failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "version_create_failed", "failed to create strategy version", nil)
		return
	}

	status := http.StatusCreated
	if out.Idempotent {
		status = http.StatusOK
	}
	WriteJSON(w, status, createVersionResponse{
		StrategyID:    out.StrategyID,
		VersionID:     out.VersionID,
		VersionNumber: out.VersionNumber,
		ASTHash:       out.ASTHash,
		Idempotent:    out.Idempotent,
		Diagnostics:   valRes.Diagnostics,
	})
}

// DeleteStrategy soft-deletes a strategy while keeping its versions and history.
func (h *StrategyHandler) DeleteStrategy(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "strategies_not_configured", "strategy service is not configured", nil)
		return
	}
	strategyID := chi.URLParam(r, "id")
	if err := h.store.DeleteStrategy(r.Context(), UserIDFromContext(r.Context()), strategyID); err != nil {
		if errors.Is(err, strategies.ErrNotFound) {
			WriteError(w, r, http.StatusNotFound, "strategy_not_found", "strategy not found", nil)
			return
		}
		h.logger.Error("delete strategy failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "strategy_delete_failed", "failed to delete strategy", nil)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *StrategyHandler) ListStrategies(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "strategies_not_configured", "strategy service is not configured", nil)
		return
	}
	items, err := h.store.ListStrategies(r.Context(), UserIDFromContext(r.Context()))
	if err != nil {
		h.logger.Error("list strategies failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "strategy_list_failed", "failed to list strategies", nil)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"strategies": items})
}

func (h *StrategyHandler) GetStrategy(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "strategies_not_configured", "strategy service is not configured", nil)
		return
	}
	strategyID := chi.URLParam(r, "id")
	inc := false
	if raw := r.URL.Query().Get("include_versions"); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, "invalid_query", "include_versions must be boolean", nil)
			return
		}
		inc = parsed
	}
	st, err := h.store.GetStrategy(r.Context(), UserIDFromContext(r.Context()), strategyID, inc)
	if err != nil {
		if errors.Is(err, strategies.ErrNotFound) {
			WriteError(w, r, http.StatusNotFound, "strategy_not_found", "strategy not found", nil)
			return
		}
		h.logger.Error("get strategy failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "strategy_get_failed", "failed to get strategy", nil)
		return
	}
	WriteJSON(w, http.StatusOK, st)
}

func (h *StrategyHandler) UpdateStrategy(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "strategies_not_configured", "strategy service is not configured", nil)
		return
	}
	strategyID := chi.URLParam(r, "id")
	var req updateStrategyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_json", "invalid JSON request body", nil)
		return
	}
	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" || len(trimmed) > 120 {
			WriteError(w, r, http.StatusBadRequest, "invalid_name", "name must be 1..120 characters", nil)
			return
		}
		req.Name = &trimmed
	}
	st, err := h.store.UpdateStrategyMetadata(r.Context(), UserIDFromContext(r.Context()), strategyID, req.Name, req.Description)
	if err != nil {
		if errors.Is(err, strategies.ErrNotFound) {
			WriteError(w, r, http.StatusNotFound, "strategy_not_found", "strategy not found", nil)
			return
		}
		if errors.Is(err, strategies.ErrDuplicateStrategyName) {
			WriteError(w, r, http.StatusConflict, "duplicate_strategy_name", "strategy with this name already exists", nil)
			return
		}
		h.logger.Error("update strategy failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "strategy_update_failed", "failed to update strategy", nil)
		return
	}
	WriteJSON(w, http.StatusOK, st)
}

func (h *StrategyHandler) ListVersions(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "strategies_not_configured", "strategy service is not configured", nil)
		return
	}
	strategyID := chi.URLParam(r, "id")
	vers, err := h.store.ListVersions(r.Context(), UserIDFromContext(r.Context()), strategyID)
	if err != nil {
		if errors.Is(err, strategies.ErrNotFound) {
			WriteError(w, r, http.StatusNotFound, "strategy_not_found", "strategy not found", nil)
			return
		}
		h.logger.Error("list versions failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "versions_list_failed", "failed to list strategy versions", nil)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"versions": vers})
}

func (h *StrategyHandler) GetVersion(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "strategies_not_configured", "strategy service is not configured", nil)
		return
	}
	vid := chi.URLParam(r, "vid")
	v, err := h.store.GetVersion(r.Context(), UserIDFromContext(r.Context()), vid)
	if err != nil {
		if errors.Is(err, strategies.ErrNotFound) {
			WriteError(w, r, http.StatusNotFound, "version_not_found", "strategy version not found", nil)
			return
		}
		h.logger.Error("get version failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "version_get_failed", "failed to get strategy version", nil)
		return
	}
	WriteJSON(w, http.StatusOK, v)
}

// GetVersionIndicators proxies the Python engine's on-demand indicator computation
// so the chart can overlay a strategy's plot_overlays / plot_subcharts columns.
func (h *StrategyHandler) GetVersionIndicators(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "strategies_not_configured", "strategy service is not configured", nil)
		return
	}
	vid := chi.URLParam(r, "vid")
	if _, err := h.store.GetVersion(r.Context(), UserIDFromContext(r.Context()), vid); err != nil {
		if errors.Is(err, strategies.ErrNotFound) {
			WriteError(w, r, http.StatusNotFound, "version_not_found", "strategy version not found", nil)
			return
		}
		h.logger.Error("get version for indicators failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "version_get_failed", "failed to get strategy version", nil)
		return
	}
	if h.indicatorsURL == "" {
		WriteError(w, r, http.StatusServiceUnavailable, "indicators_not_configured", "chart indicator service is not configured", nil)
		return
	}

	query := r.URL.Query()
	symbol := strings.TrimSpace(query.Get("symbol"))
	if symbol == "" {
		WriteError(w, r, http.StatusBadRequest, "invalid_symbol", "symbol query parameter is required", nil)
		return
	}
	tf := strings.TrimSpace(query.Get("tf"))
	if tf == "" {
		tf = "5m"
	}

	target, err := url.Parse(h.indicatorsURL + "/indicators")
	if err != nil {
		h.logger.Error("invalid indicators URL", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "indicators_misconfigured", "chart indicator service is misconfigured", nil)
		return
	}
	params := target.Query()
	params.Set("version_id", vid)
	params.Set("symbol", symbol)
	params.Set("tf", tf)
	if from := strings.TrimSpace(query.Get("from")); from != "" {
		params.Set("from", from)
	}
	if to := strings.TrimSpace(query.Get("to")); to != "" {
		params.Set("to", to)
	}
	// Optional bar-by-bar simulation trace for the strategy debugger.
	if trace := strings.TrimSpace(query.Get("trace")); trace != "" {
		params.Set("trace", trace)
	}
	target.RawQuery = params.Encode()

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, target.String(), nil)
	if err != nil {
		h.logger.Error("build indicator request failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "indicators_request_failed", "failed to build indicator request", nil)
		return
	}

	resp, err := h.httpClient.Do(req)
	if err != nil {
		h.logger.Warn("indicator service unavailable", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusBadGateway, "indicators_unavailable", "chart indicator service is unavailable", nil)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		h.logger.Warn(
			"indicator service returned an error",
			slog.Int("status", resp.StatusCode),
			slog.String("detail", strings.TrimSpace(string(detail))),
		)
		WriteError(w, r, http.StatusBadGateway, "indicators_unavailable", "failed to compute strategy indicators", map[string]any{
			"detail": strings.TrimSpace(string(detail)),
		})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 8<<20))
}

// GetVersionRobustness proxies a walk-forward robustness report for a saved
// strategy version: IS/OOS folds, parameter sensitivity and trade bootstrap.
func (h *StrategyHandler) GetVersionRobustness(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "strategies_not_configured", "strategy service is not configured", nil)
		return
	}
	vid := chi.URLParam(r, "vid")
	if _, err := h.store.GetVersion(r.Context(), UserIDFromContext(r.Context()), vid); err != nil {
		if errors.Is(err, strategies.ErrNotFound) {
			WriteError(w, r, http.StatusNotFound, "version_not_found", "strategy version not found", nil)
			return
		}
		h.logger.Error("get version for robustness failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "version_get_failed", "failed to get strategy version", nil)
		return
	}
	if h.indicatorsURL == "" {
		WriteError(w, r, http.StatusServiceUnavailable, "indicators_not_configured", "engine compute service is not configured", nil)
		return
	}

	query := r.URL.Query()
	symbol := strings.TrimSpace(query.Get("symbol"))
	if symbol == "" {
		WriteError(w, r, http.StatusBadRequest, "invalid_symbol", "symbol query parameter is required", nil)
		return
	}
	if strings.TrimSpace(query.Get("grid")) == "" {
		WriteError(w, r, http.StatusBadRequest, "invalid_grid", "grid query parameter is required", nil)
		return
	}
	tf := strings.TrimSpace(query.Get("tf"))
	if tf == "" {
		tf = "5m"
	}

	target, err := url.Parse(h.indicatorsURL + "/robustness")
	if err != nil {
		h.logger.Error("invalid robustness URL", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "indicators_misconfigured", "engine compute service is misconfigured", nil)
		return
	}
	params := target.Query()
	params.Set("version_id", vid)
	params.Set("symbol", symbol)
	params.Set("tf", tf)
	for _, key := range []string{
		"from", "to", "grid", "is_pct", "mode", "folds", "rank_by",
		"metric", "iterations", "seed", "capital", "by_session",
	} {
		if v := strings.TrimSpace(query.Get(key)); v != "" {
			params.Set(key, v)
		}
	}
	target.RawQuery = params.Encode()

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, target.String(), nil)
	if err != nil {
		h.logger.Error("build robustness request failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "robustness_request_failed", "failed to build robustness request", nil)
		return
	}

	resp, err := h.robustnessClient.Do(req)
	if err != nil {
		var timeoutErr interface{ Timeout() bool }
		if errors.As(err, &timeoutErr) && timeoutErr.Timeout() {
			WriteError(w, r, http.StatusGatewayTimeout, "robustness_timeout", "walk-forward sweep took too long; narrow the date range or grid and retry", nil)
			return
		}
		h.logger.Warn("robustness service unavailable", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusBadGateway, "robustness_unavailable", "engine compute service is unavailable", nil)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		message := strings.TrimSpace(string(detail))
		var engineErr struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(detail, &engineErr) == nil && strings.TrimSpace(engineErr.Error) != "" {
			message = strings.TrimSpace(engineErr.Error)
		}
		if resp.StatusCode == http.StatusServiceUnavailable {
			WriteError(w, r, http.StatusServiceUnavailable, "robustness_data_preparing", message, nil)
			return
		}
		if resp.StatusCode >= 400 && resp.StatusCode < 500 {
			WriteError(w, r, resp.StatusCode, "invalid_robustness_request", message, nil)
			return
		}
		h.logger.Warn(
			"robustness service returned an error",
			slog.Int("status", resp.StatusCode),
			slog.String("detail", message),
		)
		WriteError(w, r, http.StatusBadGateway, "robustness_unavailable", "failed to compute robustness report", map[string]any{
			"detail": message,
		})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 16<<20))
}

func (h *StrategyHandler) ValidateCode(w http.ResponseWriter, r *http.Request) {
	if h.validator == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "validator_not_configured", "validator client is not configured", nil)
		return
	}
	var req validateStrategyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_json", "invalid JSON request body", nil)
		return
	}
	if strings.TrimSpace(req.PythonCode) == "" {
		WriteError(w, r, http.StatusBadRequest, "invalid_code", "python_code is required", nil)
		return
	}
	res, err := h.validator.ValidateCode(r.Context(), req.PythonCode)
	if err != nil {
		h.logger.Error("validate code failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "validation_error", "failed to validate strategy code", nil)
		return
	}
	WriteJSON(w, http.StatusOK, res)
}

func (h *StrategyHandler) GetTemplate(w http.ResponseWriter, r *http.Request) {
	WriteJSON(w, http.StatusOK, map[string]string{"python_code": DefaultStrategyTemplate})
}
