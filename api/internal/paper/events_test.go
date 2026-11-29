package paper_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/paper"
)

func TestInMemoryBus_PublishSubscribe(t *testing.T) {
	bus := paper.NewInMemoryBus()
	ch1, unsub1 := bus.Subscribe(4)
	defer unsub1()
	ch2, unsub2 := bus.Subscribe(4)
	defer unsub2()

	ev := paper.DeploymentActivated{
		DeploymentID:      "dep-1",
		UserID:            "user-1",
		StrategyVersionID: "ver-1",
		StockID:           42,
		Symbol:            "RELIANCE",
		InstrumentKey:     "NSE_EQ|INE002A01018",
		Timeframe:         "5m",
		OccurredAt:        time.Now().UTC(),
	}

	require.NoError(t, bus.Publish(context.Background(), ev))

	got1 := <-ch1
	got2 := <-ch2
	require.Equal(t, paper.EventDeploymentActivated, got1.EventType())
	require.Equal(t, ev, got1)
	require.Equal(t, ev, got2)

	unsub1()
	unsub1() // idempotent
}
