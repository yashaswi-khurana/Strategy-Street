package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/time/rate"

	"github.com/strategy-street/api/internal/analytics"
	"github.com/strategy-street/api/internal/analytics/scoring"
	"github.com/strategy-street/api/internal/backfill"
	"github.com/strategy-street/api/internal/backtest"
	"github.com/strategy-street/api/internal/blob"
	"github.com/strategy-street/api/internal/config"
	"github.com/strategy-street/api/internal/httpx"
	"github.com/strategy-street/api/internal/instruments"
	"github.com/strategy-street/api/internal/marketdata/fetchflight"
	marketprovider "github.com/strategy-street/api/internal/marketdata/provider"
	"github.com/strategy-street/api/internal/metrics"
	"github.com/strategy-street/api/internal/mltrain"
	"github.com/strategy-street/api/internal/paper"
	"github.com/strategy-street/api/internal/queue"
	"github.com/strategy-street/api/internal/risk"
	"github.com/strategy-street/api/internal/store/backtestresults"
	"github.com/strategy-street/api/internal/store/backtests"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/store/corporate"
	"github.com/strategy-street/api/internal/store/metadata"
	paperstore "github.com/strategy-street/api/internal/store/paper"
	"github.com/strategy-street/api/internal/store/paperledger"
	"github.com/strategy-street/api/internal/store/paperstats"
	portfoliostore "github.com/strategy-street/api/internal/store/portfolio"
	"github.com/strategy-street/api/internal/store/strategies"
	"github.com/strategy-street/api/internal/upstox/auth"
	"github.com/strategy-street/api/internal/upstox/historical"
	upstoxportfolio "github.com/strategy-street/api/internal/upstox/portfolio"
)

type liveReadinessChecker struct {
	dbPool      *pgxpool.Pool
	redisClient *redis.Client
}

func (c *liveReadinessChecker) PingDatabase(ctx context.Context) error {
	if c.dbPool == nil {
		return errors.New("database connection pool not initialized")
	}
	return c.dbPool.Ping(ctx)
}

func (c *liveReadinessChecker) PingRedis(ctx context.Context) error {
	if c.redisClient == nil {
		return errors.New("redis client not initialized")
	}
	return c.redisClient.Ping(ctx).Err()
}

