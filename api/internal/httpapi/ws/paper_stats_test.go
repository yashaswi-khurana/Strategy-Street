package ws_test

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/httpapi/ws"
)

type captureHub struct {
	mu     sync.Mutex
	frames []ws.Frame
}

func (h *captureHub) HandleConn(_ context.Context, _ http.ResponseWriter, _ *http.Request) {}
func (h *captureHub) Broadcast(_ int32, msg ws.Frame)                                     {}
func (h *captureHub) Stats() ws.HubStats                                                  { return ws.HubStats{} }
func (h *captureHub) BroadcastAll(msg ws.Frame) {
	h.mu.Lock()
	h.frames = append(h.frames, msg)
	h.mu.Unlock()
}
func (h *captureHub) snapshot() []ws.Frame {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]ws.Frame(nil), h.frames...)
}

func TestPaperStatsPublisher_ThrottleAndTrailingFlush(t *testing.T) {
	hub := &captureHub{}
	pub := ws.NewPaperStatsPublisher(hub, 80*time.Millisecond)
	defer pub.Close()

	// Burst 10 updates within a few milliseconds:
	// 1st emits immediately, 2..10 coalesce into trailing-edge flush delivering #10!
	for i := 1; i <= 10; i++ {
		pub.Publish(ws.PaperStatsPayload{
			DeploymentID: "dep-1",
			Equity:       100000 + float64(i*100),
			WinRatePct:   60,
			Trades:       i,
			DayPnl:       float64(i * 100),
		})
	}

	gotImmediate := hub.snapshot()
	require.Len(t, gotImmediate, 1)
	require.Equal(t, 1, gotImmediate[0].PaperStats.Trades)

	require.Eventually(t, func() bool {
		return len(hub.snapshot()) == 2
	}, 500*time.Millisecond, 10*time.Millisecond)

	final := hub.snapshot()
	require.Len(t, final, 2)
	require.Equal(t, ws.FramePaperStats, final[1].Type)
	require.Equal(t, 10, final[1].PaperStats.Trades)
	require.InDelta(t, 101000.0, final[1].PaperStats.Equity, 1e-6)
}
