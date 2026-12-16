package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/strategy-street/api/internal/store/strategies"
)

const (
	maxScreenerSymbols = 100
	screenerTimeout    = 120 * time.Second
)

// ScreenerHandler serves GET /api/v1/strategy-versions/{vid}/screen by proxying
// a saved strategy version's latest-bar evaluation across a symbol list.
type ScreenerHandler struct {
	store         strategies.Store
	indicatorsURL string
	httpClient    *http.Client
	logger        *slog.Logger
}

// NewScreenerHandler constructs a ScreenerHandler.
func NewScreenerHandler(store strategies.Store, indicatorsURL string, logger *slog.Logger) *ScreenerHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &ScreenerHandler{
		store:         store,
		indicatorsURL: strings.TrimRight(strings.TrimSpace(indicatorsURL), "/"),
		httpClient:    &http.Client{Timeout: screenerTimeout},
		logger:        logger,
	}
}

// Screen handles GET /api/v1/strategy-versions/{vid}/screen.
func (h *ScreenerHandler) Screen(w http.ResponseWriter, r *http.Request) {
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
		h.logger.Error("get version for screener failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "version_get_failed", "failed to get strategy version", nil)
		return
	}
	if h.indicatorsURL == "" {
		WriteError(w, r, http.StatusServiceUnavailable, "indicators_not_configured", "engine compute service is not configured", nil)
		return
	}

	symbols := parseScreenerSymbols(r.URL.Query().Get("symbols"))
	if len(symbols) == 0 {
		WriteError(w, r, http.StatusBadRequest, "invalid_symbols", "symbols query parameter is required (comma-separated)", nil)
		return
	}
	if len(symbols) > maxScreenerSymbols {
		WriteError(w, r, http.StatusBadRequest, "invalid_symbols", "too many symbols for one screen request", nil)
		return
	}
	tf := strings.TrimSpace(r.URL.Query().Get("tf"))
	if tf == "" {
		tf = "5m"
	}

	target, err := url.Parse(h.indicatorsURL + "/screener")
	if err != nil {
		h.logger.Error("invalid screener URL", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "indicators_misconfigured", "engine compute service is misconfigured", nil)
		return
	}
	params := target.Query()
	params.Set("version_id", vid)
	params.Set("symbols", strings.Join(symbols, ","))
	params.Set("tf", tf)
	for _, key := range []string{"from", "to"} {
		if v := strings.TrimSpace(r.URL.Query().Get(key)); v != "" {
			params.Set(key, v)
		}
	}
	target.RawQuery = params.Encode()

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, target.String(), nil)
	if err != nil {
		h.logger.Error("build screener request failed", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusInternalServerError, "screener_request_failed", "failed to build screener request", nil)
		return
	}
	resp, err := h.httpClient.Do(req)
	if err != nil {
		h.logger.Warn("screener service unavailable", slog.String("error", err.Error()))
		WriteError(w, r, http.StatusBadGateway, "screener_unavailable", "screener service is unavailable", nil)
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
			WriteError(w, r, http.StatusServiceUnavailable, "screener_data_preparing", message, nil)
			return
		}
		if resp.StatusCode >= 400 && resp.StatusCode < 500 {
			WriteError(w, r, http.StatusBadRequest, "invalid_screener_request", message, nil)
			return
		}
		h.logger.Warn("screener service returned an error",
			slog.Int("status", resp.StatusCode),
			slog.String("detail", message),
		)
		WriteError(w, r, http.StatusBadGateway, "screener_unavailable", "failed to scan stocks", map[string]any{
			"detail": message,
		})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 16<<20))
}

func parseScreenerSymbols(raw string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, part := range strings.Split(raw, ",") {
		sym := strings.ToUpper(strings.TrimSpace(part))
		if sym == "" {
			continue
		}
		if _, ok := seen[sym]; ok {
			continue
		}
		seen[sym] = struct{}{}
		out = append(out, sym)
	}
	return out
}
