package paperstats

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/strategy-street/api/internal/store/metadata"
	paperstore "github.com/strategy-street/api/internal/store/paper"
	"github.com/strategy-street/api/internal/store/paperledger"
)

// PostgresStore implements Store backed by PostgreSQL.
type PostgresStore struct {
	pool   *pgxpool.Pool
	logger *slog.Logger
}

// NewPostgresStore constructs a PostgresStore.
func NewPostgresStore(pool *pgxpool.Pool, logger *slog.Logger) *PostgresStore {
	if logger == nil {
		logger = slog.Default()
	}
	return &PostgresStore{pool: pool, logger: logger}
}

// GetSummary returns O(1)-per-deployment stats joined from paper_deployments, paper_wallets, and paper_deployment_stats.
func (s *PostgresStore) GetSummary(ctx context.Context, userID string) (*PortfolioSummary, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT d.id, st.symbol, d.timeframe, d.status,
		       w.initial_capital, w.equity, w.cash, w.realized_pnl, w.unrealized_pnl,
		       COALESCE(ps.total_trades, 0), COALESCE(ps.wins, 0), COALESCE(ps.losses, 0),
		       COALESCE(ps.win_rate_pct, 0), COALESCE(ps.profit_factor, 0),
		       COALESCE(ps.max_drawdown_pct, 0), COALESCE(ps.avg_holding_secs, 0)
		FROM paper_deployments d
		JOIN stocks st ON st.id = d.stock_id
		JOIN paper_wallets w ON w.deployment_id = d.id
		LEFT JOIN paper_deployment_stats ps ON ps.deployment_id = d.id
		WHERE d.user_id = $1
		ORDER BY d.created_at DESC
	`, userID)
	if err != nil {
		return nil, fmt.Errorf("paperstats: query summary: %w", err)
	}
	defer rows.Close()

	summary := &PortfolioSummary{
		Deployments: make([]DeploymentSummary, 0),
	}
	var totalHoldWeighted int64
	for rows.Next() {
		var row DeploymentSummary
		if err := rows.Scan(
			&row.DeploymentID, &row.Symbol, &row.Timeframe, &row.Status,
			&row.InitialCapital, &row.Equity, &row.Cash, &row.RealizedPnl, &row.UnrealizedPnl,
			&row.TotalTrades, &row.Wins, &row.Losses,
			&row.WinRatePct, &row.ProfitFactor,
			&row.MaxDrawdownPct, &row.AvgHoldingPeriod,
		); err != nil {
			return nil, fmt.Errorf("paperstats: scan summary row: %w", err)
		}
		if row.InitialCapital > 0 {
			row.TotalReturnPct = ((row.Equity - row.InitialCapital) / row.InitialCapital) * 100.0
		}
		summary.Deployments = append(summary.Deployments, row)

		summary.InitialCapital += row.InitialCapital
		summary.Equity += row.Equity
		summary.Cash += row.Cash
		summary.RealizedPnl += row.RealizedPnl
		summary.UnrealizedPnl += row.UnrealizedPnl
		summary.TotalTrades += row.TotalTrades
		summary.Wins += row.Wins
		summary.Losses += row.Losses
		if row.MaxDrawdownPct > summary.MaxDrawdownPct {
			summary.MaxDrawdownPct = row.MaxDrawdownPct
		}
		totalHoldWeighted += row.AvgHoldingPeriod * int64(row.TotalTrades)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("paperstats: iterate summary: %w", err)
	}

	if summary.InitialCapital > 0 {
		summary.TotalReturnPct = ((summary.Equity - summary.InitialCapital) / summary.InitialCapital) * 100.0
	}
	if summary.TotalTrades > 0 {
		summary.WinRatePct = (float64(summary.Wins) / float64(summary.TotalTrades)) * 100.0
		summary.AvgHoldingPeriod = totalHoldWeighted / int64(summary.TotalTrades)
	}
	return summary, nil
}

// ListTradesKeyset returns keyset-paginated closed trades ordered by (exit_time DESC, id DESC).
func (s *PostgresStore) ListTradesKeyset(ctx context.Context, deploymentID, userID, cursor string, limit int) (*TradesPage, error) {
	if err := s.verifyOwner(ctx, deploymentID, userID); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	var rows pgx.Rows
	var err error
	if cursor == "" {
		rows, err = s.pool.Query(ctx, `
			SELECT id, deployment_id, side, entry_time, entry_price, exit_time, exit_price,
			       qty, gross_pnl, charges_and_taxes, net_pnl, is_win
			FROM paper_trades
			WHERE deployment_id = $1
			ORDER BY exit_time DESC, id DESC
			LIMIT $2
		`, deploymentID, limit+1)
	} else {
		curTime, curID, decErr := decodeCursor(cursor)
		if decErr != nil {
			return nil, fmt.Errorf("%w: invalid cursor", paperstore.ErrInvalidInput)
		}
		rows, err = s.pool.Query(ctx, `
			SELECT id, deployment_id, side, entry_time, entry_price, exit_time, exit_price,
			       qty, gross_pnl, charges_and_taxes, net_pnl, is_win
			FROM paper_trades
			WHERE deployment_id = $1 AND (exit_time, id) < ($2, $3)
			ORDER BY exit_time DESC, id DESC
			LIMIT $4
		`, deploymentID, curTime.UTC(), curID, limit+1)
	}
	if err != nil {
		return nil, fmt.Errorf("paperstats: list trades keyset: %w", err)
	}
	defer rows.Close()

	trades := make([]paperledger.Trade, 0, limit)
	for rows.Next() {
		var tr paperledger.Trade
		if err := rows.Scan(
			&tr.ID, &tr.DeploymentID, &tr.Side, &tr.EntryTime, &tr.EntryPrice, &tr.ExitTime, &tr.ExitPrice,
			&tr.Qty, &tr.GrossPnl, &tr.ChargesAndTaxes, &tr.NetPnl, &tr.IsWin,
		); err != nil {
			return nil, fmt.Errorf("paperstats: scan trade: %w", err)
		}
		trades = append(trades, tr)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("paperstats: iterate trades: %w", err)
	}

	page := &TradesPage{Trades: trades}
	if len(trades) > limit {
		page.Trades = trades[:limit]
		last := page.Trades[limit-1]
		page.NextCursor = encodeCursor(last.ExitTime, last.ID)
	}
	return page, nil
}

// GetEquityCurve returns IST-ordered cumulative equity points for a deployment.
func (s *PostgresStore) GetEquityCurve(ctx context.Context, deploymentID, userID, _ string) ([]EquityPoint, error) {
	if err := s.verifyOwner(ctx, deploymentID, userID); err != nil {
		return nil, err
	}

	var initCap float64
	var createdAt time.Time
	err := s.pool.QueryRow(ctx, `SELECT initial_capital, created_at FROM paper_deployments WHERE id = $1`, deploymentID).Scan(&initCap, &createdAt)
	if err != nil {
		return nil, fmt.Errorf("paperstats: get deployment for equity curve: %w", err)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT exit_time, net_pnl
		FROM paper_trades
		WHERE deployment_id = $1
		ORDER BY exit_time ASC, id ASC
	`, deploymentID)
	if err != nil {
		return nil, fmt.Errorf("paperstats: query equity curve trades: %w", err)
	}
	defer rows.Close()

	points := []EquityPoint{
		{
			TimeIST: createdAt.In(metadata.LocationIST).Format(time.RFC3339),
			Equity:  initCap,
		},
	}
	cum := initCap
	for rows.Next() {
		var exitTime time.Time
		var netPnl float64
		if err := rows.Scan(&exitTime, &netPnl); err != nil {
			return nil, fmt.Errorf("paperstats: scan equity point: %w", err)
		}
		cum += netPnl
		points = append(points, EquityPoint{
			TimeIST: exitTime.In(metadata.LocationIST).Format(time.RFC3339),
			Equity:  cum,
		})
	}
	return points, rows.Err()
}

