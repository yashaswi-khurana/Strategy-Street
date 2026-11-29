package paper

import (
	"context"
	"sync"
	"time"
)

// EventType identifies a paper deployment lifecycle event.
type EventType string

const (
	EventDeploymentActivated EventType = "DeploymentActivated"
	EventDeploymentPaused    EventType = "DeploymentPaused"
	EventDeploymentResumed   EventType = "DeploymentResumed"
	EventDeploymentKilled    EventType = "DeploymentKilled"
)

// Event is implemented by all paper deployment lifecycle events.
type Event interface {
	EventType() EventType
}

// DeploymentActivated is emitted when a deployment transitions to ACTIVE from DRAFT (or PAUSED via activate).
// SS-012 subscribes to acquire live market data; SS-026 subscribes to warm up candle history.
type DeploymentActivated struct {
	DeploymentID      string    `json:"deployment_id"`
	UserID            string    `json:"user_id"`
	StrategyVersionID string    `json:"strategy_version_id"`
	StockID           int64     `json:"stock_id"`
	Symbol            string    `json:"symbol"`
	InstrumentKey     string    `json:"instrument_key"`
	Timeframe         string    `json:"timeframe"`
	OccurredAt        time.Time `json:"occurred_at"`
}

func (DeploymentActivated) EventType() EventType { return EventDeploymentActivated }

// DeploymentPaused is emitted when an ACTIVE deployment transitions to PAUSED.
type DeploymentPaused struct {
	DeploymentID string    `json:"deployment_id"`
	UserID       string    `json:"user_id"`
	OccurredAt   time.Time `json:"occurred_at"`
}

func (DeploymentPaused) EventType() EventType { return EventDeploymentPaused }

// DeploymentResumed is emitted when a PAUSED deployment transitions back to ACTIVE via resume.
type DeploymentResumed struct {
	DeploymentID      string    `json:"deployment_id"`
	UserID            string    `json:"user_id"`
	StrategyVersionID string    `json:"strategy_version_id"`
	StockID           int64     `json:"stock_id"`
	Symbol            string    `json:"symbol"`
	InstrumentKey     string    `json:"instrument_key"`
	Timeframe         string    `json:"timeframe"`
	OccurredAt        time.Time `json:"occurred_at"`
}

func (DeploymentResumed) EventType() EventType { return EventDeploymentResumed }

// DeploymentKilled is emitted when a deployment transitions to terminal KILLED.
type DeploymentKilled struct {
	DeploymentID string    `json:"deployment_id"`
	UserID       string    `json:"user_id"`
	Reason       string    `json:"reason,omitempty"`
	OccurredAt   time.Time `json:"occurred_at"`
}

func (DeploymentKilled) EventType() EventType { return EventDeploymentKilled }

// EventBus publishes and subscribes to paper deployment lifecycle events.
type EventBus interface {
	Publish(ctx context.Context, events ...Event) error
	Subscribe(buffer int) (<-chan Event, func())
}

// InMemoryBus is a thread-safe in-process fan-out EventBus.
type InMemoryBus struct {
	mu     sync.RWMutex
	nextID int
	subs   map[int]chan Event
}

// NewInMemoryBus constructs an empty InMemoryBus.
func NewInMemoryBus() *InMemoryBus {
	return &InMemoryBus{
		subs: make(map[int]chan Event),
	}
}

// Subscribe registers a buffered listener and returns its channel and an idempotent unsubscribe func.
func (b *InMemoryBus) Subscribe(buffer int) (<-chan Event, func()) {
	if buffer <= 0 {
		buffer = 16
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	id := b.nextID
	b.nextID++
	ch := make(chan Event, buffer)
	b.subs[id] = ch

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			b.mu.Lock()
			if c, ok := b.subs[id]; ok {
				delete(b.subs, id)
				close(c)
			}
			b.mu.Unlock()
		})
	}
	return ch, unsub
}

// Publish fans out events to all active subscribers without blocking slow consumers.
func (b *InMemoryBus) Publish(_ context.Context, events ...Event) error {
	if b == nil || len(events) == 0 {
		return nil
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, ev := range events {
		if ev == nil {
			continue
		}
		for _, ch := range b.subs {
			select {
			case ch <- ev:
			default:
			}
		}
	}
	return nil
}
