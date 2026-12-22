package httpx

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/strategy-street/api/internal/analytics"
	"github.com/strategy-street/api/internal/analytics/scoring"
	"github.com/strategy-street/api/internal/backfill"
	"github.com/strategy-street/api/internal/blob"
	"github.com/strategy-street/api/internal/instruments"
	marketprovider "github.com/strategy-street/api/internal/marketdata/provider"
	"github.com/strategy-street/api/internal/metrics"
	"github.com/strategy-street/api/internal/risk"
	"github.com/strategy-street/api/internal/store/backtestresults"
	"github.com/strategy-street/api/internal/store/candles"
	paperstore "github.com/strategy-street/api/internal/store/paper"
	portfoliostore "github.com/strategy-street/api/internal/store/portfolio"
	"github.com/strategy-street/api/internal/store/paperledger"
	"github.com/strategy-street/api/internal/store/paperstats"
	"github.com/strategy-street/api/internal/store/strategies"
)

type routerConfig struct {
	upstoxClient      UpstoxOAuthClient
	upstoxStore       UpstoxTokenUpserter
	upstoxRefresher   UpstoxTokenRefresher
	upstoxStatus      UpstoxStatusProvider
	upstoxFrontendURL string

	stockLookup    StockLookup
	stockSync      StockSyncService
	candleStore    candles.CandleStore
	candleProvider CandleProvider
	backfillSvc    backfill.Service
	datasetStore   blob.Storage
	wsHub          MarketStreamHub

	strategyStore   strategies.Store
	validatorClient ValidatorClient
	indicatorsURL   string
	backtestSvc     BacktestService
	backtestResults backtestresults.Store
	metricRecorder  MetricRecorder
	blobStorage     blob.Storage
	analyticsStore  analytics.Store
	scoringConfig   scoring.Config
	paperStore      paperstore.Store
	riskStore       risk.EventStore
	paperLedger     paperledger.Store
	paperStats      paperstats.Store
	portfolioStore  portfoliostore.Store
	portfolioFetch  UpstoxHoldingsFetcher
	metricsReg      *metrics.Registry
	mlTraining      MLTrainingService
}

// WithMLTraining wires the offline multi-source training endpoints.
func WithMLTraining(svc MLTrainingService) RouterOption {
	return func(rc *routerConfig) {
		rc.mlTraining = svc
	}
}

// WithMetrics wires the Prometheus metrics registry for /metrics and HTTP request instrumentation.
func WithMetrics(reg *metrics.Registry) RouterOption {
	return func(rc *routerConfig) {
		rc.metricsReg = reg
	}
}

