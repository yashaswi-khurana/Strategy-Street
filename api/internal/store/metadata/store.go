package metadata

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Queryer abstracts pgx query execution (satisfied by *pgxpool.Pool, *pgx.Conn, and pgx.Tx).
type Queryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Store is the pgx-backed implementation of MetadataStore.
type Store struct {
	db Queryer
}

// NewStore creates a new metadata store backed by a pgx queryer.
func NewStore(db Queryer) *Store {
	return &Store{db: db}
}

// GetStockBySymbol retrieves an active or inactive stock record by its unique trading symbol.
func (s *Store) GetStockBySymbol(ctx context.Context, symbol string) (*Stock, error) {
	const query = `
		SELECT 
			s.id, s.instrument_key, s.symbol, s.company_name, s.exchange,
			s.sector_id, sec.name,
			s.lot_size, s.tick_size, s.is_active, s.listing_date, s.created_at
		FROM stocks s
		LEFT JOIN sectors sec ON s.sector_id = sec.id
		WHERE s.symbol = $1;
	`
	stock, err := s.scanStockRow(s.db.QueryRow(ctx, query, symbol))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &NotFoundError{Entity: "stock", Key: symbol}
		}
		return nil, fmt.Errorf("failed to get stock by symbol %q: %w", symbol, err)
	}
	return stock, nil
}

// GetStockByID retrieves a stock record by its numeric primary key.
func (s *Store) GetStockByID(ctx context.Context, id int64) (*Stock, error) {
	const query = `
		SELECT
			s.id, s.instrument_key, s.symbol, s.company_name, s.exchange,
			s.sector_id, sec.name,
			s.lot_size, s.tick_size, s.is_active, s.listing_date, s.created_at
		FROM stocks s
		LEFT JOIN sectors sec ON s.sector_id = sec.id
		WHERE s.id = $1;
	`
	stock, err := s.scanStockRow(s.db.QueryRow(ctx, query, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &NotFoundError{Entity: "stock", Key: strconv.FormatInt(id, 10)}
		}
		return nil, fmt.Errorf("failed to get stock by id %d: %w", id, err)
	}
	return stock, nil
}

// GetStockByInstrumentKey retrieves a stock record by its Upstox instrument_key (e.g. 'NSE_EQ|INE002A01018').
func (s *Store) GetStockByInstrumentKey(ctx context.Context, instrumentKey string) (*Stock, error) {
	const query = `
		SELECT 
			s.id, s.instrument_key, s.symbol, s.company_name, s.exchange,
			s.sector_id, sec.name,
			s.lot_size, s.tick_size, s.is_active, s.listing_date, s.created_at
		FROM stocks s
		LEFT JOIN sectors sec ON s.sector_id = sec.id
		WHERE s.instrument_key = $1;
	`
	stock, err := s.scanStockRow(s.db.QueryRow(ctx, query, instrumentKey))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &NotFoundError{Entity: "stock", Key: instrumentKey}
		}
		return nil, fmt.Errorf("failed to get stock by instrument key %q: %w", instrumentKey, err)
	}
	return stock, nil
}

// ListStocksBySector retrieves all active stocks belonging to a specific sector name.
func (s *Store) ListStocksBySector(ctx context.Context, sector string) ([]*Stock, error) {
	const query = `
		SELECT 
			s.id, s.instrument_key, s.symbol, s.company_name, s.exchange,
			s.sector_id, sec.name,
			s.lot_size, s.tick_size, s.is_active, s.listing_date, s.created_at
		FROM stocks s
		JOIN sectors sec ON s.sector_id = sec.id
		WHERE sec.name = $1 AND s.is_active = TRUE
		ORDER BY s.symbol ASC;
	`
	rows, err := s.db.Query(ctx, query, sector)
	if err != nil {
		return nil, fmt.Errorf("failed to list stocks for sector %q: %w", sector, err)
	}
	defer rows.Close()

	stocks := make([]*Stock, 0)
	for rows.Next() {
		stock, err := s.scanStockRow(rows)
		if err != nil {
			return nil, fmt.Errorf("failed scanning stock row: %w", err)
		}
		stocks = append(stocks, stock)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error reading stock rows: %w", err)
	}
	return stocks, nil
}

