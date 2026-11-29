package httpx

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/strategy-street/api/internal/paper/sizing"
	"github.com/strategy-street/api/internal/risk"
	"github.com/strategy-street/api/internal/store/metadata"
	paperstore "github.com/strategy-street/api/internal/store/paper"
	"github.com/strategy-street/api/internal/store/paperledger"
	"github.com/strategy-street/api/internal/store/paperstats"
)

// PaperHandler serves /api/v1/paper-trading endpoints.
type PaperHandler struct {
	store      paperstore.Store
	riskStore  risk.EventStore
	ledger     paperledger.Store
	statsStore paperstats.Store
	logger     *slog.Logger
}

// NewPaperHandler constructs a PaperHandler.
func NewPaperHandler(store paperstore.Store, logger *slog.Logger) *PaperHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &PaperHandler{store: store, logger: logger}
}

// WithRiskDeps attaches risk and ledger stores for GET /paper-trading/deployments/{id}/risk.
func (h *PaperHandler) WithRiskDeps(riskStore risk.EventStore, ledger paperledger.Store) *PaperHandler {
	h.riskStore = riskStore
	h.ledger = ledger
	return h
}

// WithStatsDeps attaches paperstats.Store for summary, trades, and equity-curve endpoints.
func (h *PaperHandler) WithStatsDeps(statsStore paperstats.Store) *PaperHandler {
	h.statsStore = statsStore
	return h
}

func (h *PaperHandler) ensureReady(w http.ResponseWriter, r *http.Request) bool {
	if h.store == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "service_unavailable", "paper trading store is not configured", nil)
		return false
	}
	return true
}

type deployRequest struct {
	StrategyVersionID string          `json:"strategy_version_id"`
	StockID           int64           `json:"stock_id"`
	Timeframe         string          `json:"timeframe"`
	InitialCapital    float64         `json:"initial_capital"`
	SizingMode        sizing.Mode     `json:"sizing_mode"`
	SizingValue       float64         `json:"sizing_value"`
	MaxPositions      int             `json:"max_positions"`
	AllowShort        bool            `json:"allow_short"`
	CostConfigVersion string          `json:"cost_config_version"`
	SlippageConfig    json.RawMessage `json:"slippage_config"`
	RiskConfig        json.RawMessage `json:"risk_config"`
}

type killRequest struct {
	Reason string `json:"reason"`
}

// Deploy handles POST /api/v1/paper-trading/deploy.
func (h *PaperHandler) Deploy(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	var req deployRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_json", "invalid JSON request body", nil)
		return
	}

	if _, err := uuid.Parse(strings.TrimSpace(req.StrategyVersionID)); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_strategy_version_id", "strategy_version_id must be a valid UUID", nil)
		return
	}
	if _, err := risk.ParseAndValidateConfig(req.RiskConfig); err != nil {
		WriteError(w, r, http.StatusUnprocessableEntity, "invalid_risk_config", err.Error(), nil)
		return
	}

	detail, err := h.store.CreateDeployment(r.Context(), paperstore.CreateDeploymentInput{
		UserID:            UserIDFromContext(r.Context()),
		StrategyVersionID: strings.TrimSpace(req.StrategyVersionID),
		StockID:           req.StockID,
		Timeframe:         strings.TrimSpace(req.Timeframe),
		InitialCapital:    req.InitialCapital,
		SizingMode:        req.SizingMode,
		SizingValue:       req.SizingValue,
		MaxPositions:      req.MaxPositions,
		AllowShort:        req.AllowShort,
		CostConfigVersion: strings.TrimSpace(req.CostConfigVersion),
		SlippageConfig:    req.SlippageConfig,
		RiskConfig:        req.RiskConfig,
	})
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	_ = WriteJSON(w, http.StatusCreated, detail)
}

// ListDeployments handles GET /api/v1/paper-trading/deployments.
func (h *PaperHandler) ListDeployments(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	q := r.URL.Query()
	filter := paperstore.ListFilter{
		UserID:            UserIDFromContext(r.Context()),
		StrategyVersionID: strings.TrimSpace(q.Get("strategy_version_id")),
		Timeframe:         strings.TrimSpace(q.Get("timeframe")),
	}
	if s := strings.TrimSpace(q.Get("status")); s != "" {
		st := paperstore.Status(strings.ToUpper(s))
		if !st.Valid() {
			WriteError(w, r, http.StatusBadRequest, "invalid_status", "status must be DRAFT, ACTIVE, PAUSED, or KILLED", nil)
			return
		}
		filter.Status = st
	}
	if rawStock := strings.TrimSpace(q.Get("stock_id")); rawStock != "" {
		id, err := strconv.ParseInt(rawStock, 10, 64)
		if err != nil || id <= 0 {
			WriteError(w, r, http.StatusBadRequest, "invalid_stock_id", "stock_id must be a positive integer", nil)
			return
		}
		filter.StockID = id
	}
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		limit, err := strconv.Atoi(rawLimit)
		if err != nil || limit < 1 || limit > 200 {
			WriteError(w, r, http.StatusBadRequest, "invalid_limit", "limit must be between 1 and 200", nil)
			return
		}
		filter.Limit = limit
	}
	if rawOffset := strings.TrimSpace(q.Get("offset")); rawOffset != "" {
		offset, err := strconv.Atoi(rawOffset)
		if err != nil || offset < 0 {
			WriteError(w, r, http.StatusBadRequest, "invalid_offset", "offset must be >= 0", nil)
			return
		}
		filter.Offset = offset
	}

	items, err := h.store.ListDeployments(r.Context(), filter)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	_ = WriteJSON(w, http.StatusOK, map[string]any{"deployments": items})
}

