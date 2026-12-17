// Command cagg-repair performs a one-time, idempotent repair of the TimescaleDB
// continuous aggregates used for candle timeframes.
//
// It refreshes only continuous aggregates, in hierarchy order, over chunked
// time windows. It never writes to a continuous aggregate directly, never
// touches raw candles_1m rows, and never runs as part of a migration.
//
// Re-running the same range is safe and is the resume mechanism: every step is
// an idempotent CALL refresh_continuous_aggregate(...).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/strategy-street/api/internal/store/candles"
)

const (
	defaultChunkDays = 30
	defaultDBURL     = "postgres://postgres:postgres@localhost:5433/strategystreet?sslmode=disable"
)

// ErrNoData reports that the selected stock scope has no raw 1m candles.
var ErrNoData = errors.New("no candles_1m data for the selected scope")

// CaggView is one continuous aggregate, the relation it reads from, and the
// guard band needed so refresh windows cover whole buckets.
//
// refresh_continuous_aggregate rejects windows shorter than roughly two
// buckets ("refresh window too small") and does not materialize partially
// covered buckets. Pad therefore covers one full bucket on each side of the
// requested chunk.
type CaggView struct {
	Name   string
	Source string
	// Pad expands each refresh window so the buckets intersecting the requested
	// chunk are fully contained. TimescaleDB will not materialize a partially
	// covered bucket, so macro views need a whole-bucket guard band.
	Pad time.Duration
}

// caggHierarchy is the canonical refresh order. Parents always precede the
// children that read from them. Do not reorder without updating the tests.
var caggHierarchy = []CaggView{
	{Name: "candles_3m", Source: "candles_1m", Pad: 3 * time.Minute},
	{Name: "candles_5m", Source: "candles_1m", Pad: 5 * time.Minute},
	{Name: "candles_10m", Source: "candles_1m", Pad: 10 * time.Minute},
	{Name: "candles_15m", Source: "candles_1m", Pad: 15 * time.Minute},
	{Name: "candles_30m", Source: "candles_1m", Pad: 30 * time.Minute},
	{Name: "candles_1h", Source: "candles_1m", Pad: time.Hour},
	{Name: "candles_3h", Source: "candles_1m", Pad: 3 * time.Hour},
	{Name: "candles_1d", Source: "candles_1m", Pad: 24 * time.Hour},
	{Name: "candles_15d", Source: "candles_1d", Pad: 15 * 24 * time.Hour},
	{Name: "candles_1mo", Source: "candles_1d", Pad: 31 * 24 * time.Hour},
	{Name: "candles_6mo", Source: "candles_1d", Pad: 183 * 24 * time.Hour},
	{Name: "candles_1y", Source: "candles_1d", Pad: 365 * 24 * time.Hour},
}

// Stock is the minimal stock identity used for scoping/validation output.
type Stock struct {
	ID     int
	Symbol string
}

// TimeRange is a half-open refresh window [Start, End).
type TimeRange struct {
	Start time.Time
	End   time.Time
}

// RunConfig is the CLI-independent form of the command flags.
type RunConfig struct {
	From       string
	To         string
	Symbol     string
	Timeframes string
	DryRun     bool
	ChunkDays  int
}

// MetaStore resolves the stock scope and default data range.
type MetaStore interface {
	ActiveStocks(ctx context.Context, symbol string) ([]Stock, error)
	DataRange(ctx context.Context, stockID int) (from, to time.Time, ok bool, err error)
}

// Executor performs the two database operations the repair needs.
type Executor interface {
	Refresh(ctx context.Context, view string, from, to time.Time) error
	CountRows(ctx context.Context, view string, from, to time.Time, stockID int) (int64, error)
}

// Plan is the fully resolved, deterministic list of refresh work.
type Plan struct {
	Stocks    []Stock
	Chunks    []TimeRange
	Views     []CaggView
	CountRows bool
}

func (p Plan) totalSteps() int {
	return len(p.Chunks) * len(p.Views)
}

// stepRange returns the refresh window for one view in one base chunk. The
// padding includes whole buckets that straddle the chunk boundaries.
func stepRange(chunk TimeRange, view CaggView) TimeRange {
	return TimeRange{
		Start: chunk.Start.Add(-view.Pad),
		End:   chunk.End.Add(view.Pad),
	}
}

