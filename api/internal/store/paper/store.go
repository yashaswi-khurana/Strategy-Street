package paper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/strategy-street/api/internal/paper"
	"github.com/strategy-street/api/internal/paper/sizing"
	"github.com/strategy-street/api/internal/store/candles"
)

// PostgresStore implements Store backed by PostgreSQL / TimescaleDB.
type PostgresStore struct {
	pool   *pgxpool.Pool
	bus    paper.EventBus
	limits LimitsConfig
}

// StoreOption configures optional settings on PostgresStore.
type StoreOption func(*PostgresStore)

// WithEventBus attaches an EventBus to publish lifecycle events after commit.
func WithEventBus(bus paper.EventBus) StoreOption {
	return func(s *PostgresStore) {
		s.bus = bus
	}
}

// WithLimits overrides the default per-user paper trading limits.
func WithLimits(limits LimitsConfig) StoreOption {
	return func(s *PostgresStore) {
		if limits.MinCapital > 0 {
			s.limits.MinCapital = limits.MinCapital
		}
		if limits.MaxDeploymentsPerUser > 0 {
			s.limits.MaxDeploymentsPerUser = limits.MaxDeploymentsPerUser
		}
		if limits.UserNotionalBudget > 0 {
			s.limits.UserNotionalBudget = limits.UserNotionalBudget
		}
		if limits.DefaultCostVersion != "" {
			s.limits.DefaultCostVersion = limits.DefaultCostVersion
		}
		if len(limits.DefaultSlippageJSON) > 0 {
			s.limits.DefaultSlippageJSON = limits.DefaultSlippageJSON
		}
		if len(limits.DefaultRiskJSON) > 0 {
			s.limits.DefaultRiskJSON = limits.DefaultRiskJSON
		}
	}
}

