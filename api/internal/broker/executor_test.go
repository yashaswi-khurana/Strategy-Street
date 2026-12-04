package broker

import (
	"context"
	"errors"
	"testing"
	"time"
)

func intent() OrderIntent {
	return OrderIntent{
		ClientOrderID: "c1",
		Symbol:        "TCS",
		Side:          SideBuy,
		Quantity:      10,
		Price:         100,
		AlgoID:        "ALGO-1",
		StrategyID:    "s1",
		CreatedAt:     time.Now().UTC(),
	}
}

func TestLiveExecutorIsDisabledByDefault(t *testing.T) {
	_, err := NewLiveExecutor(LiveConfig{})
	if !errors.Is(err, ErrLiveDisabled) {
		t.Fatalf("expected ErrLiveDisabled, got %v", err)
	}
}

func TestLiveExecutorRequiresCredentials(t *testing.T) {
	_, err := NewLiveExecutor(LiveConfig{AllowLive: true})
	if !errors.Is(err, ErrMissingCredentials) {
		t.Fatalf("expected ErrMissingCredentials, got %v", err)
	}
}

func TestLiveExecutorNeverShipsVendorAdapter(t *testing.T) {
	cfg := LiveConfig{
		AllowLive:   true,
		Credentials: Credentials{APIKey: "key", APISecret: "secret"},
	}
	_, err := NewLiveExecutor(cfg)
	if !errors.Is(err, ErrLiveDisabled) {
		t.Fatalf("expected live to remain disabled without a vendor adapter, got %v", err)
	}
}

func TestKillSwitchBlocksLiveAndCanBeReset(t *testing.T) {
	kill := &KillSwitch{}
	kill.Engage("operator stop")
	if !kill.Engaged() || kill.Reason() == "" {
		t.Fatal("kill switch must be engaged with a reason")
	}
	_, err := NewLiveExecutor(LiveConfig{
		AllowLive:   true,
		KillSwitch:  kill,
		Credentials: Credentials{APIKey: "key", APISecret: "secret"},
	})
	if !errors.Is(err, ErrKillSwitchEngaged) {
		t.Fatalf("expected ErrKillSwitchEngaged, got %v", err)
	}
	kill.Disengage()
	if kill.Engaged() {
		t.Fatal("kill switch must disengage")
	}
}

func TestPaperExecutorWritesOnlyPaperAcknowledgements(t *testing.T) {
	ledger := &InMemoryLedger{}
	executor := &PaperExecutor{Ledger: ledger}
	result, err := executor.PlaceOrder(context.Background(), intent())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Status != "paper_acknowledged" || result.FilledQty != 0 {
		t.Fatalf("unexpected paper result: %+v", result)
	}
	entries := ledger.Entries()
	if len(entries) != 1 || !entries[0].Allowed {
		t.Fatalf("expected one audited paper entry, got %+v", entries)
	}
	if entries[0].Intent.Symbol != "TCS" || entries[0].Intent.AlgoID != "ALGO-1" {
		t.Fatalf("audit entry lost intent metadata: %+v", entries[0])
	}
}

func TestPaperExecutorRejectsInvalidIntent(t *testing.T) {
	executor := &PaperExecutor{Ledger: &InMemoryLedger{}}
	bad := intent()
	bad.Quantity = 0
	if _, err := executor.PlaceOrder(context.Background(), bad); !errors.Is(err, ErrInvalidOrder) {
		t.Fatalf("expected ErrInvalidOrder, got %v", err)
	}
}