func main() {
	log.SetFlags(0)

	var (
		fromFlag      = flag.String("from", "", "Start of the repair window (YYYY-MM-DD in IST, or RFC3339). Defaults to the earliest 1m bar in scope.")
		toFlag        = flag.String("to", "", "End of the repair window. A date (YYYY-MM-DD) is inclusive; RFC3339 is exclusive. Defaults to the latest 1m bar in scope.")
		symbolFlag    = flag.String("symbol", "", "Stock symbol to scope validation/row-count reporting (case-insensitive). Defaults to all active stocks.")
		tfFlag        = flag.String("tf", "", "Comma-separated CAGG timeframes (3m,5m,10m,15m,30m,1h,3h,1d,15d,1mo,6mo,1y). Defaults to all.")
		dryRunFlag    = flag.Bool("dry-run", false, "Print the refresh plan without executing any CALL.")
		chunkDaysFlag = flag.Int("chunk-days", defaultChunkDays, "Calendar days per refresh chunk.")
		dbURLFlag     = flag.String("db", "", "Database URL (defaults to DATABASE_URL or localhost:5433).")
	)

	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), `Usage: cagg-repair [flags]

Refreshes continuous aggregates in hierarchy order, one chunk at a time.
Raw 1m candles are never deleted or rewritten.

Examples:
  cagg-repair --from=2026-01-01 --to=2026-01-31
  cagg-repair --from=2026-01-01 --to=2026-01-31 --symbol=TCS --dry-run
  cagg-repair --from=2026-01-01 --to=2026-12-31 --tf=1d,1y --chunk-days=7

Flags:
`)
		flag.PrintDefaults()
	}
	flag.Parse()

	if *chunkDaysFlag <= 0 {
		log.Fatalf("cagg-repair: --chunk-days must be a positive integer, got %d", *chunkDaysFlag)
	}

	dbURL := strings.TrimSpace(*dbURLFlag)
	if dbURL == "" {
		dbURL = strings.TrimSpace(os.Getenv("DATABASE_URL"))
	}
	if dbURL == "" {
		dbURL = defaultDBURL
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		log.Fatalf("cagg-repair: invalid database URL: %v", err)
	}
	defer pool.Close()

	if err := pool.Ping(ctx); err != nil {
		log.Fatalf("cagg-repair: database ping failed: %v", err)
	}

	cfg := RunConfig{
		From:       *fromFlag,
		To:         *toFlag,
		Symbol:     *symbolFlag,
		Timeframes: *tfFlag,
		DryRun:     *dryRunFlag,
		ChunkDays:  *chunkDaysFlag,
	}

	if err := Run(ctx, cfg, &pgMetaStore{pool: pool}, &pgExecutor{pool: pool}, os.Stdout); err != nil {
		log.Fatalf("cagg-repair: %v", err)
	}
}