// ResolveActiveUniverse returns all active stocks filtered optionally by sector IDs and/or symbols.
func (s *Store) ResolveActiveUniverse(ctx context.Context, sectorIDs []int64, symbols []string) ([]*Stock, error) {
	conds := []string{"s.is_active = TRUE"}
	args := make([]any, 0, 2)
	argIdx := 1

	if len(sectorIDs) > 0 {
		conds = append(conds, fmt.Sprintf("s.sector_id = ANY($%d)", argIdx))
		args = append(args, sectorIDs)
		argIdx++
	}
	if len(symbols) > 0 {
		norm := make([]string, 0, len(symbols))
		for _, sym := range symbols {
			if trimmed := strings.ToUpper(strings.TrimSpace(sym)); trimmed != "" {
				norm = append(norm, trimmed)
			}
		}
		if len(norm) > 0 {
			conds = append(conds, fmt.Sprintf("UPPER(s.symbol) = ANY($%d)", argIdx))
			args = append(args, norm)
			argIdx++
		}
	}

	query := fmt.Sprintf(`
		SELECT 
			s.id, s.instrument_key, s.symbol, s.company_name, s.exchange,
			s.sector_id, sec.name,
			s.lot_size, s.tick_size, s.is_active, s.listing_date, s.created_at
		FROM stocks s
		LEFT JOIN sectors sec ON s.sector_id = sec.id
		WHERE %s
		ORDER BY s.symbol ASC;
	`, strings.Join(conds, " AND "))

	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve active universe: %w", err)
	}
	defer rows.Close()

	stocks := make([]*Stock, 0)
	for rows.Next() {
		stock, err := s.scanStockRow(rows)
		if err != nil {
			return nil, fmt.Errorf("failed scanning stock row: %w", err)
		}
		stocks = append(stocks, stock)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error reading universe stock rows: %w", err)
	}
	return stocks, nil
}