func main() {
	cfg, err := config.Load()
	if err != nil {
		fallbackLogger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
		fallbackLogger.Error("failed to load configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}

	logger := httpx.NewJSONLogger(os.Stdout, cfg.LogLevel)
	slog.SetDefault(logger)

	logger.Info("starting strategy street api service",
		slog.String("env", cfg.Env),
		slog.String("api_addr", cfg.APIAddr),
		slog.String("log_level", cfg.LogLevelStr),
	)

	// Initialize Database Pool
	dbCtx, dbCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dbCancel()

	poolConfig, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	var dbPool *pgxpool.Pool
	if err != nil {
		logger.Error("failed to parse database configuration", slog.String("error", err.Error()))
		os.Exit(1)
	} else {
		dbPool, err = pgxpool.NewWithConfig(context.Background(), poolConfig)
		if err != nil {
			logger.Error("failed to create database pool", slog.String("error", err.Error()))
			os.Exit(1)
		}
		defer dbPool.Close()

		if err := dbPool.Ping(dbCtx); err != nil {
			logger.Warn("initial database ping failed, readyz will report unavailable until connected", slog.String("error", err.Error()))
		} else {
			logger.Info("connected to timescaledb/postgres successfully")
		}
	}

	// Initialize Redis Client
	redisOpt, err := redis.ParseURL(cfg.RedisURL)
	var redisClient *redis.Client
	if err != nil {
		logger.Error("failed to parse redis url", slog.String("error", err.Error()))
		os.Exit(1)
	} else {
		redisClient = redis.NewClient(redisOpt)
		defer redisClient.Close()

		redisCtx, redisCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer redisCancel()

		if err := redisClient.Ping(redisCtx).Err(); err != nil {
			logger.Warn("initial redis ping failed, readyz will report unavailable until connected", slog.String("error", err.Error()))
		} else {
			logger.Info("connected to redis successfully")
		}
	}

	checker := &liveReadinessChecker{
		dbPool:      dbPool,
		redisClient: redisClient,
	}

	appCtx, appCancel := context.WithCancel(context.Background())
	defer appCancel()

	metricsReg := metrics.NewRegistry()
	if dbPool != nil {
		metricsReg.RegisterDBPool(dbPool)
		// Sample DB disk usage against the configured storage budget (DB_DISK_BUDGET_BYTES,
		// default 50 GiB) so db_disk_usage_ratio and the 80% alert track real capacity.
		metricsReg.StartPeriodicDBSampler(appCtx, dbPool, cfg.DBDiskBudgetBytes, 30*time.Second)
	}

	metaStore := metadata.NewStore(dbPool)
	candleStore := candles.NewStore(dbPool)
	paperBus := paper.NewInMemoryBus()
	paperStore := paperstore.NewPostgresStore(dbPool, paperstore.WithEventBus(paperBus))
	paperLedger := paperledger.NewPostgresStore(dbPool)
	riskStore := risk.NewPostgresEventStore(dbPool)
	paperStatsStore := paperstats.NewPostgresStore(dbPool, logger)

	var (
		routerOpts       []httpx.RouterOption
		tokenSource      *auth.TokenSource
		historicalClient *historical.RESTClient
		backfillSvc      *backfill.Scheduler
		liveMarket       *liveMarketRuntime
		paperRt          *paperRuntime
		schedulerWG      sync.WaitGroup
	)

	// One fetch group is shared by backfill and read-through so an identical
	// (stock, 1m, from, to) window is fetched from the vendor at most once.
	fetchGroup := fetchflight.New()

	if cfg.UpstoxEnabled() {
		encKey, err := auth.ParseEncryptionKey(cfg.TokenEncKey)
		if err != nil {
			logger.Error("failed to parse TOKEN_ENC_KEY", slog.String("error", err.Error()))
			os.Exit(1)
		}

		tokenStore, err := auth.NewPGStore(dbPool, encKey)
		if err != nil {
			logger.Error("failed to initialize upstox token store", slog.String("error", err.Error()))
			os.Exit(1)
		}

		oauthClient, err := auth.NewClient(auth.Config{
			ClientID:     cfg.UpstoxClientID,
			ClientSecret: cfg.UpstoxClientSecret,
			RedirectURI:  cfg.UpstoxRedirectURI,
		})
		if err != nil {
			logger.Error("failed to initialize upstox oauth client", slog.String("error", err.Error()))
			os.Exit(1)
		}

		tokenSource = auth.NewTokenSource(tokenStore, logger)
		if tokenSource != nil {
			upstoxLimiter := rate.NewLimiter(rate.Limit(2), 1)
			historicalClient, err = historical.NewClient(historical.Config{
				Limiter: upstoxLimiter,
				Tokens:  tokenSource,
				Logger:  logger,
			})
			if err != nil {
				logger.Error("failed to initialize upstox historical client", slog.String("error", err.Error()))
				os.Exit(1)
			}
		}
		tokenSource.Start(appCtx)
		startUpstoxStaleScheduler(appCtx, tokenSource, logger, &schedulerWG)

		if historicalClient != nil {
			planner := backfill.NewSQLPlanner(dbPool)
			repo := backfill.NewJobRepository(dbPool)
			backfillSvc, err = backfill.NewScheduler(backfill.Config{
				DB:          dbPool,
				Planner:     planner,
				Repo:        repo,
				CandleStore: candleStore,
				Historical:  historicalClient,
				FetchGroup:  fetchGroup,
				Logger:      logger,
			})
			if err != nil {
				logger.Error("failed to initialize backfill scheduler", slog.String("error", err.Error()))
				os.Exit(1)
			}
			backfillSvc.Start(appCtx)
			metricsReg.RegisterTextProvider(backfillSvc.Metrics())
		}
		metricsReg.RegisterUpstoxStatus(tokenSource)
		if historicalClient != nil {
			metricsReg.RegisterTextProvider(historicalClient.Metrics())
		}

		liveMarket, err = startLiveMarket(
			appCtx,
			logger,
			metricsReg,
			dbPool,
			candleStore,
			metaStore,
			tokenSource,
			cfg.Env != "production",
		)
		if err != nil {
			logger.Error("failed to initialize live market data", slog.String("error", err.Error()))
			os.Exit(1)
		}
		routerOpts = append(routerOpts, httpx.WithMarketStreamWS(liveMarket.hub))

		routerOpts = append(routerOpts, httpx.WithUpstox(
			oauthClient,
			tokenStore,
			tokenSource,
			tokenSource,
			cfg.UpstoxFrontendSettingsURL,
		))
	} else {
		logger.Info("upstox oauth disabled; UPSTOX_* or TOKEN_ENC_KEY not fully configured")
	}

	// Source-aware candle reads. The vendor provider reuses the same historical
	// RESTClient (and therefore the process-wide 2 RPS limiter) as backfill.
	var writeBack *marketprovider.WriteBack
	if historicalClient != nil {
		writeBack, err = marketprovider.NewWriteBack(marketprovider.WriteBackConfig{
			Store:          candleStore,
			DB:             dbPool,
			Retention:      marketprovider.DefaultRetention1m,
			Workers:        cfg.CandleWritebackWorkers,
			QueueSize:      cfg.CandleWritebackQueueSize,
			PersistTimeout: cfg.CandleWritebackTimeout,
			Logger:         logger,
			Metrics:        metricsReg,
		})
		if err != nil {
			logger.Error("failed to initialize candle write-back", slog.String("error", err.Error()))
			os.Exit(1)
		}
		writeBack.Start()
	}

	var vendorCandleProvider marketprovider.Provider
	if historicalClient != nil {
		vendorCandleProvider = marketprovider.NewVendorProvider(historicalClient, marketprovider.VendorConfig{
			Priority:   historical.P1UI,
			FetchGroup: fetchGroup,
			WriteBack:  writeBack,
			Circuit:    backfillSvc,
			Logger:     logger,
		})
	}
	var yfinanceProvider marketprovider.Provider
	if cfg.YFinanceEnabled {
		yfinanceProvider = marketprovider.NewYFinanceProvider(marketprovider.YFinanceConfig{
			BaseURL: cfg.YFinanceURL,
			Client:  &http.Client{Timeout: cfg.YFinanceTimeout},
		})
	}
	candleProvider := marketprovider.NewRouter(marketprovider.RouterConfig{
		DB:              marketprovider.NewDBProvider(candleStore, logger),
		Vendor:          vendorCandleProvider,
		YFinance:        yfinanceProvider,
		YFinanceEnabled: cfg.YFinanceEnabled,
		Coverage:        candleStore,
		Adjuster:        marketprovider.NewCorporateAdjuster(corporate.NewStore(dbPool)),
		HotTail:         cfg.CandleAutoHotTail,
		Logger:          logger,
	})
	cachedCandleProvider := marketprovider.NewCachedRouter(candleProvider, marketprovider.CacheConfig{
		TTL:        cfg.CandleCacheTTL,
		MaxEntries: cfg.CandleCacheMaxEntries,
		Metrics:    metricsReg,
	})
	routerOpts = append(routerOpts, httpx.WithCandleProvider(cachedCandleProvider))

	if liveMarket != nil {
		paperRt, err = startPaperRuntime(
			appCtx,
			logger,
			paperStore,
			paperLedger,
			riskStore,
			paperBus,
			redisClient,
			liveMarket,
			candleStore,
			paperWarmupLoader(cachedCandleProvider, metaStore),
			cfg.EngineIndicatorsURL,
		)
		if err != nil {
			logger.Error("failed to initialize paper trading runtime", slog.String("error", err.Error()))
			os.Exit(1)
		}
	}

	var bfService backfill.Service
	if backfillSvc != nil {
		bfService = backfillSvc
	}
	strategyStore := strategies.NewPostgresStore(dbPool)
	backtestStore := backtests.NewPostgresStore(dbPool)
	resultsStore := backtestresults.NewPostgresStore(dbPool)
	scoringCfg := scoring.DefaultConfig()
	analyticsStore := analytics.NewPostgresStore(dbPool, scoringCfg)
	blobDir := os.Getenv("ARTIFACT_DIR")
	if blobDir == "" {
		blobDir = "/tmp/strategy-street-artifacts"
	}
	blobStore, err := blob.NewLocalStorage(blob.LocalConfig{BaseDir: blobDir})
	if err != nil {
		logger.Error("failed to initialize artifact blob storage", slog.String("error", err.Error()))
		os.Exit(1)
	}
	// Pinned 1m datasets can exceed the 16 MiB artifact cap (5y ≈ 33-50 MB).
	datasetStore, err := blob.NewLocalStorage(blob.LocalConfig{
		BaseDir:      blobDir,
		MaxSizeBytes: 256 << 20,
	})
	if err != nil {
		logger.Error("failed to initialize dataset blob storage", slog.String("error", err.Error()))
		os.Exit(1)
	}
	qMetrics := queue.NewMetrics(metricsReg.PrometheusRegistry())
	jobQueue := queue.NewRedisQueue(redisClient, queue.RedisQueueOptions{Metrics: qMetrics})
	orchestrator, err := backtest.NewOrchestrator(backtest.Config{
		Runs:       backtestStore,
		Results:    resultsStore,
		Scorer:     analyticsStore,
		Strategies: strategyStore,
		Universe:   metaStore,
		Candles:    candleStore,
		Planner:    backfill.NewSQLPlanner(dbPool),
		Backfill:   bfService,
		Queue:      jobQueue,
		Counters:   backtest.NewRedisCounterStore(redisClient),
	})
	if err != nil {
		logger.Error("failed to initialize backtest orchestrator", slog.String("error", err.Error()))
		os.Exit(1)
	}
	if recovered, recErr := orchestrator.RecoverStaleRuns(appCtx); recErr != nil {
		logger.Warn("failed to recover stale backtest runs on boot", slog.String("error", recErr.Error()))
	} else if len(recovered) > 0 {
		logger.Info("recovered stale backtest runs on boot", slog.Int("count", len(recovered)))
	}

	portfolioStore := portfoliostore.NewPostgresStore(dbPool)
	var portfolioFetcher httpx.UpstoxHoldingsFetcher
	if tokenSource != nil {
		portfolioFetcher = upstoxportfolio.NewClient(tokenSource, "", nil)
	}

	routerOpts = append(routerOpts, httpx.WithBackfill(metaStore, candleStore, bfService))
	routerOpts = append(routerOpts, httpx.WithStockSync(instruments.NewSyncer(metaStore, instruments.Config{Logger: logger})))
	routerOpts = append(routerOpts, httpx.WithStrategies(strategyStore, &httpx.LocalValidatorClient{}))
	routerOpts = append(routerOpts, httpx.WithStrategyIndicators(cfg.EngineIndicatorsURL))
	routerOpts = append(routerOpts, httpx.WithBacktests(orchestrator))
	routerOpts = append(routerOpts, httpx.WithBacktestResults(resultsStore, orchestrator, blobStore))
	routerOpts = append(routerOpts, httpx.WithCandlesDatasetStore(datasetStore))
	routerOpts = append(routerOpts, httpx.WithAnalytics(analyticsStore, scoringCfg))
	routerOpts = append(routerOpts, httpx.WithPaperTrading(paperStore))
	routerOpts = append(routerOpts, httpx.WithPaperRisk(riskStore, paperLedger))
	routerOpts = append(routerOpts, httpx.WithPaperStats(paperStatsStore))
	routerOpts = append(routerOpts, httpx.WithPortfolio(portfolioStore, portfolioFetcher))
	routerOpts = append(routerOpts, httpx.WithMetrics(metricsReg))

	mlTrainer := mltrain.NewTrainer(mltrain.Config{
		Command: envOr("ML_TRAIN_PYTHON", "../engine/.venv/bin/python"),
		WorkDir: envOr("ML_TRAIN_WORKDIR", "../engine"),
		Datasets: map[string]string{
			"backtest": os.Getenv("ML_TRAIN_BACKTEST_DATASET"),
			"paper":    os.Getenv("ML_TRAIN_PAPER_DATASET"),
			"actual":   os.Getenv("ML_TRAIN_ACTUAL_DATASET"),
		},
		ArtifactDir:  envOr("ML_TRAIN_ARTIFACT_DIR", "/tmp/strategy-street-artifacts"),
		RegistryPath: envOr("ML_TRAIN_REGISTRY", "/tmp/strategy-street-artifacts/registry"),
	})
	routerOpts = append(routerOpts, httpx.WithMLTraining(mlTrainer))

	router := httpx.NewRouter(logger, checker, routerOpts...)

	server := &http.Server{
		Addr:              cfg.APIAddr,
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serverErr := make(chan error, 1)
	go func() {
		logger.Info("listening on " + cfg.APIAddr)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	shutdownSig := make(chan os.Signal, 1)
	signal.Notify(shutdownSig, os.Interrupt, syscall.SIGTERM)

	closeUpstox := func() {
		orchestrator.Close()
		appCancel()
		if paperRt != nil {
			paperRt.Close()
		}
		if liveMarket != nil {
			liveMarket.Close()
		}
		if backfillSvc != nil {
			if err := backfillSvc.Close(); err != nil {
				logger.Warn("failed to close backfill scheduler", slog.String("error", err.Error()))
			}
		}
		if writeBack != nil {
			if err := writeBack.Close(); err != nil {
				logger.Warn("failed to close candle write-back", slog.String("error", err.Error()))
			}
		}
		schedulerWG.Wait()
		if historicalClient != nil {
			if err := historicalClient.Close(); err != nil {
				logger.Warn("failed to close upstox historical client", slog.String("error", err.Error()))
			}
		}
		if tokenSource != nil {
			tokenSource.Close()
		}
	}

	select {
	case err := <-serverErr:
		logger.Error("server listener error", slog.String("error", err.Error()))
		closeUpstox()
		os.Exit(1)
	case sig := <-shutdownSig:
		logger.Info(fmt.Sprintf("received shutdown signal: %v", sig))
	}

	closeUpstox()

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful server shutdown failed", slog.String("error", err.Error()))
		os.Exit(1)
	}

	logger.Info("server exited cleanly")
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
