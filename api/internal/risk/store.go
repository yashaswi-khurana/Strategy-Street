package risk

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/strategy-street/api/internal/paper"
	"github.com/strategy-street/api/internal/store/metadata"
)

const EventRiskBreach paper.EventType = "RiskBreach"

// RiskBreach is emitted on the paper event bus when a risk guard (e.g. daily max-loss kill switch) triggers.
type RiskBreach struct {
	DeploymentID string    `json:"deployment_id"`
	Rule         string    `json:"rule"`
	Severity     Severity  `json:"severity"`
	Action       Action    `json:"action"`
	Reason       string    `json:"reason"`
	BarTS        time.Time `json:"bar_ts"`
}

func (RiskBreach) EventType() paper.EventType { return EventRiskBreach }

// RiskEvent represents an auditable row in risk_events.
type RiskEvent struct {
	ID           string          `json:"id"`
	DeploymentID string          `json:"deployment_id"`
	Rule         string          `json:"rule"`
	Severity     Severity        `json:"severity"`
	Action       Action          `json:"action"`
	Context      json.RawMessage `json:"context"`
	BarTS        time.Time       `json:"bar_ts"`
	CreatedAt    time.Time       `json:"created_at"`
}

// RiskSummary is returned by GET /api/v1/paper-trading/deployments/{id}/risk.
type RiskSummary struct {
	DeploymentID      string      `json:"deployment_id"`
	Config            RiskConfig  `json:"config"`
	State             RiskState   `json:"state"`
	BreachesToday     []RiskEvent `json:"breaches_today"`
	CooldownActive    bool        `json:"cooldown_active"`
	CooldownRemaining int         `json:"cooldown_remaining"`
}

// EventStore persists and queries auditable risk events.
type EventStore interface {
	RecordRiskEvent(ctx context.Context, deploymentID, rule string, severity Severity, action Action, ctxPayload any, barTS time.Time) (RiskEvent, error)
	ListRiskEventsForDay(ctx context.Context, deploymentID string, dayIST time.Time) ([]RiskEvent, error)
}

// PostgresEventStore implements EventStore backed by PostgreSQL.
type PostgresEventStore struct {
	pool *pgxpool.Pool
}

// NewPostgresEventStore constructs a PostgresEventStore.
func NewPostgresEventStore(pool *pgxpool.Pool) *PostgresEventStore {
	return &PostgresEventStore{pool: pool}
}

func (s *PostgresEventStore) RecordRiskEvent(
	ctx context.Context,
	deploymentID, rule string,
	severity Severity,
	action Action,
	ctxPayload any,
	barTS time.Time,
) (RiskEvent, error) {
	raw, err := json.Marshal(ctxPayload)
	if err != nil {
		return RiskEvent{}, fmt.Errorf("risk: marshal context: %w", err)
	}
	if len(raw) == 0 || string(raw) == "null" {
		raw = []byte("{}")
	}

	var ev RiskEvent
	err = s.pool.QueryRow(ctx, `
		INSERT INTO risk_events (deployment_id, rule, severity, action, context_json, bar_ts)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, deployment_id, rule, severity, action, context_json, bar_ts, created_at
	`, deploymentID, rule, string(severity), string(action), raw, barTS.UTC()).Scan(
		&ev.ID, &ev.DeploymentID, &ev.Rule, &ev.Severity, &ev.Action, &ev.Context, &ev.BarTS, &ev.CreatedAt,
	)
	if err != nil {
		return RiskEvent{}, fmt.Errorf("risk: insert risk_event: %w", err)
	}
	return ev, nil
}

func (s *PostgresEventStore) ListRiskEventsForDay(ctx context.Context, deploymentID string, dayIST time.Time) ([]RiskEvent, error) {
	dayStart := metadata.ISTDate(dayIST)
	dayEnd := dayStart.Add(24 * time.Hour)

	rows, err := s.pool.Query(ctx, `
		SELECT id, deployment_id, rule, severity, action, context_json, bar_ts, created_at
		FROM risk_events
		WHERE deployment_id = $1 AND bar_ts >= $2 AND bar_ts < $3
		ORDER BY bar_ts DESC, created_at DESC
	`, deploymentID, dayStart.UTC(), dayEnd.UTC())
	if err != nil {
		return nil, fmt.Errorf("risk: list risk_events: %w", err)
	}
	defer rows.Close()

	out := make([]RiskEvent, 0)
	for rows.Next() {
		var ev RiskEvent
		if err := rows.Scan(&ev.ID, &ev.DeploymentID, &ev.Rule, &ev.Severity, &ev.Action, &ev.Context, &ev.BarTS, &ev.CreatedAt); err != nil {
			return nil, fmt.Errorf("risk: scan risk_event: %w", err)
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}
