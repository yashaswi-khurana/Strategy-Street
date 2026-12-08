package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/strategy-street/api/internal/upstox/auth"
)

const (
	defaultUpstoxFrontendSettingsURL = "/settings"
	// DefaultDBDiskBudgetBytes is the 50 GiB default storage budget used to
	// derive db_disk_usage_ratio when DB_DISK_BUDGET_BYTES is unset.
	DefaultDBDiskBudgetBytes int64 = 50 * 1024 * 1024 * 1024
	// DefaultCandleAutoHotTail is the DB hot-tail window for source=auto.
	DefaultCandleAutoHotTail = 7 * 24 * time.Hour
	// DefaultCandleWritebackWorkers is the async write-back worker count.
	DefaultCandleWritebackWorkers = 2
	// DefaultCandleWritebackQueueSize bounds queued write-back jobs.
	DefaultCandleWritebackQueueSize = 256
	// DefaultCandleWritebackTimeout bounds one async persistence job.
	DefaultCandleWritebackTimeout = 2 * time.Minute
	// DefaultCandleCacheTTL is the short-lived candle window cache TTL.
	DefaultCandleCacheTTL = 30 * time.Second
	// DefaultCandleCacheMaxEntries bounds the in-process LRU.
	DefaultCandleCacheMaxEntries = 512
	// DefaultYFinanceURL is the dedicated yfinance service endpoint.
	DefaultYFinanceURL = "http://localhost:9103"
	// DefaultYFinanceTimeout bounds one yfinance service request.
	DefaultYFinanceTimeout = 10 * time.Second
)

type Config struct {
	DatabaseURL               string
	RedisURL                  string
	APIAddr                   string
	LogLevel                  slog.Level
	LogLevelStr               string
	Env                       string
	DBDiskBudgetBytes         int64
	CandleAutoHotTail         time.Duration
	CandleWritebackWorkers    int
	CandleWritebackQueueSize  int
	CandleWritebackTimeout    time.Duration
	CandleCacheTTL            time.Duration
	CandleCacheMaxEntries     int
	YFinanceEnabled           bool
	YFinanceURL               string
	YFinanceTimeout           time.Duration
	UpstoxClientID            string
	UpstoxClientSecret        string
	UpstoxRedirectURI         string
	TokenEncKey               string
	UpstoxFrontendSettingsURL string
	EngineIndicatorsURL       string
}

// UpstoxEnabled reports whether all required Upstox OAuth2 and encryption settings are configured.
func (c *Config) UpstoxEnabled() bool {
	return c != nil &&
		c.UpstoxClientID != "" &&
		c.UpstoxClientSecret != "" &&
		c.UpstoxRedirectURI != "" &&
		c.TokenEncKey != ""
}

func Load() (*Config, error) {
	return LoadFromEnv(os.Getenv)
}