// ReconcileAll recomputes stats from paper_trades for every deployment and repairs any drift.
func (s *PostgresStore) ReconcileAll(ctx context.Context) ([]ReconcileDelta, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, initial_capital FROM paper_deployments`)
	if err != nil {
		return nil, fmt.Errorf("paperstats: list deployments for reconcile: %w", err)
	}
	type depRef struct {
		id      string
		initCap float64
	}
	var deps []depRef
	for rows.Next() {
		var d depRef
		if err := rows.Scan(&d.id, &d.initCap); err != nil {
			rows.Close()
			return nil, err
		}
		deps = append(deps, d)
	}
	rows.Close()

	deltas := make([]ReconcileDelta, 0)
	for _, d := range deps {
		tRows, err := s.pool.Query(ctx, `
			SELECT entry_time, exit_time, net_pnl, is_win
			FROM paper_trades
			WHERE deployment_id = $1
			ORDER BY exit_time ASC, id ASC
		`, d.id)
		if err != nil {
			return nil, fmt.Errorf("paperstats: query trades for reconcile %s: %w", d.id, err)
		}

		var total, wins, losses int
		var gp, gl float64
		var holdSum int64
		eq := d.initCap
		peak := d.initCap
		maxDD := 0.0

		for tRows.Next() {
			var entryT, exitT time.Time
			var netPnl float64
			var isWin bool
			if err := tRows.Scan(&entryT, &exitT, &netPnl, &isWin); err != nil {
				tRows.Close()
				return nil, err
			}
			total++
			if isWin {
				wins++
				gp += netPnl
			} else {
				losses++
				if netPnl < 0 {
					gl += -netPnl
				}
			}
			if h := int64(exitT.Sub(entryT).Seconds()); h > 0 {
				holdSum += h
			}
			eq += netPnl
			if eq > peak {
				peak = eq
			}
			if peak > 0 {
				if dd := ((peak - eq) / peak) * 100.0; dd > maxDD {
					maxDD = dd
				}
			}
		}
		tRows.Close()

		winRate := 0.0
		var avgHold int64
		if total > 0 {
			winRate = (float64(wins) / float64(total)) * 100.0
			avgHold = holdSum / int64(total)
		}
		pf := gp
		if gl > 0 {
			pf = gp / gl
		}

		var oldTotal int
		var oldWinRate float64
		err = s.pool.QueryRow(ctx, `
			SELECT total_trades, win_rate_pct FROM paper_deployment_stats WHERE deployment_id = $1
		`, d.id).Scan(&oldTotal, &oldWinRate)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}

		if oldTotal != total || math.Abs(oldWinRate-winRate) > 1e-6 {
			deltas = append(deltas, ReconcileDelta{
				DeploymentID: d.id,
				OldTrades:    oldTotal,
				NewTrades:    total,
				OldWinRate:   oldWinRate,
				NewWinRate:   winRate,
			})
			s.logger.Warn("paper_deployment_stats drift repaired",
				slog.String("deployment_id", d.id),
				slog.Int("old_trades", oldTotal),
				slog.Int("new_trades", total),
				slog.Float64("old_win_rate", oldWinRate),
				slog.Float64("new_win_rate", winRate),
			)
		}

		_, err = s.pool.Exec(ctx, `
			INSERT INTO paper_deployment_stats (
				deployment_id, total_trades, wins, losses, win_rate_pct,
				gross_profit, gross_loss, profit_factor, peak_equity, max_drawdown_pct,
				total_holding_secs, avg_holding_secs, updated_at
			) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, now())
			ON CONFLICT (deployment_id) DO UPDATE SET
				total_trades = EXCLUDED.total_trades,
				wins = EXCLUDED.wins,
				losses = EXCLUDED.losses,
				win_rate_pct = EXCLUDED.win_rate_pct,
				gross_profit = EXCLUDED.gross_profit,
				gross_loss = EXCLUDED.gross_loss,
				profit_factor = EXCLUDED.profit_factor,
				peak_equity = EXCLUDED.peak_equity,
				max_drawdown_pct = EXCLUDED.max_drawdown_pct,
				total_holding_secs = EXCLUDED.total_holding_secs,
				avg_holding_secs = EXCLUDED.avg_holding_secs,
				updated_at = now()
		`, d.id, total, wins, losses, winRate, gp, gl, pf, peak, maxDD, holdSum, avgHold)
		if err != nil {
			return nil, fmt.Errorf("paperstats: upsert reconciled stats %s: %w", d.id, err)
		}
	}
	return deltas, nil
}

func (s *PostgresStore) verifyOwner(ctx context.Context, deploymentID, userID string) error {
	var owner string
	err := s.pool.QueryRow(ctx, `SELECT user_id FROM paper_deployments WHERE id = $1`, deploymentID).Scan(&owner)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return paperstore.ErrNotFound
		}
		return err
	}
	if userID != "" && owner != userID {
		return paperstore.ErrForbidden
	}
	return nil
}

func encodeCursor(t time.Time, id string) string {
	raw := fmt.Sprintf("%d|%s", t.UTC().UnixNano(), id)
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeCursor(cursor string) (time.Time, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return time.Time{}, "", err
	}
	parts := strings.SplitN(string(raw), "|", 2)
	if len(parts) != 2 {
		return time.Time{}, "", errors.New("malformed cursor")
	}
	ns, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return time.Time{}, "", err
	}
	return time.Unix(0, ns).UTC(), parts[1], nil
}
