package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/time/rate"

	"github.com/strategy-street/api/internal/backfill"
	"github.com/strategy-street/api/internal/httpx"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/store/metadata"
	"github.com/strategy-street/api/internal/upstox/auth"
	"github.com/strategy-street/api/internal/upstox/historical"
)

const (
	defaultDBURL          = "postgres://postgres:postgres@localhost:5433/strategystreet?sslmode=disable"
	defaultBackfillTimout = 30 * time.Minute
)

func main() {
	symbolFlag := flag.String("symbol", "", "Stock trading symbol (e.g. TCS)")
	allFlag := flag.Bool("all", false, "Backfill all active stocks in the database")
	tfFlag := flag.String("tf", "1m", "Target timeframe (e.g. 1m, 3m, 5m, 1d)")
	fromFlag := flag.String("from", "", "Start date/time (required, YYYY-MM-DD in IST or RFC3339)")
	toFlag := flag.String("to", "", "End date/time (optional, YYYY-MM-DD in IST or RFC3339; defaults to now)")
	priorityFlag := flag.String("priority", "p3", "Backfill priority: p1, p2, or p3")
	dbURLFlag := flag.String("db", "", "Database URL (defaults to DATABASE_URL or localhost:5433)")
	flag.Parse()

	logger := httpx.NewJSONLogger(os.Stdout, slog.LevelInfo)
	slog.SetDefault(logger)

	symbol := strings.ToUpper(strings.TrimSpace(*symbolFlag))
	if !*allFlag && symbol == "" {
		logger.Error("missing required --symbol or --all flag")
		os.Exit(2)
	}

	tf, err := candles.ParseTimeframe(strings.TrimSpace(*tfFlag))
	if err != nil {
		logger.Error("invalid --tf flag", slog.String("tf", *tfFlag), slog.String("error", err.Error()))
		os.Exit(2)
	}
	if tf == candles.Timeframe1s {
		logger.Error("timeframe 1s is live-only and cannot be backfilled", slog.String("error", backfill.ErrNotBackfillable.Error()))
		os.Exit(2)
	}

	fromRaw := strings.TrimSpace(*fromFlag)
	if fromRaw == "" {
		logger.Error("missing required --from flag")
		os.Exit(2)
	}
	from, err := parseTimeFlag(fromRaw, false)
	if err != nil {
		logger.Error("invalid --from flag", slog.String("from", fromRaw), slog.String("error", err.Error()))
		os.Exit(2)
	}

	to := time.Now().UTC()
	if toRaw := strings.TrimSpace(*toFlag); toRaw != "" {
		to, err = parseTimeFlag(toRaw, true)
		if err != nil {
			logger.Error("invalid --to flag", slog.String("to", toRaw), slog.String("error", err.Error()))
			os.Exit(2)
		}
	}
	if from.After(to) {
		logger.Error("--from must not be after --to",
			slog.String("from", from.Format(time.RFC3339)),
			slog.String("to", to.Format(time.RFC3339)),
		)
		os.Exit(2)
	}

	priority, err := parsePriority(*priorityFlag)
	if err != nil {
		logger.Error("invalid --priority flag", slog.String("priority", *priorityFlag), slog.String("error", err.Error()))
		os.Exit(2)
	}

	dbURL := strings.TrimSpace(*dbURLFlag)
	if dbURL == "" {
		dbURL = strings.TrimSpace(os.Getenv("DATABASE_URL"))
	}
	if dbURL == "" {
		dbURL = defaultDBURL
	}

	tokenEncKey := strings.TrimSpace(os.Getenv("TOKEN_ENC_KEY"))
	if tokenEncKey == "" {
		logger.Error("TOKEN_ENC_KEY environment variable is required")
		os.Exit(1)
	}
	encKey, err := auth.ParseEncryptionKey(tokenEncKey)
	if err != nil {
		logger.Error("invalid TOKEN_ENC_KEY", slog.String("error", err.Error()))
		os.Exit(1)
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ctx := sigCtx
	var cancel context.CancelFunc = func() {}
	if !*allFlag {
		ctx, cancel = context.WithTimeout(sigCtx, defaultBackfillTimout)
	}
	defer cancel()

	poolConfig, err := pgxpool.ParseConfig(dbURL)
	if err != nil {
		logger.Error("invalid database URL", slog.String("error", err.Error()))
		os.Exit(1)
	}
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		logger.Error("failed connecting to database", slog.String("error", err.Error()))
		os.Exit(1)
	}
	defer pool.Close()

	if err := pool.Ping(ctx); err != nil {
		logger.Error("database ping failed", slog.String("error", err.Error()))
		os.Exit(1)
	}

	tokenStore, err := auth.NewPGStore(pool, encKey)
	if err != nil {
		logger.Error("failed initializing upstox token store", slog.String("error", err.Error()))
		os.Exit(1)
	}
	tokenSource := auth.NewTokenSource(tokenStore, logger)
	tokenSource.Start(ctx)
	defer tokenSource.Close()

	limiter := rate.NewLimiter(rate.Limit(2), 1)
	histClient, err := historical.NewClient(historical.Config{
		Limiter: limiter,
		Tokens:  tokenSource,
		Logger:  logger,
	})
	if err != nil {
		logger.Error("failed initializing upstox historical client", slog.String("error", err.Error()))
		os.Exit(1)
	}
	defer func() {
		if closeErr := histClient.Close(); closeErr != nil {
			logger.Warn("failed closing historical client", slog.String("error", closeErr.Error()))
		}
	}()

	metaStore := metadata.NewStore(pool)
	var targets []*metadata.Stock
	if *allFlag {
		rows, err := pool.Query(ctx, `SELECT id, instrument_key, symbol FROM stocks WHERE is_active = TRUE ORDER BY id`)
		if err != nil {
			logger.Error("failed listing active stocks", slog.String("error", err.Error()))
			os.Exit(1)
		}
		for rows.Next() {
			var s metadata.Stock
			if err := rows.Scan(&s.ID, &s.InstrumentKey, &s.Symbol); err != nil {
				rows.Close()
				logger.Error("failed scanning stock row", slog.String("error", err.Error()))
				os.Exit(1)
			}
			targets = append(targets, &s)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			logger.Error("failed reading active stocks", slog.String("error", err.Error()))
			os.Exit(1)
		}
	} else {
		stock, err := metaStore.GetStockBySymbol(ctx, symbol)
		if err != nil {
			if errors.Is(err, metadata.ErrNotFound) {
				logger.Error("stock symbol not found", slog.String("symbol", symbol))
				os.Exit(1)
			}
			logger.Error("failed resolving stock symbol", slog.String("symbol", symbol), slog.String("error", err.Error()))
			os.Exit(1)
		}
		targets = append(targets, stock)
	}

	candleStore := candles.NewStore(pool)
	sched, err := backfill.NewScheduler(backfill.Config{
		DB:          pool,
		Planner:     backfill.NewSQLPlanner(pool),
		Repo:        backfill.NewJobRepository(pool),
		CandleStore: candleStore,
		Historical:  histClient,
		Logger:      logger,
	})
	if err != nil {
		logger.Error("failed initializing backfill scheduler", slog.String("error", err.Error()))
		os.Exit(1)
	}

	startedAt := time.Now()
	failed := 0
	for i, stock := range targets {
		if ctx.Err() != nil {
			break
		}
		gaps, err := sched.Plan(ctx, int(stock.ID), tf, from, to)
		if err != nil {
			logger.Error("backfill plan failed",
				slog.String("symbol", stock.Symbol),
				slog.Int64("stock_id", stock.ID),
				slog.String("tf", string(tf)),
				slog.String("error", err.Error()),
			)
			failed++
			if !*allFlag {
				os.Exit(1)
			}
			continue
		}

		logger.Info("planned backfill gaps",
			slog.Int("index", i+1),
			slog.Int("total", len(targets)),
			slog.String("symbol", stock.Symbol),
			slog.Int64("stock_id", stock.ID),
			slog.String("instrument_key", stock.InstrumentKey),
			slog.String("tf", string(tf)),
			slog.String("from", from.Format(time.RFC3339)),
			slog.String("to", to.Format(time.RFC3339)),
			slog.String("priority", priority.String()),
			slog.Int("gaps", len(gaps)),
		)

		if len(gaps) == 0 {
			continue
		}

		if err := sched.Run(ctx, int(stock.ID), stock.InstrumentKey, tf, gaps, priority); err != nil {
			logger.Error("backfill run failed",
				slog.String("symbol", stock.Symbol),
				slog.Int64("stock_id", stock.ID),
				slog.Int("gaps", len(gaps)),
				slog.String("error", err.Error()),
			)
			failed++
			if !*allFlag {
				os.Exit(1)
			}
			if errors.Is(err, historical.ErrUnauthorized) {
				logger.Error("stopping --all backfill: upstox token unauthorized")
				os.Exit(1)
			}
			continue
		}
	}

	logger.Info("backfill summary: completed",
		slog.Int("stocks", len(targets)),
		slog.Int("failed", failed),
		slog.String("tf", string(tf)),
		slog.String("priority", priority.String()),
		slog.Duration("elapsed", time.Since(startedAt)),
	)
}

func parseTimeFlag(raw string, endOfDay bool) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), nil
	}
	d, err := time.ParseInLocation("2006-01-02", raw, metadata.LocationIST)
	if err != nil {
		return time.Time{}, err
	}
	if endOfDay {
		d = time.Date(d.Year(), d.Month(), d.Day(), 23, 59, 59, 0, metadata.LocationIST)
	}
	return d.UTC(), nil
}

func parsePriority(raw string) (historical.Priority, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "p1", "p1_ui", "1":
		return historical.P1UI, nil
	case "p2", "p2_paper_warmup", "2":
		return historical.P2PaperWarmup, nil
	case "p3", "p3_background", "3", "":
		return historical.P3Background, nil
	default:
		return 0, fmt.Errorf("unsupported priority %q (expected p1, p2, or p3)", raw)
	}
}