// NewPostgresStore constructs a PostgresStore.
func NewPostgresStore(pool *pgxpool.Pool, opts ...StoreOption) *PostgresStore {
	s := &PostgresStore{
		pool:   pool,
		limits: DefaultLimitsConfig(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

func (s *PostgresStore) CreateDeployment(ctx context.Context, input CreateDeploymentInput) (*DeploymentDetail, error) {
	if err := s.validateCreateInput(input); err != nil {
		return nil, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("paper: begin create tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 1. Validate strategy_version exists and belongs to user.
	var ownerID string
	err = tx.QueryRow(ctx, `
		SELECT st.user_id
		FROM strategy_versions sv
		JOIN strategies st ON st.id = sv.strategy_id
		WHERE sv.id = $1 AND st.deleted_at IS NULL
	`, input.StrategyVersionID).Scan(&ownerID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w: strategy_version %s", ErrNotFound, input.StrategyVersionID)
		}
		return nil, fmt.Errorf("paper: lookup strategy version: %w", err)
	}
	if ownerID != input.UserID {
		return nil, ErrForbidden
	}

	// 2. Validate stock exists and is active.
	var symbol, instrumentKey string
	var isActive bool
	err = tx.QueryRow(ctx, `
		SELECT symbol, instrument_key, is_active
		FROM stocks
		WHERE id = $1
	`, input.StockID).Scan(&symbol, &instrumentKey, &isActive)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w: stock %d", ErrNotFound, input.StockID)
		}
		return nil, fmt.Errorf("paper: lookup stock: %w", err)
	}
	if !isActive {
		return nil, fmt.Errorf("%w: %s", ErrInactiveStock, symbol)
	}

	// 3. Enforce per-user deployment count and notional capital budget across non-KILLED deployments.
	var activeCount int
	var reservedNotional float64
	err = tx.QueryRow(ctx, `
		SELECT COUNT(*), COALESCE(SUM(initial_capital), 0)
		FROM paper_deployments
		WHERE user_id = $1 AND status <> 'KILLED'
	`, input.UserID).Scan(&activeCount, &reservedNotional)
	if err != nil {
		return nil, fmt.Errorf("paper: check user limits: %w", err)
	}
	if activeCount >= s.limits.MaxDeploymentsPerUser {
		return nil, fmt.Errorf("%w: limit is %d", ErrMaxDeploymentsExceeded, s.limits.MaxDeploymentsPerUser)
	}
	if reservedNotional+input.InitialCapital > s.limits.UserNotionalBudget {
		return nil, fmt.Errorf("%w: used %.2f + requested %.2f > budget %.2f",
			ErrNotionalBudgetExceeded, reservedNotional, input.InitialCapital, s.limits.UserNotionalBudget)
	}

	// 4. Snapshot config values so global config changes never mutate this deployment.
	costVersion := strings.TrimSpace(input.CostConfigVersion)
	if costVersion == "" {
		costVersion = s.limits.DefaultCostVersion
	}
	slippageJSON := normalizeJSONObject(input.SlippageConfig, s.limits.DefaultSlippageJSON)
	riskJSON := normalizeJSONObject(input.RiskConfig, s.limits.DefaultRiskJSON)
	maxPositions := input.MaxPositions
	if maxPositions <= 0 {
		maxPositions = 1
	}

	var dep Deployment
	err = tx.QueryRow(ctx, `
		INSERT INTO paper_deployments (
			user_id, strategy_version_id, stock_id, timeframe,
			initial_capital, current_equity,
			sizing_mode, sizing_value, max_positions, allow_short,
			cost_config_version, slippage_config_json, risk_config_json,
			status
		) VALUES ($1, $2, $3, $4, $5, $5, $6, $7, $8, $9, $10, $11, $12, 'DRAFT')
		RETURNING id, user_id, strategy_version_id, stock_id, timeframe,
		          initial_capital, current_equity, sizing_mode, sizing_value,
		          max_positions, allow_short, cost_config_version,
		          slippage_config_json, risk_config_json, status,
		          win_rate_pct, total_trades, created_at,
		          activated_at, paused_at, killed_at, kill_reason
	`,
		input.UserID, input.StrategyVersionID, input.StockID, input.Timeframe,
		input.InitialCapital, string(input.SizingMode), input.SizingValue, maxPositions, input.AllowShort,
		costVersion, slippageJSON, riskJSON,
	).Scan(
		&dep.ID, &dep.UserID, &dep.StrategyVersionID, &dep.StockID, &dep.Timeframe,
		&dep.InitialCapital, &dep.CurrentEquity, &dep.SizingMode, &dep.SizingValue,
		&dep.MaxPositions, &dep.AllowShort, &dep.CostConfigVersion,
		&dep.SlippageConfig, &dep.RiskConfig, &dep.Status,
		&dep.WinRatePct, &dep.TotalTrades, &dep.CreatedAt,
		&dep.ActivatedAt, &dep.PausedAt, &dep.KilledAt, &dep.KillReason,
	)
	if err != nil {
		return nil, fmt.Errorf("paper: insert deployment: %w", err)
	}
	dep.Symbol = symbol
	dep.InstrumentKey = instrumentKey

	var wallet Wallet
	err = tx.QueryRow(ctx, `
		INSERT INTO paper_wallets (deployment_id, initial_capital, cash, equity, realized_pnl, unrealized_pnl)
		VALUES ($1, $2, $2, $2, 0, 0)
		RETURNING deployment_id, initial_capital, cash, equity, realized_pnl, unrealized_pnl, updated_at
	`, dep.ID, input.InitialCapital).Scan(
		&wallet.DeploymentID, &wallet.InitialCapital, &wallet.Cash, &wallet.Equity,
		&wallet.RealizedPnl, &wallet.UnrealizedPnl, &wallet.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("paper: insert wallet: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("paper: commit create tx: %w", err)
	}

	return &DeploymentDetail{
		Deployment: dep,
		Wallet:     wallet,
		Positions:  []Position{},
	}, nil
}

func (s *PostgresStore) validateCreateInput(input CreateDeploymentInput) error {
	if strings.TrimSpace(input.UserID) == "" {
		return fmt.Errorf("%w: user_id is required", ErrInvalidInput)
	}
	if strings.TrimSpace(input.StrategyVersionID) == "" {
		return fmt.Errorf("%w: strategy_version_id is required", ErrInvalidInput)
	}
	if input.StockID <= 0 {
		return fmt.Errorf("%w: stock_id must be > 0", ErrInvalidInput)
	}
	if _, err := candles.ParseTimeframe(input.Timeframe); err != nil {
		return fmt.Errorf("%w: %q", ErrUnsupportedTimeframe, input.Timeframe)
	}
	if math.IsNaN(input.InitialCapital) || math.IsInf(input.InitialCapital, 0) || input.InitialCapital < s.limits.MinCapital {
		return fmt.Errorf("%w: got %.2f", ErrCapitalBelowMinimum, input.InitialCapital)
	}
	if !input.SizingMode.Valid() {
		return fmt.Errorf("%w: invalid sizing_mode %q", ErrInvalidInput, input.SizingMode)
	}
	if math.IsNaN(input.SizingValue) || math.IsInf(input.SizingValue, 0) || input.SizingValue <= 0 {
		return fmt.Errorf("%w: sizing_value must be > 0", ErrInvalidInput)
	}
	if input.SizingMode == sizing.ModePctEquity && input.SizingValue > 100 {
		return fmt.Errorf("%w: pct_equity sizing_value must be <= 100", ErrInvalidInput)
	}
	if len(input.SlippageConfig) > 0 && !json.Valid(input.SlippageConfig) {
		return fmt.Errorf("%w: slippage_config must be valid JSON", ErrInvalidInput)
	}
	if len(input.RiskConfig) > 0 && !json.Valid(input.RiskConfig) {
		return fmt.Errorf("%w: risk_config must be valid JSON", ErrInvalidInput)
	}
	return nil
}

func normalizeJSONObject(raw, fallback json.RawMessage) []byte {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		if len(fallback) > 0 {
			return fallback
		}
		return []byte("{}")
	}
	return []byte(trimmed)
}

func (s *PostgresStore) GetDeployment(ctx context.Context, id, userID string) (*DeploymentDetail, error) {
	var dep Deployment
	err := s.pool.QueryRow(ctx, `
		SELECT d.id, d.user_id, d.strategy_version_id, d.stock_id, st.symbol, st.instrument_key,
		       d.timeframe, d.initial_capital, d.current_equity, d.sizing_mode, d.sizing_value,
		       d.max_positions, d.allow_short, d.cost_config_version,
		       d.slippage_config_json, d.risk_config_json, d.status,
		       d.win_rate_pct, d.total_trades, d.created_at,
		       d.activated_at, d.paused_at, d.killed_at, d.kill_reason
		FROM paper_deployments d
		JOIN stocks st ON st.id = d.stock_id
		WHERE d.id = $1
	`, id).Scan(
		&dep.ID, &dep.UserID, &dep.StrategyVersionID, &dep.StockID, &dep.Symbol, &dep.InstrumentKey,
		&dep.Timeframe, &dep.InitialCapital, &dep.CurrentEquity, &dep.SizingMode, &dep.SizingValue,
		&dep.MaxPositions, &dep.AllowShort, &dep.CostConfigVersion,
		&dep.SlippageConfig, &dep.RiskConfig, &dep.Status,
		&dep.WinRatePct, &dep.TotalTrades, &dep.CreatedAt,
		&dep.ActivatedAt, &dep.PausedAt, &dep.KilledAt, &dep.KillReason,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("paper: get deployment: %w", err)
	}
	if userID != "" && dep.UserID != userID {
		return nil, ErrForbidden
	}

	var wallet Wallet
	err = s.pool.QueryRow(ctx, `
		SELECT deployment_id, initial_capital, cash, equity, realized_pnl, unrealized_pnl, updated_at
		FROM paper_wallets
		WHERE deployment_id = $1
	`, id).Scan(
		&wallet.DeploymentID, &wallet.InitialCapital, &wallet.Cash, &wallet.Equity,
		&wallet.RealizedPnl, &wallet.UnrealizedPnl, &wallet.UpdatedAt,
	)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("paper: get wallet: %w", err)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id, deployment_id, stock_id, side, qty, avg_entry_price, unrealized_pnl, opened_at, updated_at
		FROM paper_positions
		WHERE deployment_id = $1
		ORDER BY opened_at ASC
	`, id)
	if err != nil {
		return nil, fmt.Errorf("paper: list positions: %w", err)
	}
	defer rows.Close()

	positions := make([]Position, 0)
	for rows.Next() {
		var p Position
		if err := rows.Scan(
			&p.ID, &p.DeploymentID, &p.StockID, &p.Side, &p.Qty,
			&p.AvgEntryPrice, &p.UnrealizedPnl, &p.OpenedAt, &p.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("paper: scan position: %w", err)
		}
		positions = append(positions, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("paper: iterate positions: %w", err)
	}

	return &DeploymentDetail{
		Deployment: dep,
		Wallet:     wallet,
		Positions:  positions,
	}, nil
}

func (s *PostgresStore) ListDeployments(ctx context.Context, filter ListFilter) ([]Deployment, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	conds := []string{"d.user_id = $1"}
	args := []any{filter.UserID}
	argIdx := 2

	if filter.Status != "" {
		conds = append(conds, fmt.Sprintf("d.status = $%d", argIdx))
		args = append(args, string(filter.Status))
		argIdx++
	}
	if filter.StockID > 0 {
		conds = append(conds, fmt.Sprintf("d.stock_id = $%d", argIdx))
		args = append(args, filter.StockID)
		argIdx++
	}
	if filter.StrategyVersionID != "" {
		conds = append(conds, fmt.Sprintf("d.strategy_version_id = $%d", argIdx))
		args = append(args, filter.StrategyVersionID)
		argIdx++
	}
	if filter.Timeframe != "" {
		conds = append(conds, fmt.Sprintf("d.timeframe = $%d", argIdx))
		args = append(args, filter.Timeframe)
		argIdx++
	}

	args = append(args, limit, offset)
	query := fmt.Sprintf(`
		SELECT d.id, d.user_id, d.strategy_version_id, d.stock_id, st.symbol, st.instrument_key,
		       d.timeframe, d.initial_capital, d.current_equity, d.sizing_mode, d.sizing_value,
		       d.max_positions, d.allow_short, d.cost_config_version,
		       d.slippage_config_json, d.risk_config_json, d.status,
		       d.win_rate_pct, d.total_trades, d.created_at,
		       d.activated_at, d.paused_at, d.killed_at, d.kill_reason
		FROM paper_deployments d
		JOIN stocks st ON st.id = d.stock_id
		WHERE %s
		ORDER BY d.created_at DESC
		LIMIT $%d OFFSET $%d
	`, strings.Join(conds, " AND "), argIdx, argIdx+1)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("paper: list deployments: %w", err)
	}
	defer rows.Close()

	out := make([]Deployment, 0)
	for rows.Next() {
		var dep Deployment
		if err := rows.Scan(
			&dep.ID, &dep.UserID, &dep.StrategyVersionID, &dep.StockID, &dep.Symbol, &dep.InstrumentKey,
			&dep.Timeframe, &dep.InitialCapital, &dep.CurrentEquity, &dep.SizingMode, &dep.SizingValue,
			&dep.MaxPositions, &dep.AllowShort, &dep.CostConfigVersion,
			&dep.SlippageConfig, &dep.RiskConfig, &dep.Status,
			&dep.WinRatePct, &dep.TotalTrades, &dep.CreatedAt,
			&dep.ActivatedAt, &dep.PausedAt, &dep.KilledAt, &dep.KillReason,
		); err != nil {
			return nil, fmt.Errorf("paper: scan deployment: %w", err)
		}
		out = append(out, dep)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("paper: iterate deployments: %w", err)
	}
	return out, nil
}

func (s *PostgresStore) Activate(ctx context.Context, id, userID string) (*Deployment, error) {
	return s.transition(ctx, id, userID, StatusActive, paper.EventDeploymentActivated, "")
}

func (s *PostgresStore) Pause(ctx context.Context, id, userID string) (*Deployment, error) {
	return s.transition(ctx, id, userID, StatusPaused, paper.EventDeploymentPaused, "")
}

// PauseWithReason transitions ACTIVE -> PAUSED while recording a pause/kill reason (e.g. DAILY_MAX_LOSS).
func (s *PostgresStore) PauseWithReason(ctx context.Context, id, userID, reason string) (*Deployment, error) {
	return s.transition(ctx, id, userID, StatusPaused, paper.EventDeploymentPaused, strings.TrimSpace(reason))
}

func (s *PostgresStore) Resume(ctx context.Context, id, userID string) (*Deployment, error) {
	return s.transition(ctx, id, userID, StatusActive, paper.EventDeploymentResumed, "")
}

func (s *PostgresStore) Kill(ctx context.Context, id, userID, reason string) (*Deployment, error) {
	return s.transition(ctx, id, userID, StatusKilled, paper.EventDeploymentKilled, strings.TrimSpace(reason))
}

func (s *PostgresStore) transition(
	ctx context.Context,
	id, userID string,
	target Status,
	eventKind paper.EventType,
	killReason string,
) (*Deployment, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("paper: begin transition tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var dep Deployment
	err = tx.QueryRow(ctx, `
		SELECT d.id, d.user_id, d.strategy_version_id, d.stock_id, st.symbol, st.instrument_key,
		       d.timeframe, d.initial_capital, d.current_equity, d.sizing_mode, d.sizing_value,
		       d.max_positions, d.allow_short, d.cost_config_version,
		       d.slippage_config_json, d.risk_config_json, d.status,
		       d.win_rate_pct, d.total_trades, d.created_at,
		       d.activated_at, d.paused_at, d.killed_at, d.kill_reason
		FROM paper_deployments d
		JOIN stocks st ON st.id = d.stock_id
		WHERE d.id = $1
		FOR UPDATE OF d
	`, id).Scan(
		&dep.ID, &dep.UserID, &dep.StrategyVersionID, &dep.StockID, &dep.Symbol, &dep.InstrumentKey,
		&dep.Timeframe, &dep.InitialCapital, &dep.CurrentEquity, &dep.SizingMode, &dep.SizingValue,
		&dep.MaxPositions, &dep.AllowShort, &dep.CostConfigVersion,
		&dep.SlippageConfig, &dep.RiskConfig, &dep.Status,
		&dep.WinRatePct, &dep.TotalTrades, &dep.CreatedAt,
		&dep.ActivatedAt, &dep.PausedAt, &dep.KilledAt, &dep.KillReason,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("paper: lock deployment: %w", err)
	}
	if userID != "" && dep.UserID != userID {
		return nil, ErrForbidden
	}

	if !CanTransition(dep.Status, target) {
		return nil, &TransitionError{From: dep.Status, To: target}
	}

	// Guard against duplicate ACTIVE deployment for the same (strategy_version_id, stock_id, timeframe).
	if target == StatusActive {
		var existingID string
		err = tx.QueryRow(ctx, `
			SELECT id
			FROM paper_deployments
			WHERE strategy_version_id = $1 AND stock_id = $2 AND timeframe = $3
			  AND status = 'ACTIVE' AND id <> $4
			LIMIT 1
		`, dep.StrategyVersionID, dep.StockID, dep.Timeframe, dep.ID).Scan(&existingID)
		if err == nil {
			return nil, ErrDuplicateActiveDeployment
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("paper: check duplicate active: %w", err)
		}
	}

	now := time.Now().UTC()
	err = tx.QueryRow(ctx, `
		UPDATE paper_deployments
		SET status       = $2,
		    activated_at = CASE WHEN $2 = 'ACTIVE' THEN COALESCE(activated_at, $3) ELSE activated_at END,
		    paused_at    = CASE WHEN $2 = 'PAUSED' THEN $3 ELSE paused_at END,
		    killed_at    = CASE WHEN $2 = 'KILLED' THEN $3 ELSE killed_at END,
		    kill_reason  = CASE WHEN $2 IN ('KILLED', 'PAUSED') AND $4 <> '' THEN $4 ELSE kill_reason END
		WHERE id = $1
		RETURNING status, activated_at, paused_at, killed_at, kill_reason
	`, dep.ID, string(target), now, killReason).Scan(
		&dep.Status, &dep.ActivatedAt, &dep.PausedAt, &dep.KilledAt, &dep.KillReason,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "idx_paper_deployments_one_active" {
			return nil, ErrDuplicateActiveDeployment
		}
		return nil, fmt.Errorf("paper: update deployment state: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("paper: commit transition: %w", err)
	}

	if s.bus != nil {
		var ev paper.Event
		switch eventKind {
		case paper.EventDeploymentActivated:
			ev = paper.DeploymentActivated{
				DeploymentID:      dep.ID,
				UserID:            dep.UserID,
				StrategyVersionID: dep.StrategyVersionID,
				StockID:           dep.StockID,
				Symbol:            dep.Symbol,
				InstrumentKey:     dep.InstrumentKey,
				Timeframe:         dep.Timeframe,
				OccurredAt:        now,
			}
		case paper.EventDeploymentPaused:
			ev = paper.DeploymentPaused{
				DeploymentID: dep.ID,
				UserID:       dep.UserID,
				OccurredAt:   now,
			}
		case paper.EventDeploymentResumed:
			ev = paper.DeploymentResumed{
				DeploymentID:      dep.ID,
				UserID:            dep.UserID,
				StrategyVersionID: dep.StrategyVersionID,
				StockID:           dep.StockID,
				Symbol:            dep.Symbol,
				InstrumentKey:     dep.InstrumentKey,
				Timeframe:         dep.Timeframe,
				OccurredAt:        now,
			}
		case paper.EventDeploymentKilled:
			ev = paper.DeploymentKilled{
				DeploymentID: dep.ID,
				UserID:       dep.UserID,
				Reason:       killReason,
				OccurredAt:   now,
			}
		}
		if ev != nil {
			_ = s.bus.Publish(ctx, ev)
		}
	}

	return &dep, nil
}

// ApplyFill atomically and idempotently applies a fill (keyed by fill_id) to a deployment's wallet and open position.
func (s *PostgresStore) ApplyFill(ctx context.Context, deploymentID string, fill ApplyFillInput) (*Wallet, error) {
	if strings.TrimSpace(fill.FillID) == "" || fill.Qty <= 0 || fill.Price <= 0 || fill.Charges < 0 {
		return nil, fmt.Errorf("%w: invalid fill parameters", ErrInvalidInput)
	}
	if fill.Side != FillSideBuy && fill.Side != FillSideSell {
		return nil, fmt.Errorf("%w: invalid fill side %q", ErrInvalidInput, fill.Side)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("paper: begin apply fill tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var stockID int64
	err = tx.QueryRow(ctx, `SELECT stock_id FROM paper_deployments WHERE id = $1`, deploymentID).Scan(&stockID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("paper: lookup deployment for fill: %w", err)
	}

	var wallet Wallet
	err = tx.QueryRow(ctx, `
		SELECT deployment_id, initial_capital, cash, equity, realized_pnl, unrealized_pnl, updated_at
		FROM paper_wallets
		WHERE deployment_id = $1
		FOR UPDATE
	`, deploymentID).Scan(
		&wallet.DeploymentID, &wallet.InitialCapital, &wallet.Cash, &wallet.Equity,
		&wallet.RealizedPnl, &wallet.UnrealizedPnl, &wallet.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("paper: lock wallet: %w", err)
	}

	tag, err := tx.Exec(ctx, `
		INSERT INTO paper_wallet_fills (deployment_id, fill_id, side, qty, price, charges, realized_pnl)
		VALUES ($1, $2, $3, $4, $5, $6, 0)
		ON CONFLICT (deployment_id, fill_id) DO NOTHING
	`, deploymentID, fill.FillID, string(fill.Side), fill.Qty, fill.Price, fill.Charges)
	if err != nil {
		return nil, fmt.Errorf("paper: record fill idempotency: %w", err)
	}
	if tag.RowsAffected() == 0 {
		// Duplicate fill_id: return existing wallet unchanged.
		if err := tx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("paper: commit idempotent fill: %w", err)
		}
		return &wallet, nil
	}

	var pos Position
	hasPos := true
	err = tx.QueryRow(ctx, `
		SELECT id, deployment_id, stock_id, side, qty, avg_entry_price, unrealized_pnl, opened_at, updated_at
		FROM paper_positions
		WHERE deployment_id = $1 AND stock_id = $2
		FOR UPDATE
	`, deploymentID, stockID).Scan(
		&pos.ID, &pos.DeploymentID, &pos.StockID, &pos.Side, &pos.Qty,
		&pos.AvgEntryPrice, &pos.UnrealizedPnl, &pos.OpenedAt, &pos.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			hasPos = false
		} else {
			return nil, fmt.Errorf("paper: lock position: %w", err)
		}
	}

	realizedDelta := -fill.Charges
	remainingPosValue := 0.0
	unrealized := 0.0
	notional := float64(fill.Qty) * fill.Price
	opening := !hasPos ||
		(fill.Side == FillSideBuy && pos.Side == "LONG") ||
		(fill.Side == FillSideSell && pos.Side == "SHORT")

	if opening {
		if fill.Side == FillSideBuy {
			cost := notional + fill.Charges
			if wallet.Cash < cost {
				return nil, fmt.Errorf("%w: cash %.2f < required %.2f", ErrInsufficientCash, wallet.Cash, cost)
			}
			wallet.Cash -= cost
		} else {
			wallet.Cash += notional - fill.Charges
		}

		if !hasPos {
			side := "LONG"
			remainingPosValue = notional
			if fill.Side == FillSideSell {
				side = "SHORT"
				remainingPosValue = -notional
			}
			_, err = tx.Exec(ctx, `
				INSERT INTO paper_positions (deployment_id, stock_id, side, qty, avg_entry_price, unrealized_pnl)
				VALUES ($1, $2, $3, $4, $5, 0)
			`, deploymentID, stockID, side, fill.Qty, fill.Price)
			if err != nil {
				return nil, fmt.Errorf("paper: insert position: %w", err)
			}
		} else {
			newQty := pos.Qty + fill.Qty
			newAvg := (float64(pos.Qty)*pos.AvgEntryPrice + notional) / float64(newQty)
			if pos.Side == "SHORT" {
				unrealized = float64(newQty) * (newAvg - fill.Price)
				remainingPosValue = -float64(newQty) * fill.Price
			} else {
				unrealized = float64(newQty) * (fill.Price - newAvg)
				remainingPosValue = float64(newQty) * fill.Price
			}
			_, err = tx.Exec(ctx, `
				UPDATE paper_positions
				SET qty = $2, avg_entry_price = $3, unrealized_pnl = $4, updated_at = now()
				WHERE id = $1
			`, pos.ID, newQty, newAvg, unrealized)
			if err != nil {
				return nil, fmt.Errorf("paper: update position on add: %w", err)
			}
		}
	} else {
		// Closing/reducing an existing position takes the opposite side.
		if fill.Side == FillSideBuy {
			wallet.Cash -= notional + fill.Charges
		} else {
			wallet.Cash += notional - fill.Charges
		}
		closedQty := fill.Qty
		if closedQty > pos.Qty {
			closedQty = pos.Qty
		}
		if pos.Side == "SHORT" {
			realizedDelta += (pos.AvgEntryPrice - fill.Price) * float64(closedQty)
		} else {
			realizedDelta += (fill.Price - pos.AvgEntryPrice) * float64(closedQty)
		}
		remQty := pos.Qty - closedQty
		if remQty == 0 {
			if _, err = tx.Exec(ctx, `DELETE FROM paper_positions WHERE id = $1`, pos.ID); err != nil {
				return nil, fmt.Errorf("paper: delete closed position: %w", err)
			}
		} else {
			if pos.Side == "SHORT" {
				unrealized = float64(remQty) * (pos.AvgEntryPrice - fill.Price)
				remainingPosValue = -float64(remQty) * fill.Price
			} else {
				unrealized = float64(remQty) * (fill.Price - pos.AvgEntryPrice)
				remainingPosValue = float64(remQty) * fill.Price
			}
			if _, err = tx.Exec(ctx, `
				UPDATE paper_positions
				SET qty = $2, unrealized_pnl = $3, updated_at = now()
				WHERE id = $1
			`, pos.ID, remQty, unrealized); err != nil {
				return nil, fmt.Errorf("paper: reduce position: %w", err)
			}
		}
	}

	wallet.RealizedPnl += realizedDelta
	wallet.UnrealizedPnl = unrealized
	wallet.Equity = wallet.Cash + remainingPosValue

	if _, err = tx.Exec(ctx, `
		UPDATE paper_wallet_fills SET realized_pnl = $3 WHERE deployment_id = $1 AND fill_id = $2
	`, deploymentID, fill.FillID, realizedDelta); err != nil {
		return nil, fmt.Errorf("paper: update fill realized_pnl: %w", err)
	}

	err = tx.QueryRow(ctx, `
		UPDATE paper_wallets
		SET cash = $2, equity = $3, realized_pnl = $4, unrealized_pnl = $5, updated_at = now()
		WHERE deployment_id = $1
		RETURNING updated_at
	`, deploymentID, wallet.Cash, wallet.Equity, wallet.RealizedPnl, wallet.UnrealizedPnl).Scan(&wallet.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("paper: update wallet: %w", err)
	}

	if _, err = tx.Exec(ctx, `
		UPDATE paper_deployments SET current_equity = $2 WHERE id = $1
	`, deploymentID, wallet.Equity); err != nil {
		return nil, fmt.Errorf("paper: sync deployment equity: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("paper: commit apply fill: %w", err)
	}
	return &wallet, nil
}
