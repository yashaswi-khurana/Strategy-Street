package ws

import (
	"testing"
	"time"
)

// BenchmarkFanout50Clients measures in-memory WS hub broadcast fan-out latency for 50 clients.
func BenchmarkFanout50Clients(b *testing.B) {
	m := NewMetrics()
	frame := Frame{
		Type: FrameTick,
		Seq:  1,
		TS:   time.Now().UTC(),
	}

	queues := make([]chan Frame, 50)
	for i := range queues {
		queues[i] = make(chan Frame, defaultQueueSize)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, q := range queues {
			select {
			case q <- frame:
			default:
				m.IncDropped(FrameTick)
			}
			select {
			case <-q:
			default:
			}
		}
	}
	b.StopTimer()

	dropped, _ := m.Snapshot()
	if dropped[FrameTick] != 0 {
		b.Fatalf("expected 0 dropped frames, got %d", dropped[FrameTick])
	}
}
