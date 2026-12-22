package portfolio

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound is returned when a holding does not exist for the user.
var ErrNotFound = errors.New("portfolio: holding not found")

// Holding is a persisted position enriched with its latest known price.
type Holding struct {
	ID           int64     `json:"id"`
	StockID      int64     `json:"stock_id"`
	Symbol        string    `json:"symbol"`
	CompanyName   string    `json:"company_name"`
	InstrumentKey string    `json:"-"`
	Quantity     float64   `json:"quantity"`
	BuyPrice     float64   `json:"buy_price"`
	BoughtAt     *time.Time `json:"bought_at"`
	Source       string    `json:"source"`
	CurrentPrice *float64  `json:"current_price"`
}

// AddInput is the persistence input for creating a holding.
type AddInput struct {
	StockID  int64
	Quantity float64
	BuyPrice float64
	BoughtAt  *time.Time
	LastPrice *float64
	Source    string
}

// Store persists per-user portfolio holdings.
type Store interface {
	List(ctx context.Context, userID string) ([]Holding, error)
	Add(ctx context.Context, userID string, in AddInput) (*Holding, error)
	Delete(ctx context.Context, userID string, id int64) error
	ReplaceBySource(ctx context.Context, userID, source string, inputs []AddInput) (int, error)
}

// PostgresStore implements Store backed by PostgreSQL / TimescaleDB.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore constructs a PostgresStore.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

// shortcut: Upstox rows use last_price captured at the latest sync; manual rows use the latest DB candle close.
func (s *PostgresStore) List(ctx context.Context, userID string) ([]Holding, error) {
	const query = `
		SELECT h.id, h.stock_id, s.symbol, s.company_name, s.instrument_key,
		       h.quantity::float8, h.buy_price::float8, h.bought_at, h.source,
		       COALESCE(
		         h.last_price,
		         (SELECT c.close FROM candles_1m c WHERE c.stock_id = h.stock_id ORDER BY c.bucket_time DESC LIMIT 1),
		         (SELECT c.close FROM candles_1d c WHERE c.stock_id = h.stock_id ORDER BY c.bucket_time DESC LIMIT 1),
		         (SELECT c.close FROM candles_5m c WHERE c.stock_id = h.stock_id ORDER BY c.bucket_time DESC LIMIT 1)
		       )::float8 AS current_price
		FROM portfolio_holdings h
		JOIN stocks s ON s.id = h.stock_id
		WHERE h.user_id = $1
		ORDER BY h.created_at DESC, h.id DESC;
	`
	rows, err := s.pool.Query(ctx, query, userID)
	if err != nil {
		return nil, fmt.Errorf("portfolio: list holdings: %w", err)
	}
	defer rows.Close()

	holdings := make([]Holding, 0)
	for rows.Next() {
		var h Holding
		if err := rows.Scan(
			&h.ID, &h.StockID, &h.Symbol, &h.CompanyName, &h.InstrumentKey,
			&h.Quantity, &h.BuyPrice, &h.BoughtAt, &h.Source, &h.CurrentPrice,
		); err != nil {
			return nil, fmt.Errorf("portfolio: scan holding: %w", err)
		}
		holdings = append(holdings, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("portfolio: read holdings: %w", err)
	}
	return holdings, nil
}

// Add inserts one holding and returns it without a current price.
func (s *PostgresStore) Add(ctx context.Context, userID string, in AddInput) (*Holding, error) {
	source := in.Source
	if source == "" {
		source = "manual"
	}
	var h Holding
	err := s.pool.QueryRow(ctx, `
		INSERT INTO portfolio_holdings (user_id, stock_id, quantity, buy_price, bought_at, source, last_price)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, stock_id, quantity::float8, buy_price::float8, bought_at, source
	`, userID, in.StockID, in.Quantity, in.BuyPrice, in.BoughtAt, source, in.LastPrice).Scan(
		&h.ID, &h.StockID, &h.Quantity, &h.BuyPrice, &h.BoughtAt, &h.Source,
	)
	if err != nil {
		return nil, fmt.Errorf("portfolio: add holding: %w", err)
	}
	return &h, nil
}

// Delete removes one holding owned by userID.
func (s *PostgresStore) Delete(ctx context.Context, userID string, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM portfolio_holdings WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil {
		return fmt.Errorf("portfolio: delete holding: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ReplaceBySource replaces all holdings of one source (e.g. upstox) for a user atomically.
func (s *PostgresStore) ReplaceBySource(ctx context.Context, userID, source string, inputs []AddInput) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("portfolio: begin replace tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `DELETE FROM portfolio_holdings WHERE user_id = $1 AND source = $2`, userID, source); err != nil {
		return 0, fmt.Errorf("portfolio: clear %s holdings: %w", source, err)
	}
	for _, in := range inputs {
		if _, err := tx.Exec(ctx, `
			INSERT INTO portfolio_holdings (user_id, stock_id, quantity, buy_price, bought_at, source, last_price)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
		`, userID, in.StockID, in.Quantity, in.BuyPrice, in.BoughtAt, source, in.LastPrice); err != nil {
			return 0, fmt.Errorf("portfolio: insert %s holding: %w", source, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("portfolio: commit replace: %w", err)
	}
	return len(inputs), nil
}
