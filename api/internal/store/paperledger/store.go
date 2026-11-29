package paperledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	paperstore "github.com/strategy-street/api/internal/store/paper"
)

// PostgresStore implements Store backed by PostgreSQL.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore constructs a PostgresStore.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

func (s *PostgresStore) TryClaimBarEvaluation(ctx context.Context, deploymentID string, bucketTime time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO paper_bar_evaluations (deployment_id, bucket_time, signal, status, reason)
		VALUES ($1, $2, 0, 'EVALUATED', '')
		ON CONFLICT (deployment_id, bucket_time) DO NOTHING
	`, deploymentID, bucketTime.UTC())
	if err != nil {
		return false, fmt.Errorf("paperledger: claim bar evaluation: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (s *PostgresStore) UpdateBarEvaluation(ctx context.Context, deploymentID string, bucketTime time.Time, signal int, status EvalStatus, reason string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE paper_bar_evaluations
		SET signal = $3, status = $4, reason = $5
		WHERE deployment_id = $1 AND bucket_time = $2
	`, deploymentID, bucketTime.UTC(), signal, string(status), reason)
	if err != nil {
		return fmt.Errorf("paperledger: update bar evaluation: %w", err)
	}
	return nil
}

func (s *PostgresStore) CreateOrder(ctx context.Context, o Order) (Order, error) {
	err := s.pool.QueryRow(ctx, `
		INSERT INTO paper_orders (
			deployment_id, bucket_time, side, order_type, tif, qty,
			limit_price, trigger_price, status, filled_qty, filled_price, charges, reject_reason
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		ON CONFLICT (deployment_id, bucket_time, side, order_type) DO UPDATE
			SET updated_at = paper_orders.updated_at
		RETURNING id, created_at, updated_at
	`,
		o.DeploymentID, o.BucketTime.UTC(), o.Side, string(o.OrderType), string(o.TIF), o.Qty,
		o.LimitPrice, o.TriggerPrice, string(o.Status), o.FilledQty, o.FilledPrice, o.Charges, o.RejectReason,
	).Scan(&o.ID, &o.CreatedAt, &o.UpdatedAt)
	if err != nil {
		return Order{}, fmt.Errorf("paperledger: create order: %w", err)
	}
	return o, nil
}

