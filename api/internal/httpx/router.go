package httpx

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/strategy-street/api/internal/backfill"
	"github.com/strategy-street/api/internal/store/candles"
)

type routerConfig struct {
	upstoxClient      UpstoxOAuthClient
	upstoxStore       UpstoxTokenUpserter
	upstoxRefresher   UpstoxTokenRefresher
	upstoxStatus      UpstoxStatusProvider
	upstoxFrontendURL string

	stockLookup StockLookup
	candleStore candles.CandleStore
	backfillSvc backfill.Service
}

// RouterOption configures optional dependencies on NewRouter.
type RouterOption func(*routerConfig)

// WithUpstox wires Upstox OAuth2 admin endpoints and /readyz status reporting.
func WithUpstox(
	client UpstoxOAuthClient,
	store UpstoxTokenUpserter,
	refresher UpstoxTokenRefresher,
	status UpstoxStatusProvider,
	frontendSettingsURL string,
) RouterOption {
	return func(rc *routerConfig) {
		rc.upstoxClient = client
		rc.upstoxStore = store
		rc.upstoxRefresher = refresher
		rc.upstoxStatus = status
		rc.upstoxFrontendURL = frontendSettingsURL
	}
}

// WithBackfill wires the candle query and on-demand backfill endpoint.
func WithBackfill(
	stocks StockLookup,
	candleStore candles.CandleStore,
	backfillSvc backfill.Service,
) RouterOption {
	return func(rc *routerConfig) {
		rc.stockLookup = stocks
		rc.candleStore = candleStore
		rc.backfillSvc = backfillSvc
	}
}

func NewRouter(logger *slog.Logger, checker ReadinessChecker, opts ...RouterOption) chi.Router {
	var cfg routerConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	r := chi.NewRouter()

	r.Use(RequestIDMiddleware)
	r.Use(LoggerMiddleware(logger))
	r.Use(RecovererMiddleware(logger))

	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		WriteError(w, req, http.StatusNotFound, "not_found", "endpoint not found", nil)
	})

	r.MethodNotAllowed(func(w http.ResponseWriter, req *http.Request) {
		WriteError(w, req, http.StatusMethodNotAllowed, "method_not_allowed", "http method not allowed", nil)
	})

	r.Get("/healthz", HealthzHandler)
	r.Get("/readyz", ReadyzHandlerWithUpstox(checker, cfg.upstoxStatus))

	r.Get(DefaultUpstoxLoginPath, UpstoxLoginHandler(cfg.upstoxClient))
	r.Get(DefaultUpstoxCallbackPath, UpstoxCallbackHandler(
		cfg.upstoxClient,
		cfg.upstoxStore,
		cfg.upstoxRefresher,
		cfg.upstoxFrontendURL,
		logger,
	))
	r.Get(DefaultCandlesPath, CandlesHandler(cfg.stockLookup, cfg.candleStore, cfg.backfillSvc, logger))

	return r
}