// SyncStockMaster upserts stock master records while preserving existing stock
// IDs, sectors, and listing dates. Rows are matched by instrument_key first
// (handles symbol renames), then by symbol (fixes stale instrument keys).
func (s *Store) SyncStockMaster(ctx context.Context, records []StockMasterRecord) (StockSyncSummary, error) {
	var summary StockSyncSummary
	if len(records) == 0 {
		return summary, nil
	}

	var tx pgx.Tx
	var q Queryer = s.db
	if beginner, ok := s.db.(interface {
		Begin(ctx context.Context) (pgx.Tx, error)
	}); ok {
		var err error
		tx, err = beginner.Begin(ctx)
		if err != nil {
			return summary, fmt.Errorf("begin stock master sync: %w", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		q = tx
	}

	execAffected := func(query string, args ...any) (int64, error) {
		rows, err := q.Query(ctx, query, args...)
		if err != nil {
			return 0, err
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, err
		}
		return rows.CommandTag().RowsAffected(), nil
	}

	keys := make([]string, 0, len(records))
	symbols := make([]string, 0, len(records))
	names := make([]string, 0, len(records))
	exchanges := make([]string, 0, len(records))
	lotSizes := make([]int32, 0, len(records))
	tickSizes := make([]float64, 0, len(records))
	sectorNames := make([]string, 0, len(records))
	seenKeys := make(map[string]struct{}, len(records))
	seenSymbols := make(map[string]struct{}, len(records))
	for _, rec := range records {
		key := strings.TrimSpace(rec.InstrumentKey)
		symbol := strings.ToUpper(strings.TrimSpace(rec.Symbol))
		if key == "" || symbol == "" {
			continue
		}
		if _, ok := seenKeys[key]; ok {
			continue
		}
		if _, ok := seenSymbols[symbol]; ok {
			continue
		}
		seenKeys[key] = struct{}{}
		seenSymbols[symbol] = struct{}{}
		name := strings.TrimSpace(rec.CompanyName)
		if name == "" {
			name = symbol
		}
		exchange := strings.ToUpper(strings.TrimSpace(rec.Exchange))
		if exchange == "" {
			exchange = "NSE"
		}
		lotSize := rec.LotSize
		if lotSize <= 0 {
			lotSize = 1
		}
		tickSize := rec.TickSize
		if tickSize <= 0 {
			tickSize = 0.05
		}
		keys = append(keys, key)
		symbols = append(symbols, symbol)
		names = append(names, name)
		exchanges = append(exchanges, exchange)
		lotSizes = append(lotSizes, int32(lotSize))
		tickSizes = append(tickSizes, tickSize)
		sectorNames = append(sectorNames, strings.TrimSpace(rec.SectorName))
	}
	if len(keys) == 0 {
		return summary, nil
	}

	createdSectors := make(map[string]struct{})
	for _, sector := range sectorNames {
		if sector == "" {
			continue
		}
		if _, ok := createdSectors[sector]; ok {
			continue
		}
		createdSectors[sector] = struct{}{}
		if _, err := execAffected(
			`INSERT INTO sectors (name) VALUES ($1) ON CONFLICT (name) DO NOTHING;`,
			sector,
		); err != nil {
			return summary, fmt.Errorf("ensure sector %q: %w", sector, err)
		}
	}

	const masterCTE = `
		WITH master AS (
			SELECT * FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::int4[], $6::float8[], $7::text[])
			AS m(instrument_key, symbol, company_name, exchange, lot_size, tick_size, sector_name)
		)`
	const updateByKey = masterCTE + `
		UPDATE stocks s
		SET symbol = m.symbol,
		    company_name = CASE WHEN s.company_name = '' THEN m.company_name ELSE s.company_name END,
		    exchange = m.exchange,
		    lot_size = m.lot_size,
		    tick_size = m.tick_size::numeric,
		    sector_id = CASE WHEN m.sector_name <> '' THEN sec.id ELSE s.sector_id END,
		    is_active = TRUE
		FROM master m
		LEFT JOIN sectors sec ON sec.name = m.sector_name
		WHERE s.instrument_key = m.instrument_key;`
	const updateBySymbol = masterCTE + `
		UPDATE stocks s
		SET instrument_key = m.instrument_key,
		    company_name = CASE WHEN s.company_name = '' THEN m.company_name ELSE s.company_name END,
		    exchange = m.exchange,
		    lot_size = m.lot_size,
		    tick_size = m.tick_size::numeric,
		    sector_id = CASE WHEN m.sector_name <> '' THEN sec.id ELSE s.sector_id END,
		    is_active = TRUE
		FROM master m
		LEFT JOIN sectors sec ON sec.name = m.sector_name
		WHERE s.symbol = m.symbol
		  AND s.instrument_key <> m.instrument_key
		  AND NOT EXISTS (
		    SELECT 1 FROM stocks existing WHERE existing.instrument_key = m.instrument_key
		  );`
	const insertMissing = masterCTE + `
		INSERT INTO stocks (instrument_key, symbol, company_name, exchange, lot_size, tick_size, is_active, sector_id)
		SELECT m.instrument_key, m.symbol, m.company_name, m.exchange, m.lot_size, m.tick_size::numeric, TRUE, sec.id
		FROM master m
		LEFT JOIN sectors sec ON sec.name = m.sector_name
		WHERE NOT EXISTS (
		  SELECT 1 FROM stocks s
		  WHERE s.instrument_key = m.instrument_key OR s.symbol = m.symbol
		);`

	updatedByKey, err := execAffected(updateByKey, keys, symbols, names, exchanges, lotSizes, tickSizes, sectorNames)
	if err != nil {
		return summary, fmt.Errorf("update stocks by instrument key: %w", err)
	}
	updatedBySymbol, err := execAffected(updateBySymbol, keys, symbols, names, exchanges, lotSizes, tickSizes, sectorNames)
	if err != nil {
		return summary, fmt.Errorf("update stocks by symbol: %w", err)
	}
	inserted, err := execAffected(insertMissing, keys, symbols, names, exchanges, lotSizes, tickSizes, sectorNames)
	if err != nil {
		return summary, fmt.Errorf("insert missing stocks: %w", err)
	}
	summary.Updated = int(updatedByKey + updatedBySymbol)
	summary.Inserted = int(inserted)

	keysByExchange := make(map[string][]string)
	for i, exchange := range exchanges {
		keysByExchange[exchange] = append(keysByExchange[exchange], keys[i])
	}
	for exchange, exchangeKeys := range keysByExchange {
		if _, err := execAffected(
			`UPDATE stocks SET is_active = FALSE
			 WHERE exchange = $1 AND is_active = TRUE AND instrument_key <> ALL($2::text[]);`,
			exchange, exchangeKeys,
		); err != nil {
			return summary, fmt.Errorf("deactivate missing %s stocks: %w", exchange, err)
		}
	}

	if tx != nil {
		if err := tx.Commit(ctx); err != nil {
			return summary, fmt.Errorf("commit stock master sync: %w", err)
		}
	}
	return summary, nil
}

// ListSectors retrieves all configured sectors ordered alphabetically by name.
func (s *Store) ListSectors(ctx context.Context) ([]*Sector, error) {
	const query = `
		SELECT id, name, benchmark_index, created_at
		FROM sectors
		ORDER BY name ASC;
	`
	rows, err := s.db.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("failed to list sectors: %w", err)
	}
	defer rows.Close()

	sectors := make([]*Sector, 0)
	for rows.Next() {
		var sec Sector
		if err := rows.Scan(&sec.ID, &sec.Name, &sec.BenchmarkIndex, &sec.CreatedAt); err != nil {
			return nil, fmt.Errorf("failed scanning sector row: %w", err)
		}
		sec.CreatedAt = ToIST(sec.CreatedAt)
		sectors = append(sectors, &sec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error reading sector rows: %w", err)
	}
	return sectors, nil
}

// IsTradingDay returns true if the specified date is a trading day on the exchange.
// Date is explicitly evaluated in the Asia/Kolkata timezone. The database holds the single
// source of truth for exchange holidays and special market sessions (e.g. muhurat trading).
func (s *Store) IsTradingDay(ctx context.Context, date time.Time) (bool, error) {
	istDateStr := ISTDateString(date)
	const exchange = "NSE"

	const query = `
		SELECT (
			EXISTS (
				SELECT 1 FROM market_sessions 
				WHERE exchange = $1 AND session_date = $2::date
			)
			OR (
				EXTRACT(ISODOW FROM $2::date) < 6
				AND NOT EXISTS (
					SELECT 1 FROM exchange_holidays 
					WHERE exchange = $1 AND holiday = $2::date
				)
			)
		);
	`
	var isTradingDay bool
	err := s.db.QueryRow(ctx, query, exchange, istDateStr).Scan(&isTradingDay)
	if err != nil {
		return false, fmt.Errorf("failed checking trading day for date %s: %w", istDateStr, err)
	}
	return isTradingDay, nil
}

// SessionFor returns the market session (hours) for the given date in Asia/Kolkata.
// If a special session (e.g. muhurat) is configured, it is returned. If it is a normal trading day,
// standard NSE hours (09:15:00 - 15:30:00) are returned. If the market is closed (holiday or weekend),
// typed ErrNotFound is returned.
func (s *Store) SessionFor(ctx context.Context, date time.Time) (*MarketSession, error) {
	istDate := ISTDate(date)
	istDateStr := ISTDateString(date)
	const exchange = "NSE"

	const specialQuery = `
		SELECT exchange, session_date, to_char(open_time, 'HH24:MI:SS'), to_char(close_time, 'HH24:MI:SS'), coalesce(label, '')
		FROM market_sessions
		WHERE exchange = $1 AND session_date = $2::date;
	`
	var ms MarketSession
	var sessionDate time.Time
	err := s.db.QueryRow(ctx, specialQuery, exchange, istDateStr).Scan(
		&ms.Exchange,
		&sessionDate,
		&ms.OpenTime,
		&ms.CloseTime,
		&ms.Label,
	)
	if err == nil {
		ms.SessionDate = ISTDate(sessionDate)
		return &ms, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("failed querying market session: %w", err)
	}

	// Not a special session override: verify if it is an active trading day.
	isTradingDay, err := s.IsTradingDay(ctx, date)
	if err != nil {
		return nil, err
	}
	if !isTradingDay {
		return nil, &NotFoundError{Entity: "market_session", Key: istDateStr}
	}

	// Regular NSE session
	return &MarketSession{
		Exchange:    exchange,
		SessionDate: istDate,
		OpenTime:    "09:15:00",
		CloseTime:   "15:30:00",
		Label:       "regular",
	}, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func (s *Store) scanStockRow(scanner rowScanner) (*Stock, error) {
	var st Stock
	var sectorName *string
	var listingDate *time.Time

	err := scanner.Scan(
		&st.ID,
		&st.InstrumentKey,
		&st.Symbol,
		&st.CompanyName,
		&st.Exchange,
		&st.SectorID,
		&sectorName,
		&st.LotSize,
		&st.TickSize,
		&st.IsActive,
		&listingDate,
		&st.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	st.SectorName = sectorName
	if listingDate != nil {
		ld := ISTDate(*listingDate)
		st.ListingDate = &ld
	}
	st.CreatedAt = ToIST(st.CreatedAt)
	return &st, nil
}
