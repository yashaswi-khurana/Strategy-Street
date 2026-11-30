package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

type checkStatus string

const (
	statusPass checkStatus = "PASS"
	statusFail checkStatus = "FAIL"
)

type checkResult struct {
	Name   string
	Status checkStatus
	Detail string
}

var migrationFileRe = regexp.MustCompile(`^(\d+)_.*\.up\.sql$`)

func main() {
	envPath := flag.String("env", "../.env", "Path to .env file")
	migrationsDir := flag.String("migrations", "../db/migrations", "Path to SQL migrations directory")
	dbURLFlag := flag.String("db", "", "Database URL override")
	redisURLFlag := flag.String("redis", "", "Redis URL override")
	apiURLFlag := flag.String("api", "http://localhost:8080", "API base URL")
	requireToken := flag.Bool("require-token", false, "Fail if Upstox token is missing or expired")
	flag.Parse()

	dbURL := firstNonEmpty(*dbURLFlag, os.Getenv("DATABASE_URL"), "postgres://postgres:postgres@localhost:5433/strategystreet?sslmode=disable")
	redisURL := firstNonEmpty(*redisURLFlag, os.Getenv("REDIS_URL"), "redis://localhost:6379/0")
	apiURL := *apiURLFlag
	if apiAddr := strings.TrimSpace(os.Getenv("API_ADDR")); apiAddr != "" && apiURL == "http://localhost:8080" {
		if strings.HasPrefix(apiAddr, ":") {
			apiURL = "http://localhost" + apiAddr
		} else {
			apiURL = "http://" + strings.Replace(apiAddr, "0.0.0.0:", "localhost:", 1)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	results := runChecks(ctx, doctorConfig{
		envPath:       *envPath,
		migrationsDir: *migrationsDir,
		dbURL:         dbURL,
		redisURL:      redisURL,
		apiURL:        apiURL,
		requireToken:  *requireToken,
	})

	failed := printTable(os.Stdout, results)
	if failed > 0 {
		fmt.Fprintf(os.Stderr, "\ndoctor: %d check(s) failed\n", failed)
		os.Exit(1)
	}
	fmt.Println("\ndoctor: all checks passed")
}

type doctorConfig struct {
	envPath       string
	migrationsDir string
	dbURL         string
	redisURL      string
	apiURL        string
	requireToken  bool
}

func runChecks(ctx context.Context, cfg doctorConfig) []checkResult {
	var out []checkResult

	// 1. Config check
	if _, err := os.Stat(cfg.envPath); err == nil {
		out = append(out, checkResult{Name: "config:.env", Status: statusPass, Detail: cfg.envPath + " present"})
	} else if os.Getenv("DATABASE_URL") != "" && os.Getenv("REDIS_URL") != "" {
		out = append(out, checkResult{Name: "config:.env", Status: statusPass, Detail: "env vars set in environment"})
	} else {
		out = append(out, checkResult{Name: "config:.env", Status: statusFail, Detail: cfg.envPath + " missing (run: cp .env.example .env)"})
	}

	// 2. Runtime versions
	out = append(out, checkBinary("version:go", "go", "version"))
	out = append(out, checkBinary("version:python3", "python3", "--version"))
	out = append(out, checkBinary("version:node", "node", "--version"))

	// 3. Postgres connectivity + migrations + token status
	pool, err := pgxpool.New(ctx, cfg.dbURL)
	if err != nil {
		out = append(out, checkResult{Name: "db:connect", Status: statusFail, Detail: err.Error()})
		out = append(out, checkResult{Name: "db:migrations", Status: statusFail, Detail: "skipped (no DB connection)"})
		out = append(out, checkResult{Name: "upstox:token", Status: statusFail, Detail: "skipped (no DB connection)"})
	} else {
		defer pool.Close()
		if err := pool.Ping(ctx); err != nil {
			out = append(out, checkResult{Name: "db:connect", Status: statusFail, Detail: err.Error()})
			out = append(out, checkResult{Name: "db:migrations", Status: statusFail, Detail: "skipped (DB ping failed)"})
			out = append(out, checkResult{Name: "upstox:token", Status: statusFail, Detail: "skipped (DB ping failed)"})
		} else {
			out = append(out, checkResult{Name: "db:connect", Status: statusPass, Detail: "TimescaleDB/Postgres reachable"})
			out = append(out, checkMigrations(ctx, pool, cfg.migrationsDir))
			out = append(out, checkTokenStatus(ctx, pool, cfg.requireToken))
		}
	}

	// 4. Redis connectivity
	opt, err := redis.ParseURL(cfg.redisURL)
	if err != nil {
		out = append(out, checkResult{Name: "redis:connect", Status: statusFail, Detail: err.Error()})
	} else {
		rc := redis.NewClient(opt)
		defer rc.Close()
		if err := rc.Ping(ctx).Err(); err != nil {
			out = append(out, checkResult{Name: "redis:connect", Status: statusFail, Detail: err.Error()})
		} else {
			out = append(out, checkResult{Name: "redis:connect", Status: statusPass, Detail: "Redis PONG"})
		}
	}

	// 5. Ports & API readiness
	out = append(out, checkPort("port:postgres", extractHostPort(cfg.dbURL, "localhost:5433")))
	out = append(out, checkPort("port:redis", extractHostPort(cfg.redisURL, "localhost:6379")))
	out = append(out, checkAPIReady(ctx, cfg.apiURL))

	return out
}

func checkBinary(name, bin, arg string) checkResult {
	path, err := exec.LookPath(bin)
	if err != nil {
		return checkResult{Name: name, Status: statusFail, Detail: bin + " not found in PATH"}
	}
	cmd := exec.Command(path, arg)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return checkResult{Name: name, Status: statusFail, Detail: strings.TrimSpace(string(out))}
	}
	firstLine := strings.SplitN(strings.TrimSpace(string(out)), "\n", 2)[0]
	return checkResult{Name: name, Status: statusPass, Detail: firstLine}
}

func checkMigrations(ctx context.Context, pool *pgxpool.Pool, dir string) checkResult {
	expected, err := latestMigrationVersion(dir)
	if err != nil {
		return checkResult{Name: "db:migrations", Status: statusFail, Detail: err.Error()}
	}
	var version int
	var dirty bool
	err = pool.QueryRow(ctx, "SELECT version, dirty FROM schema_migrations LIMIT 1;").Scan(&version, &dirty)
	if err != nil {
		return checkResult{Name: "db:migrations", Status: statusFail, Detail: "schema_migrations query failed: " + err.Error()}
	}
	if dirty {
		return checkResult{Name: "db:migrations", Status: statusFail, Detail: fmt.Sprintf("version %d is DIRTY", version)}
	}
	if version < expected {
		return checkResult{Name: "db:migrations", Status: statusFail, Detail: fmt.Sprintf("at v%d, expected v%d (run: make migrate-up)", version, expected)}
	}
	return checkResult{Name: "db:migrations", Status: statusPass, Detail: fmt.Sprintf("v%d (up to date)", version)}
}

func checkTokenStatus(ctx context.Context, pool *pgxpool.Pool, requireToken bool) checkResult {
	var expiresAt time.Time
	err := pool.QueryRow(ctx, "SELECT expires_at FROM upstox_tokens ORDER BY updated_at DESC LIMIT 1;").Scan(&expiresAt)
	if err != nil {
		if requireToken {
			return checkResult{Name: "upstox:token", Status: statusFail, Detail: "missing (re-auth required)"}
		}
		return checkResult{Name: "upstox:token", Status: statusPass, Detail: "missing (demo/offline mode OK)"}
	}
	if time.Now().UTC().After(expiresAt) {
		if requireToken {
			return checkResult{Name: "upstox:token", Status: statusFail, Detail: "expired at " + expiresAt.Format(time.RFC3339)}
		}
		return checkResult{Name: "upstox:token", Status: statusPass, Detail: "expired (demo/offline mode OK)"}
	}
	return checkResult{Name: "upstox:token", Status: statusPass, Detail: "valid until " + expiresAt.Format(time.RFC3339)}
}

func checkPort(name, addr string) checkResult {
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return checkResult{Name: name, Status: statusFail, Detail: addr + " unreachable"}
	}
	_ = conn.Close()
	return checkResult{Name: name, Status: statusPass, Detail: addr + " listening"}
}

