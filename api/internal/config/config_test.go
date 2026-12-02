package config_test

import (
	"log/slog"
	"testing"
	"time"

	"github.com/strategy-street/api/internal/config"
)

func TestLoadFromEnv(t *testing.T) {
	tests := []struct {
		name        string
		env         map[string]string
		wantErr     bool
		errContains string
		check       func(t *testing.T, cfg *config.Config)
	}{
		{
			name: "valid minimal configuration with defaults",
			env: map[string]string{
				"DATABASE_URL": "postgres://user:pass@localhost:5432/mydb?sslmode=disable",
				"REDIS_URL":    "redis://localhost:6379/0",
			},
			wantErr: false,
			check: func(t *testing.T, cfg *config.Config) {
				if cfg.APIAddr != "0.0.0.0:8080" {
					t.Errorf("expected default APIAddr 0.0.0.0:8080, got %q", cfg.APIAddr)
				}
				if cfg.LogLevel != slog.LevelInfo {
					t.Errorf("expected default LogLevel LevelInfo, got %v", cfg.LogLevel)
				}
				if cfg.Env != "local" {
					t.Errorf("expected default Env 'local', got %q", cfg.Env)
				}
				if cfg.DBDiskBudgetBytes != config.DefaultDBDiskBudgetBytes {
					t.Errorf("expected default DBDiskBudgetBytes %d, got %d", config.DefaultDBDiskBudgetBytes, cfg.DBDiskBudgetBytes)
				}
				if cfg.CandleAutoHotTail != config.DefaultCandleAutoHotTail {
					t.Errorf("expected default CandleAutoHotTail %s, got %s", config.DefaultCandleAutoHotTail, cfg.CandleAutoHotTail)
				}
				if cfg.CandleWritebackWorkers != config.DefaultCandleWritebackWorkers {
					t.Errorf("expected default CandleWritebackWorkers %d, got %d", config.DefaultCandleWritebackWorkers, cfg.CandleWritebackWorkers)
				}
				if cfg.CandleWritebackQueueSize != config.DefaultCandleWritebackQueueSize {
					t.Errorf("expected default CandleWritebackQueueSize %d, got %d", config.DefaultCandleWritebackQueueSize, cfg.CandleWritebackQueueSize)
				}
				if cfg.CandleWritebackTimeout != config.DefaultCandleWritebackTimeout {
					t.Errorf("expected default CandleWritebackTimeout %s, got %s", config.DefaultCandleWritebackTimeout, cfg.CandleWritebackTimeout)
				}
				if cfg.UpstoxFrontendSettingsURL != "/settings" {
					t.Errorf("expected default UpstoxFrontendSettingsURL '/settings', got %q", cfg.UpstoxFrontendSettingsURL)
				}
				if cfg.UpstoxEnabled() {
					t.Errorf("expected UpstoxEnabled() to be false when Upstox vars are unset")
				}
			},
		},
		{
			name: "valid explicit configuration",
			env: map[string]string{
				"DATABASE_URL": "postgresql://postgres:secret@127.0.0.1:5432/testdb",
				"REDIS_URL":    "rediss://127.0.0.1:6380/1",
				"API_ADDR":     "127.0.0.1:9090",
				"LOG_LEVEL":    "debug",
				"ENV":          "production",
			},
			wantErr: false,
			check: func(t *testing.T, cfg *config.Config) {
				if cfg.APIAddr != "127.0.0.1:9090" {
					t.Errorf("expected APIAddr 127.0.0.1:9090, got %q", cfg.APIAddr)
				}
				if cfg.LogLevel != slog.LevelDebug {
					t.Errorf("expected LogLevel LevelDebug, got %v", cfg.LogLevel)
				}
				if cfg.Env != "production" {
					t.Errorf("expected Env 'production', got %q", cfg.Env)
				}
			},
		},
		{
			name: "explicit DB_DISK_BUDGET_BYTES",
			env: map[string]string{
				"DATABASE_URL":         "postgres://user:pass@localhost:5432/mydb",
				"REDIS_URL":            "redis://localhost:6379/0",
				"DB_DISK_BUDGET_BYTES": "10737418240",
			},
			wantErr: false,
			check: func(t *testing.T, cfg *config.Config) {
				if cfg.DBDiskBudgetBytes != 10*1024*1024*1024 {
					t.Errorf("expected DBDiskBudgetBytes 10 GiB, got %d", cfg.DBDiskBudgetBytes)
				}
			},
		},
		{
			name: "explicit CANDLE_AUTO_HOT_TAIL",
			env: map[string]string{
				"DATABASE_URL":         "postgres://user:pass@localhost:5432/mydb",
				"REDIS_URL":            "redis://localhost:6379/0",
				"CANDLE_AUTO_HOT_TAIL": "24h",
			},
			wantErr: false,
			check: func(t *testing.T, cfg *config.Config) {
				if cfg.CandleAutoHotTail != 24*time.Hour {
					t.Errorf("expected CandleAutoHotTail 24h, got %s", cfg.CandleAutoHotTail)
				}
			},
		},
		{
			name: "explicit CANDLE_WRITEBACK settings",
			env: map[string]string{
				"DATABASE_URL":                "postgres://user:pass@localhost:5432/mydb",
				"REDIS_URL":                   "redis://localhost:6379/0",
				"CANDLE_WRITEBACK_WORKERS":    "4",
				"CANDLE_WRITEBACK_QUEUE_SIZE": "64",
				"CANDLE_WRITEBACK_TIMEOUT":    "30s",
			},
			wantErr: false,
			check: func(t *testing.T, cfg *config.Config) {
				if cfg.CandleWritebackWorkers != 4 || cfg.CandleWritebackQueueSize != 64 || cfg.CandleWritebackTimeout != 30*time.Second {
					t.Errorf("unexpected writeback config: %d/%d/%s", cfg.CandleWritebackWorkers, cfg.CandleWritebackQueueSize, cfg.CandleWritebackTimeout)
				}
			},
		},
		{
			name: "invalid CANDLE_WRITEBACK_WORKERS",
			env: map[string]string{
				"DATABASE_URL":             "postgres://user:pass@localhost:5432/mydb",
				"REDIS_URL":                "redis://localhost:6379/0",
				"CANDLE_WRITEBACK_WORKERS": "0",
			},
			wantErr:     true,
			errContains: "invalid CANDLE_WRITEBACK_WORKERS",
		},
		{
			name: "invalid CANDLE_AUTO_HOT_TAIL",
			env: map[string]string{
				"DATABASE_URL":         "postgres://user:pass@localhost:5432/mydb",
				"REDIS_URL":            "redis://localhost:6379/0",
				"CANDLE_AUTO_HOT_TAIL": "7 days",
			},
			wantErr:     true,
			errContains: "invalid CANDLE_AUTO_HOT_TAIL",
		},
		{
			name: "invalid DB_DISK_BUDGET_BYTES",
			env: map[string]string{
				"DATABASE_URL":         "postgres://user:pass@localhost:5432/mydb",
				"REDIS_URL":            "redis://localhost:6379/0",
				"DB_DISK_BUDGET_BYTES": "50GB",
			},
			wantErr:     true,
			errContains: "invalid DB_DISK_BUDGET_BYTES",
		},
		{
			name: "missing DATABASE_URL",
			env: map[string]string{
				"REDIS_URL": "redis://localhost:6379",
			},
			wantErr:     true,
			errContains: "missing required environment variable: DATABASE_URL",
		},
		{
			name: "missing REDIS_URL",
			env: map[string]string{
				"DATABASE_URL": "postgres://user:pass@localhost:5432/mydb",
			},
			wantErr:     true,
			errContains: "missing required environment variable: REDIS_URL",
		},
		{
			name: "malformed DATABASE_URL - invalid scheme",
			env: map[string]string{
				"DATABASE_URL": "mysql://user:pass@localhost:3306/mydb",
				"REDIS_URL":    "redis://localhost:6379",
			},
			wantErr:     true,
			errContains: "malformed DATABASE_URL",
		},
		{
			name: "malformed DATABASE_URL - missing host",
			env: map[string]string{
				"DATABASE_URL": "postgres:///mydb",
				"REDIS_URL":    "redis://localhost:6379",
			},
			wantErr:     true,
			errContains: "malformed DATABASE_URL",
		},
		{
			name: "malformed DATABASE_URL - invalid port",
			env: map[string]string{
				"DATABASE_URL": "postgres://user:pass@localhost:99999999/mydb",
				"REDIS_URL":    "redis://localhost:6379",
			},
			wantErr:     true,
			errContains: "malformed DATABASE_URL",
		},
		{
			name: "malformed REDIS_URL - invalid scheme",
			env: map[string]string{
				"DATABASE_URL": "postgres://user:pass@localhost:5432/mydb",
				"REDIS_URL":    "http://localhost:6379",
			},
			wantErr:     true,
			errContains: "malformed REDIS_URL",
		},
		{
			name: "malformed REDIS_URL - invalid port",
			env: map[string]string{
				"DATABASE_URL": "postgres://user:pass@localhost:5432/mydb",
				"REDIS_URL":    "redis://localhost:99999999/0",
			},
			wantErr:     true,
			errContains: "malformed REDIS_URL",
		},
		{
			name: "invalid LOG_LEVEL",
			env: map[string]string{
				"DATABASE_URL": "postgres://user:pass@localhost:5432/mydb",
				"REDIS_URL":    "redis://localhost:6379",
				"LOG_LEVEL":    "nonexistent",
			},
			wantErr:     true,
			errContains: "invalid LOG_LEVEL",
		},
		{
			name: "valid upstox configuration",
			env: map[string]string{
				"DATABASE_URL":                 "postgres://user:pass@localhost:5432/mydb",
				"REDIS_URL":                    "redis://localhost:6379",
				"UPSTOX_CLIENT_ID":             "client-123",
				"UPSTOX_CLIENT_SECRET":         "secret-456",
				"UPSTOX_REDIRECT_URI":          "http://localhost:8080/api/v1/admin/upstox/callback",
				"TOKEN_ENC_KEY":                "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
				"UPSTOX_FRONTEND_SETTINGS_URL": "http://localhost:3000/settings",
			},
			wantErr: false,
			check: func(t *testing.T, cfg *config.Config) {
				if !cfg.UpstoxEnabled() {
					t.Fatalf("expected UpstoxEnabled() to be true")
				}
				if cfg.UpstoxClientID != "client-123" {
					t.Errorf("expected UpstoxClientID 'client-123', got %q", cfg.UpstoxClientID)
				}
				if cfg.UpstoxRedirectURI != "http://localhost:8080/api/v1/admin/upstox/callback" {
					t.Errorf("unexpected UpstoxRedirectURI: %q", cfg.UpstoxRedirectURI)
				}
				if cfg.UpstoxFrontendSettingsURL != "http://localhost:3000/settings" {
					t.Errorf("expected UpstoxFrontendSettingsURL 'http://localhost:3000/settings', got %q", cfg.UpstoxFrontendSettingsURL)
				}
			},
		},
		{
			name: "invalid TOKEN_ENC_KEY",
			env: map[string]string{
				"DATABASE_URL":  "postgres://user:pass@localhost:5432/mydb",
				"REDIS_URL":     "redis://localhost:6379",
				"TOKEN_ENC_KEY": "too-short",
			},
			wantErr:     true,
			errContains: "invalid TOKEN_ENC_KEY",
		},
		{
			name: "malformed UPSTOX_REDIRECT_URI",
			env: map[string]string{
				"DATABASE_URL":        "postgres://user:pass@localhost:5432/mydb",
				"REDIS_URL":           "redis://localhost:6379",
				"UPSTOX_REDIRECT_URI": "/relative/callback",
			},
			wantErr:     true,
			errContains: "malformed UPSTOX_REDIRECT_URI",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lookup := func(key string) string {
				return tt.env[key]
			}
			cfg, err := config.LoadFromEnv(lookup)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tt.errContains)
				}
				if tt.errContains != "" && !contains(err.Error(), tt.errContains) {
					t.Fatalf("expected error containing %q, got %q", tt.errContains, err.Error())
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.check != nil {
				tt.check(t, cfg)
			}
		})
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(substr) == 0 || (len(s) > 0 && indexOf(s, substr) >= 0))
}

func indexOf(s, substr string) int {
	for i := 0; i+len(substr) <= len(s); i++ {
		if s[i:i+len(substr)] == substr {
			return i
		}
	}
	return -1
}