// Run resolves the plan and either prints it (dry-run) or executes it.
func Run(ctx context.Context, cfg RunConfig, meta MetaStore, ex Executor, out io.Writer) error {
	if cfg.ChunkDays <= 0 {
		return fmt.Errorf("chunk-days must be a positive integer, got %d", cfg.ChunkDays)
	}

	from, fromSet, err := parseBoundary(cfg.From, false)
	if err != nil {
		return fmt.Errorf("--from: %w", err)
	}
	to, toSet, err := parseBoundary(cfg.To, true)
	if err != nil {
		return fmt.Errorf("--to: %w", err)
	}

	stocks, err := meta.ActiveStocks(ctx, cfg.Symbol)
	if err != nil {
		return err
	}
	if len(stocks) == 0 {
		return errors.New("no active stocks matched the requested scope")
	}

	// DataRange validates that the scope actually has raw data and supplies
	// defaults when --from/--to are omitted.
	stockID := 0
	if len(stocks) == 1 {
		stockID = stocks[0].ID
	}
	dataMin, dataMax, ok, err := meta.DataRange(ctx, stockID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: %s", ErrNoData, scopeLabel(stocks))
	}
	if !fromSet {
		from = dataMin
	}
	if !toSet {
		to = dataMax
	}
	if !from.Before(to) {
		return fmt.Errorf("invalid repair window: from (%s) must be before to (%s)", from.Format(time.RFC3339), to.Format(time.RFC3339))
	}

	views, err := resolveViews(cfg.Timeframes)
	if err != nil {
		return err
	}
	chunks, err := buildChunks(from, to, cfg.ChunkDays)
	if err != nil {
		return err
	}

	plan := Plan{
		Stocks:    stocks,
		Chunks:    chunks,
		Views:     views,
		CountRows: len(stocks) == 1,
	}

	if cfg.DryRun {
		printPlan(out, plan, cfg.ChunkDays)
		return nil
	}

	fmt.Fprintf(out, "==> CAGG repair: %s, %d chunk(s) of %d day(s), %d view(s), %d refresh call(s)\n",
		scopeLabel(plan.Stocks), len(plan.Chunks), cfg.ChunkDays, len(plan.Views), plan.totalSteps())
	fmt.Fprintf(out, "    view order: %s\n", strings.Join(viewNames(plan.Views), " -> "))
	fmt.Fprintf(out, "    note: per-view padding includes whole buckets that straddle chunk boundaries.\n")
	fmt.Fprintf(out, "    note: refresh_continuous_aggregate refreshes every stock in each window; --symbol scopes validation/counts only.\n")

	if err := Execute(ctx, ex, plan, out); err != nil {
		return err
	}

	fmt.Fprintf(out, "==> CAGG repair complete: %d refresh call(s). Re-run the same range to resume or verify (idempotent).\n", plan.totalSteps())
	return nil
}

// Execute refreshes each chunk in hierarchy order. The padded per-view window
// always contains the buckets that intersect the chunk.
func Execute(ctx context.Context, ex Executor, plan Plan, out io.Writer) error {
	total := plan.totalSteps()
	done := 0

	for chunkIndex, chunk := range plan.Chunks {
		for viewIndex, view := range plan.Views {
			done++
			window := stepRange(chunk, view)

			var before, after int64 = -1, -1
			if plan.CountRows {
				var err error
				before, err = ex.CountRows(ctx, view.Name, window.Start, window.End, plan.Stocks[0].ID)
				if err != nil {
					return fmt.Errorf("count %s rows before refresh: %w", view.Name, err)
				}
			}

			started := time.Now()
			if err := ex.Refresh(ctx, view.Name, window.Start, window.End); err != nil {
				return fmt.Errorf("refresh %s [%s, %s) failed; re-run the same range to resume: %w",
					view.Name,
					window.Start.Format(time.RFC3339),
					window.End.Format(time.RFC3339),
					err,
				)
			}

			if plan.CountRows {
				var err error
				after, err = ex.CountRows(ctx, view.Name, window.Start, window.End, plan.Stocks[0].ID)
				if err != nil {
					return fmt.Errorf("count %s rows after refresh: %w", view.Name, err)
				}
			}

			elapsed := time.Since(started).Round(time.Millisecond)
			if plan.CountRows {
				fmt.Fprintf(out, "[%d/%d] stock=%s chunk=%d/%d view=%d/%d %-11s range=[%s, %s) rows_before=%d rows_after=%d elapsed=%s\n",
					done, total, scopeLabel(plan.Stocks),
					chunkIndex+1, len(plan.Chunks),
					viewIndex+1, len(plan.Views), view.Name,
					window.Start.Format(time.RFC3339), window.End.Format(time.RFC3339),
					before, after, elapsed)
			} else {
				fmt.Fprintf(out, "[%d/%d] stock=%s chunk=%d/%d view=%d/%d %-11s range=[%s, %s) rows=skipped(multi-stock) elapsed=%s\n",
					done, total, scopeLabel(plan.Stocks),
					chunkIndex+1, len(plan.Chunks),
					viewIndex+1, len(plan.Views), view.Name,
					window.Start.Format(time.RFC3339), window.End.Format(time.RFC3339),
					elapsed)
			}
		}
	}

	return nil
}