func (s *PostgresStore) UpdateOrder(ctx context.Context, o Order) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE paper_orders
		SET status = $2, filled_qty = $3, filled_price = $4, charges = $5, reject_reason = $6, updated_at = now()
		WHERE id = $1
	`, o.ID, string(o.Status), o.FilledQty, o.FilledPrice, o.Charges, o.RejectReason)
	if err != nil {
		return fmt.Errorf("paperledger: update order: %w", err)
	}
	return nil
}

func (s *PostgresStore) ListRestingOrders(ctx context.Context, deploymentID string) ([]Order, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, deployment_id, bucket_time, side, order_type, tif, qty,
		       limit_price, trigger_price, status, filled_qty, filled_price, charges, reject_reason,
		       created_at, updated_at
		FROM paper_orders
		WHERE deployment_id = $1 AND status IN ('PENDING', 'TRIGGERED')
		ORDER BY bucket_time ASC, created_at ASC
	`, deploymentID)
	if err != nil {
		return nil, fmt.Errorf("paperledger: list resting orders: %w", err)
	}
	defer rows.Close()

	out := make([]Order, 0)
	for rows.Next() {
		var o Order
		if err := rows.Scan(
			&o.ID, &o.DeploymentID, &o.BucketTime, &o.Side, &o.OrderType, &o.TIF, &o.Qty,
			&o.LimitPrice, &o.TriggerPrice, &o.Status, &o.FilledQty, &o.FilledPrice, &o.Charges, &o.RejectReason,
			&o.CreatedAt, &o.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("paperledger: scan resting order: %w", err)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (s *PostgresStore) InsertTrade(ctx context.Context, tr Trade) (Trade, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Trade{}, fmt.Errorf("paperledger: begin insert trade tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var inserted bool
	err = tx.QueryRow(ctx, `
		INSERT INTO paper_trades (
			deployment_id, side, entry_time, entry_price, exit_time, exit_price,
			qty, gross_pnl, charges_and_taxes, net_pnl, is_win
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (deployment_id, entry_time, exit_time, side) DO NOTHING
		RETURNING id
	`,
		tr.DeploymentID, tr.Side, tr.EntryTime.UTC(), tr.EntryPrice, tr.ExitTime.UTC(), tr.ExitPrice,
		tr.Qty, tr.GrossPnl, tr.ChargesAndTaxes, tr.NetPnl, tr.IsWin,
	).Scan(&tr.ID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Already exists: fetch existing ID without double-counting stats.
			if qErr := tx.QueryRow(ctx, `
				SELECT id FROM paper_trades WHERE deployment_id = $1 AND entry_time = $2 AND exit_time = $3 AND side = $4
			`, tr.DeploymentID, tr.EntryTime.UTC(), tr.ExitTime.UTC(), tr.Side).Scan(&tr.ID); qErr != nil {
				return Trade{}, fmt.Errorf("paperledger: lookup existing trade: %w", qErr)
			}
		} else {
			return Trade{}, fmt.Errorf("paperledger: insert trade: %w", err)
		}
	} else {
		inserted = true
	}

	if inserted {
		winInc := 0
		lossInc := 0
		gpInc := 0.0
		glInc := 0.0
		if tr.IsWin {
			winInc = 1
			gpInc = tr.NetPnl
		} else {
			lossInc = 1
			if tr.NetPnl < 0 {
				glInc = -tr.NetPnl
			}
		}
		holdSecs := int64(tr.ExitTime.Sub(tr.EntryTime).Seconds())
		if holdSecs < 0 {
			holdSecs = 0
		}

		_, err = tx.Exec(ctx, `
			INSERT INTO paper_deployment_stats (
				deployment_id, total_trades, wins, losses, win_rate_pct,
				gross_profit, gross_loss, profit_factor, peak_equity, max_drawdown_pct,
				total_holding_secs, avg_holding_secs, updated_at
			)
			SELECT d.id, 1, $2::int, $3::int,
			       CASE WHEN $2::int = 1 THEN 100.0 ELSE 0.0 END,
			       $4::double precision, $5::double precision,
			       CASE WHEN $5::double precision > 0 THEN $4::double precision / $5::double precision ELSE $4::double precision END,
			       GREATEST(d.initial_capital, w.equity),
			       CASE WHEN GREATEST(d.initial_capital, w.equity) > 0
			            THEN GREATEST(0, (GREATEST(d.initial_capital, w.equity) - w.equity) / GREATEST(d.initial_capital, w.equity) * 100.0)
			            ELSE 0 END,
			       $6::bigint, $6::bigint, now()
			FROM paper_deployments d
			JOIN paper_wallets w ON w.deployment_id = d.id
			WHERE d.id = $1
			ON CONFLICT (deployment_id) DO UPDATE SET
				total_trades = paper_deployment_stats.total_trades + 1,
				wins = paper_deployment_stats.wins + $2::int,
				losses = paper_deployment_stats.losses + $3::int,
				win_rate_pct = ((paper_deployment_stats.wins + $2::int)::double precision / (paper_deployment_stats.total_trades + 1)::double precision) * 100.0,
				gross_profit = paper_deployment_stats.gross_profit + $4::double precision,
				gross_loss = paper_deployment_stats.gross_loss + $5::double precision,
				profit_factor = CASE WHEN (paper_deployment_stats.gross_loss + $5::double precision) > 0
				                     THEN (paper_deployment_stats.gross_profit + $4::double precision) / (paper_deployment_stats.gross_loss + $5::double precision)
				                     ELSE (paper_deployment_stats.gross_profit + $4::double precision) END,
				peak_equity = GREATEST(paper_deployment_stats.peak_equity, (SELECT equity FROM paper_wallets WHERE deployment_id = $1)),
				max_drawdown_pct = GREATEST(
					paper_deployment_stats.max_drawdown_pct,
					CASE WHEN GREATEST(paper_deployment_stats.peak_equity, (SELECT equity FROM paper_wallets WHERE deployment_id = $1)) > 0
					     THEN ((GREATEST(paper_deployment_stats.peak_equity, (SELECT equity FROM paper_wallets WHERE deployment_id = $1)) - (SELECT equity FROM paper_wallets WHERE deployment_id = $1)) / GREATEST(paper_deployment_stats.peak_equity, (SELECT equity FROM paper_wallets WHERE deployment_id = $1))) * 100.0
					     ELSE 0 END
				),
				total_holding_secs = paper_deployment_stats.total_holding_secs + $6::bigint,
				avg_holding_secs = (paper_deployment_stats.total_holding_secs + $6::bigint) / (paper_deployment_stats.total_trades + 1),
				updated_at = now()
		`, tr.DeploymentID, winInc, lossInc, gpInc, glInc, holdSecs)
		if err != nil {
			return Trade{}, fmt.Errorf("paperledger: update rolling stats: %w", err)
		}

		_, err = tx.Exec(ctx, `
			UPDATE paper_deployments d
			SET total_trades = s.total_trades,
			    win_rate_pct = s.win_rate_pct
			FROM paper_deployment_stats s
			WHERE d.id = $1 AND s.deployment_id = d.id
		`, tr.DeploymentID)
		if err != nil {
			return Trade{}, fmt.Errorf("paperledger: sync deployment stats: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return Trade{}, fmt.Errorf("paperledger: commit insert trade: %w", err)
	}
	return tr, nil
}

func (s *PostgresStore) ListTrades(ctx context.Context, deploymentID string) ([]Trade, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, deployment_id, side, entry_time, entry_price, exit_time, exit_price,
		       qty, gross_pnl, charges_and_taxes, net_pnl, is_win
		FROM paper_trades
		WHERE deployment_id = $1
		ORDER BY exit_time ASC, entry_time ASC
	`, deploymentID)
	if err != nil {
		return nil, fmt.Errorf("paperledger: list trades: %w", err)
	}
	defer rows.Close()

	out := make([]Trade, 0)
	for rows.Next() {
		var tr Trade
		if err := rows.Scan(
			&tr.ID, &tr.DeploymentID, &tr.Side, &tr.EntryTime, &tr.EntryPrice, &tr.ExitTime, &tr.ExitPrice,
			&tr.Qty, &tr.GrossPnl, &tr.ChargesAndTaxes, &tr.NetPnl, &tr.IsWin,
		); err != nil {
			return nil, fmt.Errorf("paperledger: scan trade: %w", err)
		}
		out = append(out, tr)
	}
	return out, rows.Err()
}

func (s *PostgresStore) AppendLedgerEvent(ctx context.Context, deploymentID string, bucketTime time.Time, eventType string, payload any) (LedgerEvent, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return LedgerEvent{}, fmt.Errorf("paperledger: marshal event payload: %w", err)
	}
	if len(raw) == 0 || string(raw) == "null" {
		raw = []byte("{}")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return LedgerEvent{}, fmt.Errorf("paperledger: begin append event tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Serialize seq assignment per deployment.
	if _, err := tx.Exec(ctx, `SELECT id FROM paper_deployments WHERE id = $1 FOR UPDATE`, deploymentID); err != nil {
		return LedgerEvent{}, fmt.Errorf("paperledger: lock deployment for ledger seq: %w", err)
	}

	var nextSeq int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM paper_ledger_events WHERE deployment_id = $1`, deploymentID).Scan(&nextSeq); err != nil {
		return LedgerEvent{}, fmt.Errorf("paperledger: next seq: %w", err)
	}

	hash := ComputeEventHash(nextSeq, bucketTime, eventType, raw)
	_, err = tx.Exec(ctx, `
		INSERT INTO paper_ledger_events (deployment_id, seq, bucket_time, event_type, payload_json, event_hash)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, deploymentID, nextSeq, bucketTime.UTC(), eventType, raw, hash)
	if err != nil {
		return LedgerEvent{}, fmt.Errorf("paperledger: insert ledger event: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return LedgerEvent{}, fmt.Errorf("paperledger: commit ledger event: %w", err)
	}

	return LedgerEvent{
		DeploymentID: deploymentID,
		Seq:          nextSeq,
		BucketTime:   bucketTime.UTC(),
		EventType:    eventType,
		Payload:      raw,
		EventHash:    hash,
	}, nil
}

func (s *PostgresStore) ListLedgerEvents(ctx context.Context, deploymentID string) ([]LedgerEvent, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT deployment_id, seq, bucket_time, event_type, payload_json, event_hash
		FROM paper_ledger_events
		WHERE deployment_id = $1
		ORDER BY seq ASC
	`, deploymentID)
	if err != nil {
		return nil, fmt.Errorf("paperledger: list ledger events: %w", err)
	}
	defer rows.Close()

	out := make([]LedgerEvent, 0)
	for rows.Next() {
		var ev LedgerEvent
		if err := rows.Scan(&ev.DeploymentID, &ev.Seq, &ev.BucketTime, &ev.EventType, &ev.Payload, &ev.EventHash); err != nil {
			return nil, fmt.Errorf("paperledger: scan ledger event: %w", err)
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *PostgresStore) LoadActiveDeployments(ctx context.Context) ([]ActiveDeploymentRuntime, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT d.id, d.user_id, d.strategy_version_id, d.stock_id, st.symbol, st.instrument_key,
		       st.lot_size, st.tick_size, sv.ast_hash,
		       d.timeframe, d.initial_capital, d.current_equity, d.sizing_mode, d.sizing_value,
		       d.max_positions, d.allow_short, d.cost_config_version,
		       d.slippage_config_json, d.risk_config_json, d.status,
		       d.win_rate_pct, d.total_trades, d.created_at,
		       d.activated_at, d.paused_at, d.killed_at, d.kill_reason,
		       (SELECT MAX(e.bucket_time) FROM paper_bar_evaluations e WHERE e.deployment_id = d.id) AS last_bar_time
		FROM paper_deployments d
		JOIN stocks st ON st.id = d.stock_id
		JOIN strategy_versions sv ON sv.id = d.strategy_version_id
		WHERE d.status = 'ACTIVE'
		ORDER BY d.created_at ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("paperledger: load active deployments: %w", err)
	}
	defer rows.Close()

	out := make([]ActiveDeploymentRuntime, 0)
	for rows.Next() {
		var rt ActiveDeploymentRuntime
		if err := rows.Scan(
			&rt.ID, &rt.UserID, &rt.StrategyVersionID, &rt.StockID, &rt.Symbol, &rt.InstrumentKey,
			&rt.LotSize, &rt.TickSize, &rt.SourceRef,
			&rt.Timeframe, &rt.InitialCapital, &rt.CurrentEquity, &rt.SizingMode, &rt.SizingValue,
			&rt.MaxPositions, &rt.AllowShort, &rt.CostConfigVersion,
			&rt.SlippageConfig, &rt.RiskConfig, &rt.Status,
			&rt.WinRatePct, &rt.TotalTrades, &rt.CreatedAt,
			&rt.ActivatedAt, &rt.PausedAt, &rt.KilledAt, &rt.KillReason,
			&rt.LastBarTime,
		); err != nil {
			return nil, fmt.Errorf("paperledger: scan active deployment: %w", err)
		}
		out = append(out, rt)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("paperledger: iterate active deployments: %w", err)
	}

	for i := range out {
		err = s.pool.QueryRow(ctx, `
			SELECT deployment_id, initial_capital, cash, equity, realized_pnl, unrealized_pnl, updated_at
			FROM paper_wallets WHERE deployment_id = $1
		`, out[i].ID).Scan(
			&out[i].Wallet.DeploymentID, &out[i].Wallet.InitialCapital, &out[i].Wallet.Cash,
			&out[i].Wallet.Equity, &out[i].Wallet.RealizedPnl, &out[i].Wallet.UnrealizedPnl, &out[i].Wallet.UpdatedAt,
		)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("paperledger: load wallet for %s: %w", out[i].ID, err)
		}
		resting, err := s.ListRestingOrders(ctx, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].RestingOrders = resting

		posRows, err := s.pool.Query(ctx, `
			SELECT id, deployment_id, stock_id, side, qty, avg_entry_price, unrealized_pnl, opened_at, updated_at
			FROM paper_positions WHERE deployment_id = $1
		`, out[i].ID)
		if err != nil {
			return nil, fmt.Errorf("paperledger: load positions for %s: %w", out[i].ID, err)
		}
		for posRows.Next() {
			var p paperstore.Position
			if scanErr := posRows.Scan(&p.ID, &p.DeploymentID, &p.StockID, &p.Side, &p.Qty, &p.AvgEntryPrice, &p.UnrealizedPnl, &p.OpenedAt, &p.UpdatedAt); scanErr != nil {
				posRows.Close()
				return nil, fmt.Errorf("paperledger: scan position for %s: %w", out[i].ID, scanErr)
			}
			out[i].OpenPositions = append(out[i].OpenPositions, p)
		}
		if posErr := posRows.Err(); posErr != nil {
			posRows.Close()
			return nil, fmt.Errorf("paperledger: iterate positions for %s: %w", out[i].ID, posErr)
		}
		posRows.Close()
	}

	return out, nil
}