// MarketStreamHub serves the /ws/market-stream WebSocket endpoint.
type MarketStreamHub interface {
	HandleConn(ctx context.Context, w http.ResponseWriter, r *http.Request)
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

// StockSyncService refreshes the active NSE stock universe from Upstox.
type StockSyncService interface {
	Sync(ctx context.Context) (instruments.SyncResult, error)
}

// StockSyncResult is the JSON payload returned by POST /api/v1/stocks/sync.
type StockSyncResult = instruments.SyncResult

// WithStockSync wires POST /api/v1/stocks/sync.
func WithStockSync(svc StockSyncService) RouterOption {
	return func(rc *routerConfig) {
		rc.stockSync = svc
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

// WithCandleProvider wires the source-aware candle provider. When omitted,
// NewRouter builds a DB-only provider from the store passed to WithBackfill.
func WithCandleProvider(p CandleProvider) RouterOption {
	return func(rc *routerConfig) {
		rc.candleProvider = p
	}
}

// WithCandlesDatasetStore wires blob storage used by GET /candles?pin=1.
func WithCandlesDatasetStore(store blob.Storage) RouterOption {
	return func(rc *routerConfig) {
		rc.datasetStore = store
	}
}

// WithMarketStreamWS mounts the /ws/market-stream WebSocket hub.
func WithMarketStreamWS(hub MarketStreamHub) RouterOption {
	return func(rc *routerConfig) {
		rc.wsHub = hub
	}
}

// WithStrategies wires Strategy CRUD + immutable versioning endpoints.
func WithStrategies(store strategies.Store, validator ValidatorClient) RouterOption {
	return func(rc *routerConfig) {
		rc.strategyStore = store
		rc.validatorClient = validator
	}
}

// WithStrategyIndicators wires the Python engine URL used to compute chart overlays.
func WithStrategyIndicators(engineURL string) RouterOption {
	return func(rc *routerConfig) {
		rc.indicatorsURL = strings.TrimRight(strings.TrimSpace(engineURL), "/")
	}
}

// WithBacktests wires Backtest orchestration endpoints.
func WithBacktests(svc BacktestService) RouterOption {
	return func(rc *routerConfig) {
		rc.backtestSvc = svc
	}
}

// WithBacktestResults wires Backtest results query, comparison, internal metric callback, and artifact endpoints.
func WithBacktestResults(results backtestresults.Store, recorder MetricRecorder, blobs blob.Storage) RouterOption {
	return func(rc *routerConfig) {
		rc.backtestResults = results
		rc.metricRecorder = recorder
		rc.blobStorage = blobs
	}
}

// WithAnalytics wires Sector scoring leaderboard, best-strategy-per-stock, and scoring-config endpoints.
func WithAnalytics(store analytics.Store, cfg scoring.Config) RouterOption {
	return func(rc *routerConfig) {
		rc.analyticsStore = store
		rc.scoringConfig = cfg
	}
}

// WithPaperTrading wires Paper Deployment Lifecycle endpoints.
func WithPaperTrading(store paperstore.Store) RouterOption {
	return func(rc *routerConfig) {
		rc.paperStore = store
	}
}

// WithPaperRisk wires risk and ledger stores for GET /paper-trading/deployments/{id}/risk.
func WithPaperRisk(riskStore risk.EventStore, ledger paperledger.Store) RouterOption {
	return func(rc *routerConfig) {
		rc.riskStore = riskStore
		rc.paperLedger = ledger
	}
}

// WithPaperStats wires paperstats.Store for summary, trades, and equity-curve endpoints.
func WithPaperStats(statsStore paperstats.Store) RouterOption {
	return func(rc *routerConfig) {
		rc.paperStats = statsStore
	}
}

// WithPortfolio wires manual holdings storage and the optional Upstox holdings fetcher.
func WithPortfolio(store portfoliostore.Store, fetcher UpstoxHoldingsFetcher) RouterOption {
	return func(rc *routerConfig) {
		rc.portfolioStore = store
		rc.portfolioFetch = fetcher
	}
}

func NewRouter(logger *slog.Logger, checker ReadinessChecker, opts ...RouterOption) chi.Router {
	var cfg routerConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	if cfg.candleProvider == nil && cfg.candleStore != nil {
		if reader, ok := cfg.candleStore.(marketprovider.CandleReader); ok {
			var coverage marketprovider.CoverageChecker
			if checker, ok := cfg.candleStore.(marketprovider.CoverageChecker); ok {
				coverage = checker
			}
			cfg.candleProvider = marketprovider.NewRouter(marketprovider.RouterConfig{
				DB:       marketprovider.NewDBProvider(reader, logger),
				Coverage: coverage,
				HotTail:  marketprovider.DefaultHotTail,
				Logger:   logger,
			})
		}
	}

	r := chi.NewRouter()

	r.Use(RequestIDMiddleware)
	r.Use(LoggerMiddleware(logger))
	r.Use(RecovererMiddleware(logger))
	if cfg.metricsReg != nil {
		r.Use(MetricsMiddleware(cfg.metricsReg))
	}

	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		WriteError(w, req, http.StatusNotFound, "not_found", "endpoint not found", nil)
	})

	r.MethodNotAllowed(func(w http.ResponseWriter, req *http.Request) {
		WriteError(w, req, http.StatusMethodNotAllowed, "method_not_allowed", "http method not allowed", nil)
	})

	r.Get("/healthz", HealthzHandler)
	r.Get("/readyz", ReadyzHandlerWithUpstox(checker, cfg.upstoxStatus))
	if cfg.metricsReg != nil {
		r.Handle("/metrics", cfg.metricsReg.Handler())
	}

	r.Get(DefaultUpstoxLoginPath, UpstoxLoginHandler(cfg.upstoxClient))
	r.Get(DefaultUpstoxCallbackPath, UpstoxCallbackHandler(
		cfg.upstoxClient,
		cfg.upstoxStore,
		cfg.upstoxRefresher,
		cfg.upstoxFrontendURL,
		logger,
	))
	datasetStore := cfg.datasetStore
	if datasetStore == nil {
		datasetStore = cfg.blobStorage
	}
	r.Get(DefaultCandlesPath, CandlesHandler(cfg.stockLookup, cfg.candleProvider, cfg.backfillSvc, datasetStore, cfg.metricsReg, logger))
	if cfg.wsHub != nil {
		r.Get("/ws/market-stream", func(w http.ResponseWriter, req *http.Request) {
			cfg.wsHub.HandleConn(req.Context(), w, req)
		})
	}

	sh := NewStrategyHandler(cfg.strategyStore, cfg.validatorClient, cfg.indicatorsURL, logger)
	scr := NewScreenerHandler(cfg.strategyStore, cfg.indicatorsURL, logger)
	bh := NewBacktestHandler(cfg.backtestSvc, logger)
	brh := NewBacktestResultsHandler(cfg.backtestResults, cfg.metricRecorder, cfg.blobStorage, logger)
	ah := NewAnalyticsHandler(cfg.analyticsStore, cfg.scoringConfig, logger)
	ph := NewPaperHandler(cfg.paperStore, logger).WithRiskDeps(cfg.riskStore, cfg.paperLedger).WithStatsDeps(cfg.paperStats)
	pfh := NewPortfolioHandler(cfg.portfolioStore, cfg.stockLookup, cfg.portfolioFetch, logger)
	mh := NewMLTrainHandler(cfg.mlTraining)
	r.Post("/internal/runs/{run_id}/metrics", brh.UpsertMetric)
	r.Route("/api/v1", func(v1 chi.Router) {
		v1.Use(DevAuthMiddleware())
		v1.Get("/status", SystemStatusHandler(checker, cfg.upstoxStatus))
		v1.Get("/stocks", StocksHandler(cfg.stockLookup, logger))
		v1.Post("/stocks/sync", StocksSyncHandler(cfg.stockSync, logger))
		v1.Post("/strategies", sh.CreateStrategy)
		v1.Get("/strategies", sh.ListStrategies)
		v1.Post("/strategies/validate", sh.ValidateCode)
		v1.Get("/strategies/template", sh.GetTemplate)
		v1.Get("/strategies/{id}", sh.GetStrategy)
		v1.Patch("/strategies/{id}", sh.UpdateStrategy)
		v1.Delete("/strategies/{id}", sh.DeleteStrategy)
		v1.Post("/strategies/{id}/versions", sh.CreateVersion)
		v1.Get("/strategies/{id}/versions", sh.ListVersions)
		v1.Get("/strategy-versions/{vid}", sh.GetVersion)
		v1.Get("/strategy-versions/{vid}/indicators", sh.GetVersionIndicators)
		v1.Get("/strategy-versions/{vid}/robustness", sh.GetVersionRobustness)
		v1.Get("/strategy-versions/{vid}/screen", scr.Screen)

		v1.Post("/backtests/run", bh.StartRun)
		v1.Get("/backtests", bh.ListRuns)
		v1.Get("/backtests/compare", brh.CompareRuns)
		v1.Get("/backtests/{run_id}", bh.GetRun)
		v1.Post("/backtests/{run_id}/cancel", bh.CancelRun)
		v1.Delete("/backtests/{run_id}", bh.DeleteRun)
		v1.Get("/backtests/{run_id}/results", brh.ListResults)
		v1.Get("/backtests/{run_id}/results/{symbol}", brh.GetResultBySymbol)
		v1.Get("/backtests/{run_id}/summary", brh.GetSummary)
		v1.Get("/artifacts", brh.DownloadArtifact)

		v1.Get("/analytics/sectors/{strategy_id}", ah.GetSectorLeaderboard)
		v1.Get("/analytics/stocks/{symbol}/best-strategies", ah.GetBestStrategies)
		v1.Get("/analytics/scoring-config", ah.GetScoringConfig)

		v1.Post("/ml/train", mh.Start)
		v1.Get("/ml/train/{job_id}", mh.Get)

		v1.Post("/paper-trading/deploy", ph.Deploy)
		v1.Get("/paper-trading/summary", ph.GetSummary)
		v1.Get("/paper-trading/deployments", ph.ListDeployments)
		v1.Get("/paper-trading/deployments/{id}", ph.GetDeployment)
		v1.Get("/paper-trading/deployments/{id}/trades", ph.ListTrades)
		v1.Get("/paper-trading/deployments/{id}/equity-curve", ph.GetEquityCurve)
		v1.Get("/paper-trading/deployments/{id}/risk", ph.GetDeploymentRisk)
		v1.Post("/paper-trading/deployments/{id}/activate", ph.Activate)
		v1.Post("/paper-trading/deployments/{id}/pause", ph.Pause)
		v1.Post("/paper-trading/deployments/{id}/resume", ph.Resume)
		v1.Post("/paper-trading/deployments/{id}/kill", ph.Kill)

		v1.Get("/portfolio/holdings", pfh.ListHoldings)
		v1.Post("/portfolio/holdings", pfh.AddHolding)
		v1.Delete("/portfolio/holdings/{id}", pfh.DeleteHolding)
		v1.Post("/portfolio/import-upstox", pfh.ImportUpstox)
	})

	return r
}