func LoadFromEnv(getenv func(string) string) (*Config, error) {
	dbURL := strings.TrimSpace(getenv("DATABASE_URL"))
	if dbURL == "" {
		return nil, errors.New("missing required environment variable: DATABASE_URL")
	}

	parsedDB, err := url.Parse(dbURL)
	if err != nil || (parsedDB.Scheme != "postgres" && parsedDB.Scheme != "postgresql") || parsedDB.Host == "" {
		if err != nil {
			return nil, fmt.Errorf("malformed DATABASE_URL: %w", err)
		}
		return nil, fmt.Errorf("malformed DATABASE_URL: scheme must be postgres:// or postgresql:// with valid host")
	}

	if parsedDB.Port() != "" {
		port, err := strconv.Atoi(parsedDB.Port())
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("malformed DATABASE_URL: invalid port %q (must be 1-65535)", parsedDB.Port())
		}
	}

	if _, err := pgxpool.ParseConfig(dbURL); err != nil {
		return nil, fmt.Errorf("malformed DATABASE_URL: %w", err)
	}

	redisURL := strings.TrimSpace(getenv("REDIS_URL"))
	if redisURL == "" {
		return nil, errors.New("missing required environment variable: REDIS_URL")
	}

	parsedRedis, err := url.Parse(redisURL)
	if err != nil || (parsedRedis.Scheme != "redis" && parsedRedis.Scheme != "rediss") || parsedRedis.Host == "" {
		if err != nil {
			return nil, fmt.Errorf("malformed REDIS_URL: %w", err)
		}
		return nil, fmt.Errorf("malformed REDIS_URL: scheme must be redis:// or rediss:// with valid host")
	}

	if parsedRedis.Port() != "" {
		port, err := strconv.Atoi(parsedRedis.Port())
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("malformed REDIS_URL: invalid port %q (must be 1-65535)", parsedRedis.Port())
		}
	}

	if _, err := redis.ParseURL(redisURL); err != nil {
		return nil, fmt.Errorf("malformed REDIS_URL: %w", err)
	}

	apiAddr := strings.TrimSpace(getenv("API_ADDR"))
	if apiAddr == "" {
		apiAddr = "0.0.0.0:8080"
	}

	logLevelStr := strings.TrimSpace(getenv("LOG_LEVEL"))
	if logLevelStr == "" {
		logLevelStr = "info"
	}

	var logLevel slog.Level
	switch strings.ToLower(logLevelStr) {
	case "debug":
		logLevel = slog.LevelDebug
	case "info":
		logLevel = slog.LevelInfo
	case "warn", "warning":
		logLevel = slog.LevelWarn
	case "error":
		logLevel = slog.LevelError
	default:
		return nil, fmt.Errorf("invalid LOG_LEVEL: %q (must be debug, info, warn, or error)", logLevelStr)
	}

	env := strings.TrimSpace(getenv("ENV"))
	if env == "" {
		env = "local"
	}

	dbDiskBudgetBytes := DefaultDBDiskBudgetBytes
	if raw := strings.TrimSpace(getenv("DB_DISK_BUDGET_BYTES")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed <= 0 {
			return nil, fmt.Errorf("invalid DB_DISK_BUDGET_BYTES: %q (must be a positive integer number of bytes)", raw)
		}
		dbDiskBudgetBytes = parsed
	}

	candleAutoHotTail := DefaultCandleAutoHotTail
	if raw := strings.TrimSpace(getenv("CANDLE_AUTO_HOT_TAIL")); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed <= 0 {
			return nil, fmt.Errorf("invalid CANDLE_AUTO_HOT_TAIL: %q (must be a positive duration like 168h)", raw)
		}
		candleAutoHotTail = parsed
	}

	candleWritebackWorkers := DefaultCandleWritebackWorkers
	if raw := strings.TrimSpace(getenv("CANDLE_WRITEBACK_WORKERS")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			return nil, fmt.Errorf("invalid CANDLE_WRITEBACK_WORKERS: %q (must be a positive integer)", raw)
		}
		candleWritebackWorkers = parsed
	}

	candleWritebackQueueSize := DefaultCandleWritebackQueueSize
	if raw := strings.TrimSpace(getenv("CANDLE_WRITEBACK_QUEUE_SIZE")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			return nil, fmt.Errorf("invalid CANDLE_WRITEBACK_QUEUE_SIZE: %q (must be a positive integer)", raw)
		}
		candleWritebackQueueSize = parsed
	}

	candleWritebackTimeout := DefaultCandleWritebackTimeout
	if raw := strings.TrimSpace(getenv("CANDLE_WRITEBACK_TIMEOUT")); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed <= 0 {
			return nil, fmt.Errorf("invalid CANDLE_WRITEBACK_TIMEOUT: %q (must be a positive duration like 2m)", raw)
		}
		candleWritebackTimeout = parsed
	}

	candleCacheTTL := DefaultCandleCacheTTL
	if raw := strings.TrimSpace(getenv("CANDLE_CACHE_TTL")); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed < 0 {
			return nil, fmt.Errorf("invalid CANDLE_CACHE_TTL: %q (must be a non-negative duration like 30s)", raw)
		}
		candleCacheTTL = parsed
	}

	candleCacheMaxEntries := DefaultCandleCacheMaxEntries
	if raw := strings.TrimSpace(getenv("CANDLE_CACHE_MAX_ENTRIES")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			return nil, fmt.Errorf("invalid CANDLE_CACHE_MAX_ENTRIES: %q (must be a positive integer)", raw)
		}
		candleCacheMaxEntries = parsed
	}

	yfinanceEnabled := false
	if raw := strings.TrimSpace(getenv("YFINANCE_ENABLED")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid YFINANCE_ENABLED: %q (must be true or false)", raw)
		}
		yfinanceEnabled = parsed
	}

	yfinanceURL := strings.TrimSpace(getenv("YFINANCE_URL"))
	if yfinanceURL == "" {
		yfinanceURL = DefaultYFinanceURL
	}
	if parsed, err := url.Parse(yfinanceURL); err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("malformed YFINANCE_URL: must be an absolute URL with scheme and host")
	}

	yfinanceTimeout := DefaultYFinanceTimeout
	if raw := strings.TrimSpace(getenv("YFINANCE_TIMEOUT")); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed <= 0 {
			return nil, fmt.Errorf("invalid YFINANCE_TIMEOUT: %q (must be a positive duration like 10s)", raw)
		}
		yfinanceTimeout = parsed
	}

	upstoxClientID := strings.TrimSpace(getenv("UPSTOX_CLIENT_ID"))
	upstoxClientSecret := strings.TrimSpace(getenv("UPSTOX_CLIENT_SECRET"))
	upstoxRedirectURI := strings.TrimSpace(getenv("UPSTOX_REDIRECT_URI"))
	if upstoxRedirectURI != "" {
		parsedRedirect, err := url.Parse(upstoxRedirectURI)
		if err != nil || parsedRedirect.Scheme == "" || parsedRedirect.Host == "" {
			return nil, fmt.Errorf("malformed UPSTOX_REDIRECT_URI: must be an absolute URL with scheme and host")
		}
	}

	tokenEncKey := strings.TrimSpace(getenv("TOKEN_ENC_KEY"))
	if tokenEncKey != "" {
		if _, err := auth.ParseEncryptionKey(tokenEncKey); err != nil {
			return nil, fmt.Errorf("invalid TOKEN_ENC_KEY: %w", err)
		}
	}

	upstoxFrontendSettingsURL := strings.TrimSpace(getenv("UPSTOX_FRONTEND_SETTINGS_URL"))
	if upstoxFrontendSettingsURL == "" {
		upstoxFrontendSettingsURL = defaultUpstoxFrontendSettingsURL
	}

	engineIndicatorsURL := strings.TrimSpace(getenv("ENGINE_INDICATORS_URL"))
	if engineIndicatorsURL == "" {
		engineIndicatorsURL = "http://localhost:9102"
	}
	if parsedIndicators, err := url.Parse(engineIndicatorsURL); err != nil || parsedIndicators.Scheme == "" || parsedIndicators.Host == "" {
		return nil, fmt.Errorf("malformed ENGINE_INDICATORS_URL: must be an absolute URL with scheme and host")
	}

	return &Config{
		DatabaseURL:               dbURL,
		RedisURL:                  redisURL,
		APIAddr:                   apiAddr,
		LogLevel:                  logLevel,
		LogLevelStr:               strings.ToLower(logLevelStr),
		Env:                       env,
		DBDiskBudgetBytes:         dbDiskBudgetBytes,
		CandleAutoHotTail:         candleAutoHotTail,
		CandleWritebackWorkers:    candleWritebackWorkers,
		CandleWritebackQueueSize:  candleWritebackQueueSize,
		CandleWritebackTimeout:    candleWritebackTimeout,
		CandleCacheTTL:            candleCacheTTL,
		CandleCacheMaxEntries:     candleCacheMaxEntries,
		YFinanceEnabled:           yfinanceEnabled,
		YFinanceURL:               yfinanceURL,
		YFinanceTimeout:           yfinanceTimeout,
		UpstoxClientID:            upstoxClientID,
		UpstoxClientSecret:        upstoxClientSecret,
		UpstoxRedirectURI:         upstoxRedirectURI,
		TokenEncKey:               tokenEncKey,
		UpstoxFrontendSettingsURL: upstoxFrontendSettingsURL,
		EngineIndicatorsURL:       engineIndicatorsURL,
	}, nil
}