// printPlan renders the exact CALLs without connecting to a write path.
func printPlan(out io.Writer, plan Plan, chunkDays int) {
	fmt.Fprintf(out, "==> DRY RUN: CAGG repair plan\n")
	fmt.Fprintf(out, "    stock_scope: %s\n", scopeLabel(plan.Stocks))
	fmt.Fprintf(out, "    base_chunk_days: %d\n", chunkDays)
	fmt.Fprintf(out, "    view_order:  %s\n", strings.Join(viewNames(plan.Views), " -> "))
	fmt.Fprintf(out, "    note: each view's window is padded to include whole buckets; refresh_continuous_aggregate refreshes every stock in each window; --symbol scopes validation/counts only.\n")

	for ci, chunk := range plan.Chunks {
		fmt.Fprintf(out, "  chunk %d/%d base=[%s, %s)\n",
			ci+1, len(plan.Chunks),
			chunk.Start.Format(time.RFC3339), chunk.End.Format(time.RFC3339))
		for _, view := range plan.Views {
			window := stepRange(chunk, view)
			fmt.Fprintf(out, "    CALL refresh_continuous_aggregate('%s', '%s'::timestamptz, '%s'::timestamptz);\n",
				view.Name, window.Start.Format(time.RFC3339), window.End.Format(time.RFC3339))
		}
	}

	fmt.Fprintf(out, "==> No writes performed (dry-run). %d refresh call(s) planned.\n", plan.totalSteps())
}

// parseBoundary accepts a date (interpreted in IST) or an RFC3339 timestamp.
// Date-only --to is inclusive, so it is advanced to the next IST midnight.
func parseBoundary(raw string, isEnd bool) (time.Time, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false, nil
	}

	if t, err := time.ParseInLocation("2006-01-02", raw, candles.LocationIST); err == nil {
		if isEnd {
			t = t.AddDate(0, 0, 1)
		}
		return t.UTC(), true, nil
	}

	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC(), true, nil
		}
	}

	if t, err := time.ParseInLocation("2006-01-02 15:04:05", raw, candles.LocationIST); err == nil {
		return t.UTC(), true, nil
	}

	return time.Time{}, false, fmt.Errorf("invalid time %q: use YYYY-MM-DD (IST) or RFC3339", raw)
}

// resolveViews validates --tf and returns the canonical hierarchy order.
// Selecting a macro view automatically includes its candles_1d parent.
func resolveViews(raw string) ([]CaggView, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" || trimmed == "all" {
		return append([]CaggView(nil), caggHierarchy...), nil
	}

	byAlias := make(map[string]CaggView, len(caggHierarchy)*2)
	for _, view := range caggHierarchy {
		byAlias[view.Name] = view
		byAlias[strings.TrimPrefix(view.Name, "candles_")] = view
	}

	requested := make(map[string]bool)
	for _, part := range strings.Split(trimmed, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		view, ok := byAlias[part]
		if !ok {
			return nil, fmt.Errorf("unknown --tf %q: choose from 3m,5m,10m,15m,30m,1h,3h,1d,15d,1mo,6mo,1y (or all)", part)
		}
		requested[view.Name] = true
	}
	if len(requested) == 0 {
		return nil, errors.New("--tf did not contain any timeframe")
	}

	// Macro aggregates are built from candles_1d, so refresh the parent in the
	// same run unless the caller already selected it.
	for _, macro := range []string{"candles_15d", "candles_1mo", "candles_6mo", "candles_1y"} {
		if requested[macro] {
			requested["candles_1d"] = true
		}
	}

	views := make([]CaggView, 0, len(requested))
	for _, view := range caggHierarchy {
		if requested[view.Name] {
			views = append(views, view)
		}
	}
	return views, nil
}

// buildChunks splits [from, to) into contiguous base chunks of chunkDays.
func buildChunks(from, to time.Time, chunkDays int) ([]TimeRange, error) {
	if chunkDays <= 0 {
		return nil, fmt.Errorf("chunk-days must be a positive integer, got %d", chunkDays)
	}
	if !from.Before(to) {
		return nil, fmt.Errorf("from (%s) must be before to (%s)", from.Format(time.RFC3339), to.Format(time.RFC3339))
	}

	step := time.Duration(chunkDays) * 24 * time.Hour
	chunks := make([]TimeRange, 0, int(to.Sub(from)/step)+1)
	for start := from; start.Before(to); start = start.Add(step) {
		end := start.Add(step)
		if end.After(to) {
			end = to
		}
		chunks = append(chunks, TimeRange{Start: start, End: end})
	}
	return chunks, nil
}