// GetDeployment handles GET /api/v1/paper-trading/deployments/{id}.
func (h *PaperHandler) GetDeployment(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	id, ok := parseDeploymentID(w, r)
	if !ok {
		return
	}
	detail, err := h.store.GetDeployment(r.Context(), id, UserIDFromContext(r.Context()))
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	_ = WriteJSON(w, http.StatusOK, detail)
}

// GetDeploymentRisk handles GET /api/v1/paper-trading/deployments/{id}/risk.
func (h *PaperHandler) GetDeploymentRisk(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	id, ok := parseDeploymentID(w, r)
	if !ok {
		return
	}
	detail, err := h.store.GetDeployment(r.Context(), id, UserIDFromContext(r.Context()))
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	cfg, err := risk.ParseAndValidateConfig(detail.RiskConfig)
	if err != nil {
		cfg = risk.DefaultProfile(risk.ProfileBalanced)
	}

	nowIST := time.Now().In(metadata.LocationIST)
	dayKey := metadata.ISTDateString(nowIST)

	var trades []paperledger.Trade
	if h.ledger != nil {
		trades, _ = h.ledger.ListTrades(r.Context(), id)
	}
	state := risk.DeriveRiskState(trades, detail.Positions, detail.InitialCapital, detail.Wallet.Equity, dayKey)
	if detail.KillReason == "DAILY_MAX_LOSS" && detail.Status == paperstore.StatusPaused {
		state.KilledToday = true
		state.KillReason = detail.KillReason
	}
	if cfg.CooldownAfterConsecutiveLosses > 0 && state.ConsecutiveLosses >= cfg.CooldownAfterConsecutiveLosses {
		state.CooldownRemaining = cfg.CooldownBars
	}

	breaches := make([]risk.RiskEvent, 0)
	if h.riskStore != nil {
		breaches, err = h.riskStore.ListRiskEventsForDay(r.Context(), id, nowIST)
		if err != nil {
			h.writeStoreError(w, r, err)
			return
		}
	}

	_ = WriteJSON(w, http.StatusOK, risk.RiskSummary{
		DeploymentID:      id,
		Config:            cfg,
		State:             state,
		BreachesToday:     breaches,
		CooldownActive:    state.CooldownRemaining > 0,
		CooldownRemaining: state.CooldownRemaining,
	})
}

// GetSummary handles GET /api/v1/paper-trading/summary.
func (h *PaperHandler) GetSummary(w http.ResponseWriter, r *http.Request) {
	if h.statsStore == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "service_unavailable", "paper stats store is not configured", nil)
		return
	}
	sum, err := h.statsStore.GetSummary(r.Context(), UserIDFromContext(r.Context()))
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	_ = WriteJSON(w, http.StatusOK, sum)
}

// ListTrades handles GET /api/v1/paper-trading/deployments/{id}/trades.
func (h *PaperHandler) ListTrades(w http.ResponseWriter, r *http.Request) {
	if h.statsStore == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "service_unavailable", "paper stats store is not configured", nil)
		return
	}
	id, ok := parseDeploymentID(w, r)
	if !ok {
		return
	}
	limit := 50
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 1 || parsed > 200 {
			WriteError(w, r, http.StatusBadRequest, "invalid_limit", "limit must be between 1 and 200", nil)
			return
		}
		limit = parsed
	}
	cursor := strings.TrimSpace(r.URL.Query().Get("cursor"))
	page, err := h.statsStore.ListTradesKeyset(r.Context(), id, UserIDFromContext(r.Context()), cursor, limit)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	_ = WriteJSON(w, http.StatusOK, page)
}