func checkAPIReady(ctx context.Context, baseURL string) checkResult {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/readyz", nil)
	if err != nil {
		return checkResult{Name: "api:readyz", Status: statusFail, Detail: err.Error()}
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return checkResult{Name: "api:readyz", Status: statusFail, Detail: err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return checkResult{Name: "api:readyz", Status: statusFail, Detail: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}
	return checkResult{Name: "api:readyz", Status: statusPass, Detail: "HTTP 200 ready"}
}

func latestMigrationVersion(dir string) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, fmt.Errorf("read migrations dir %s: %w", dir, err)
	}
	maxVer := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := migrationFileRe.FindStringSubmatch(filepath.Base(e.Name()))
		if len(m) == 2 {
			v, err := strconv.Atoi(m[1])
			if err == nil && v > maxVer {
				maxVer = v
			}
		}
	}
	if maxVer == 0 {
		return 0, fmt.Errorf("no migrations found in %s", dir)
	}
	return maxVer, nil
}

func extractHostPort(rawURL, fallback string) string {
	idx := strings.Index(rawURL, "@")
	rest := rawURL
	if idx >= 0 {
		rest = rawURL[idx+1:]
	} else if schemeIdx := strings.Index(rawURL, "://"); schemeIdx >= 0 {
		rest = rawURL[schemeIdx+3:]
	}
	if slashIdx := strings.IndexAny(rest, "/?"); slashIdx >= 0 {
		rest = rest[:slashIdx]
	}
	if strings.Contains(rest, ":") {
		return rest
	}
	return fallback
}

func printTable(w io.Writer, results []checkResult) int {
	fmt.Fprintf(w, "%-18s %-6s %s\n", "CHECK", "STATUS", "DETAIL")
	fmt.Fprintf(w, "%-18s %-6s %s\n", strings.Repeat("-", 18), strings.Repeat("-", 6), strings.Repeat("-", 40))
	failed := 0
	for _, r := range results {
		if r.Status == statusFail {
			failed++
		}
		fmt.Fprintf(w, "%-18s %-6s %s\n", r.Name, r.Status, r.Detail)
	}
	return failed
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