func viewNames(views []CaggView) []string {
	names := make([]string, len(views))
	for i, view := range views {
		names[i] = view.Name
	}
	return names
}

func scopeLabel(stocks []Stock) string {
	if len(stocks) == 1 {
		return stocks[0].Symbol
	}
	return fmt.Sprintf("all-active(%d)", len(stocks))
}

// pgMetaStore reads stock scope and raw-data bounds.
type pgMetaStore struct {
	pool *pgxpool.Pool
}

func (m *pgMetaStore) ActiveStocks(ctx context.Context, symbol string) ([]Stock, error) {
	symbol = strings.TrimSpace(symbol)
	if symbol != "" {
		var stock Stock
		var active bool
		err := m.pool.QueryRow(ctx,
			`SELECT id, symbol, is_active FROM stocks WHERE upper(symbol) = upper($1)`,
			symbol,
		).Scan(&stock.ID, &stock.Symbol, &active)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("stock %q not found", symbol)
		}
		if err != nil {
			return nil, fmt.Errorf("look up stock %q: %w", symbol, err)
		}
		if !active {
			return nil, fmt.Errorf("stock %q is inactive", stock.Symbol)
		}
		return []Stock{stock}, nil
	}

	rows, err := m.pool.Query(ctx, `SELECT id, symbol FROM stocks WHERE is_active ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list active stocks: %w", err)
	}
	defer rows.Close()

	stocks := make([]Stock, 0, 128)
	for rows.Next() {
		var stock Stock
		if err := rows.Scan(&stock.ID, &stock.Symbol); err != nil {
			return nil, fmt.Errorf("scan active stock: %w", err)
		}
		stocks = append(stocks, stock)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read active stocks: %w", err)
	}
	return stocks, nil
}

func (m *pgMetaStore) DataRange(ctx context.Context, stockID int) (time.Time, time.Time, bool, error) {
	var (
		minTime *time.Time
		maxTime *time.Time
		err     error
	)

	if stockID > 0 {
		err = m.pool.QueryRow(ctx,
			`SELECT min(bucket_time), max(bucket_time) + INTERVAL '1 minute'
			 FROM candles_1m WHERE stock_id = $1`,
			stockID,
		).Scan(&minTime, &maxTime)
	} else {
		err = m.pool.QueryRow(ctx,
			`SELECT min(bucket_time), max(bucket_time) + INTERVAL '1 minute'
			 FROM candles_1m`,
		).Scan(&minTime, &maxTime)
	}
	if err != nil {
		return time.Time{}, time.Time{}, false, fmt.Errorf("read candles_1m range: %w", err)
	}
	if minTime == nil || maxTime == nil {
		return time.Time{}, time.Time{}, false, nil
	}
	return minTime.UTC(), maxTime.UTC(), true, nil
}

// pgExecutor issues the only two SQL operations the command needs.
type pgExecutor struct {
	pool *pgxpool.Pool
}

func (e *pgExecutor) Refresh(ctx context.Context, view string, from, to time.Time) error {
	// view comes from the fixed caggHierarchy whitelist.
	query := fmt.Sprintf(
		`CALL refresh_continuous_aggregate('%s', $1::timestamptz, $2::timestamptz)`,
		view,
	)
	_, err := e.pool.Exec(ctx, query, from.UTC(), to.UTC())
	return err
}

func (e *pgExecutor) CountRows(ctx context.Context, view string, from, to time.Time, stockID int) (int64, error) {
	query := fmt.Sprintf(
		`SELECT count(*) FROM %s WHERE stock_id = $1 AND bucket_time >= $2 AND bucket_time < $3`,
		view,
	)
	var count int64
	if err := e.pool.QueryRow(ctx, query, stockID, from.UTC(), to.UTC()).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}