// GetEquityCurve handles GET /api/v1/paper-trading/deployments/{id}/equity-curve.
func (h *PaperHandler) GetEquityCurve(w http.ResponseWriter, r *http.Request) {
	if h.statsStore == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "service_unavailable", "paper stats store is not configured", nil)
		return
	}
	id, ok := parseDeploymentID(w, r)
	if !ok {
		return
	}
	tf := strings.TrimSpace(r.URL.Query().Get("tf"))
	points, err := h.statsStore.GetEquityCurve(r.Context(), id, UserIDFromContext(r.Context()), tf)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	_ = WriteJSON(w, http.StatusOK, map[string]any{"deployment_id": id, "points": points})
}

// Activate handles POST /api/v1/paper-trading/deployments/{id}/activate.
func (h *PaperHandler) Activate(w http.ResponseWriter, r *http.Request) {
	h.handleTransition(w, r, func(id, userID string) (*paperstore.Deployment, error) {
		return h.store.Activate(r.Context(), id, userID)
	})
}

// Pause handles POST /api/v1/paper-trading/deployments/{id}/pause.
func (h *PaperHandler) Pause(w http.ResponseWriter, r *http.Request) {
	h.handleTransition(w, r, func(id, userID string) (*paperstore.Deployment, error) {
		return h.store.Pause(r.Context(), id, userID)
	})
}

// Resume handles POST /api/v1/paper-trading/deployments/{id}/resume.
func (h *PaperHandler) Resume(w http.ResponseWriter, r *http.Request) {
	h.handleTransition(w, r, func(id, userID string) (*paperstore.Deployment, error) {
		return h.store.Resume(r.Context(), id, userID)
	})
}

// Kill handles POST /api/v1/paper-trading/deployments/{id}/kill.
func (h *PaperHandler) Kill(w http.ResponseWriter, r *http.Request) {
	if !h.ensureReady(w, r) {
		return
	}
	id, ok := parseDeploymentID(w, r)
	if !ok {
		return
	}
	var req killRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			WriteError(w, r, http.StatusBadRequest, "invalid_json", "invalid JSON request body", nil)
			return
		}
	}
	dep, err := h.store.Kill(r.Context(), id, UserIDFromContext(r.Context()), req.Reason)
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	_ = WriteJSON(w, http.StatusOK, dep)
}

func (h *PaperHandler) handleTransition(
	w http.ResponseWriter,
	r *http.Request,
	fn func(id, userID string) (*paperstore.Deployment, error),
) {
	if !h.ensureReady(w, r) {
		return
	}
	id, ok := parseDeploymentID(w, r)
	if !ok {
		return
	}
	dep, err := fn(id, UserIDFromContext(r.Context()))
	if err != nil {
		h.writeStoreError(w, r, err)
		return
	}
	_ = WriteJSON(w, http.StatusOK, dep)
}

func parseDeploymentID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if _, err := uuid.Parse(id); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_deployment_id", "deployment id must be a valid UUID", nil)
		return "", false
	}
	return id, true
}

func (h *PaperHandler) writeStoreError(w http.ResponseWriter, r *http.Request, err error) {
	var transErr *paperstore.TransitionError
	switch {
	case errors.As(err, &transErr):
		WriteError(w, r, http.StatusConflict, "illegal_transition", transErr.Error(), map[string]any{
			"current_state":   transErr.From,
			"attempted_state": transErr.To,
		})
	case errors.Is(err, paperstore.ErrDuplicateActiveDeployment):
		WriteError(w, r, http.StatusConflict, "duplicate_active_deployment", err.Error(), nil)
	case errors.Is(err, paperstore.ErrNotFound):
		WriteError(w, r, http.StatusNotFound, "not_found", err.Error(), nil)
	case errors.Is(err, paperstore.ErrForbidden):
		WriteError(w, r, http.StatusForbidden, "forbidden", err.Error(), nil)
	case errors.Is(err, paperstore.ErrCapitalBelowMinimum):
		WriteError(w, r, http.StatusUnprocessableEntity, "capital_below_minimum", err.Error(), nil)
	case errors.Is(err, paperstore.ErrInactiveStock):
		WriteError(w, r, http.StatusUnprocessableEntity, "inactive_stock", err.Error(), nil)
	case errors.Is(err, paperstore.ErrUnsupportedTimeframe):
		WriteError(w, r, http.StatusUnprocessableEntity, "unsupported_timeframe", err.Error(), nil)
	case errors.Is(err, paperstore.ErrMaxDeploymentsExceeded):
		WriteError(w, r, http.StatusUnprocessableEntity, "max_deployments_exceeded", err.Error(), nil)
	case errors.Is(err, paperstore.ErrNotionalBudgetExceeded):
		WriteError(w, r, http.StatusUnprocessableEntity, "notional_budget_exceeded", err.Error(), nil)
	case errors.Is(err, paperstore.ErrInvalidInput):
		WriteError(w, r, http.StatusBadRequest, "invalid_input", err.Error(), nil)
	default:
		h.logger.Error("paper trading store error", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "internal_error", "internal server error", nil)
	}
}
