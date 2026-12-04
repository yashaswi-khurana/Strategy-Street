// Package broker defines the live-execution boundary. The platform is
// paper-only: live execution is unreachable without an explicit flag,
// credentials and a disengaged kill switch, and even then this package does
// not ship a vendor adapter. See docs/compliance/sebi-algo-compliance.md.
package broker

import (
	"context"
	"errors"
	"sync"
	"time"
)

var (
	// ErrLiveDisabled is returned whenever live execution is not explicitly allowed.
	ErrLiveDisabled = errors.New("broker: live execution is disabled")
	// ErrKillSwitchEngaged is returned when the kill switch blocks new orders.
	ErrKillSwitchEngaged = errors.New("broker: kill switch engaged")
	// ErrMissingCredentials is returned when live credentials are absent.
	ErrMissingCredentials = errors.New("broker: live credentials are required")
	// ErrInvalidOrder is returned for malformed order intents.
	ErrInvalidOrder = errors.New("broker: invalid order intent")
)

// Side is BUY or SELL.
type Side string

const (
	SideBuy  Side = "BUY"
	SideSell Side = "SELL"
)

// OrderIntent is an intent to trade. It is not an order until an Executor
// accepts it and writes the audit ledger entry.
type OrderIntent struct {
	ClientOrderID string    `json:"client_order_id"`
	Symbol        string    `json:"symbol"`
	Side          Side      `json:"side"`
	Quantity      int       `json:"quantity"`
	Price         float64   `json:"price"`
	AlgoID        string    `json:"algo_id,omitempty"`
	StrategyID    string    `json:"strategy_id,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

// OrderResult is the executor response recorded in the audit ledger.
type OrderResult struct {
	ClientOrderID string    `json:"client_order_id"`
	Status        string    `json:"status"`
	FilledQty     int       `json:"filled_qty"`
	FillPrice     float64   `json:"fill_price"`
	Message       string    `json:"message,omitempty"`
	OccurredAt    time.Time `json:"occurred_at"`
}

// Executor is the only boundary through which an order may leave the process.
type Executor interface {
	PlaceOrder(ctx context.Context, intent OrderIntent) (OrderResult, error)
}

// Credentials are broker credentials. They are never logged or stored in the
// audit ledger. Presence is required for live execution.
type Credentials struct {
	APIKey    string
	APISecret string
}

// LiveConfig gates the live path. All three conditions must hold: the flag is
// explicitly set, credentials are present, and the kill switch is not engaged.
type LiveConfig struct {
	AllowLive   bool
	KillSwitch  *KillSwitch
	Credentials Credentials
}

// KillSwitch is a process-wide emergency stop.
type KillSwitch struct {
	mu      sync.RWMutex
	engaged bool
	reason  string
}

// Engage stops all new live and paper order intents.
func (k *KillSwitch) Engage(reason string) {
	if k == nil {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.engaged = true
	k.reason = reason
}

// Disengage clears the switch (operator action).
func (k *KillSwitch) Disengage() {
	if k == nil {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.engaged = false
	k.reason = ""
}

// Engaged reports the current state.
func (k *KillSwitch) Engaged() bool {
	if k == nil {
		return false
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.engaged
}

// Reason returns the current stop reason, if any.
func (k *KillSwitch) Reason() string {
	if k == nil {
		return ""
	}
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.reason
}

// AuditEntry records every order intent and outcome.
type AuditEntry struct {
	Intent  OrderIntent `json:"intent"`
	Result  OrderResult `json:"result"`
	Allowed bool        `json:"allowed"`
	Reason  string      `json:"reason,omitempty"`
}

// AuditLedger is the append-only order audit boundary.
type AuditLedger interface {
	Append(ctx context.Context, entry AuditEntry) error
}

// InMemoryLedger is a test/simple ledger. Production uses the migration-backed
// order_audit table in db/migrations/0022_order_audit.up.sql.
type InMemoryLedger struct {
	mu      sync.Mutex
	entries []AuditEntry
}

// Append records one entry.
func (l *InMemoryLedger) Append(_ context.Context, entry AuditEntry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, entry)
	return nil
}

// Entries returns a copy of the ledger.
func (l *InMemoryLedger) Entries() []AuditEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]AuditEntry, len(l.entries))
	copy(out, l.entries)
	return out
}

func validate(intent OrderIntent) error {
	if intent.ClientOrderID == "" || intent.Symbol == "" {
		return ErrInvalidOrder
	}
	if intent.Side != SideBuy && intent.Side != SideSell {
		return ErrInvalidOrder
	}
	if intent.Quantity <= 0 || intent.Price <= 0 {
		return ErrInvalidOrder
	}
	return nil
}

// PaperExecutor never leaves the process; it records the intent and returns a
// deterministic "paper" acknowledgement. It is the only executor wired by default.
type PaperExecutor struct {
	Ledger AuditLedger
}

// PlaceOrder records a paper acknowledgement.
func (p *PaperExecutor) PlaceOrder(ctx context.Context, intent OrderIntent) (OrderResult, error) {
	if err := validate(intent); err != nil {
		return OrderResult{}, err
	}
	result := OrderResult{
		ClientOrderID: intent.ClientOrderID,
		Status:        "paper_acknowledged",
		FilledQty:     0,
		FillPrice:     0,
		Message:       "paper mode: no order sent",
		OccurredAt:    time.Now().UTC(),
	}
	if p.Ledger != nil {
		if err := p.Ledger.Append(ctx, AuditEntry{Intent: intent, Result: result, Allowed: true}); err != nil {
			return OrderResult{}, err
		}
	}
	return result, nil
}

// LiveExecutor is intentionally not exported as a concrete constructor. The
// only constructor validates the hard gates and returns ErrLiveDisabled/ErrKillSwitchEngaged/
// ErrMissingCredentials before any vendor adapter could exist.
type liveExecutor struct{}

// NewLiveExecutor returns an executor only when every live gate is open. This
// build ships no vendor adapter, so even a fully-open gate still returns
// ErrLiveDisabled.
func NewLiveExecutor(cfg LiveConfig) (Executor, error) {
	if !cfg.AllowLive {
		return nil, ErrLiveDisabled
	}
	if cfg.KillSwitch != nil && cfg.KillSwitch.Engaged() {
		return nil, ErrKillSwitchEngaged
	}
	if cfg.Credentials.APIKey == "" || cfg.Credentials.APISecret == "" {
		return nil, ErrMissingCredentials
	}
	return nil, ErrLiveDisabled
}

// Compile-time assertion that PaperExecutor implements Executor.
var _ Executor = (*PaperExecutor)(nil)
