package ws

import (
	"sync"
	"time"
)

// PaperStatsPublisher throttles PAPER_STATS frames to at most once per interval (default 1s)
// per deployment, with a trailing-edge timer flush so the final update is never dropped.
type PaperStatsPublisher struct {
	hub      Hub
	interval time.Duration

	mu     sync.Mutex
	closed bool
	states map[string]*depThrottleState
}

type depThrottleState struct {
	lastSent time.Time
	pending  *PaperStatsPayload
	timer    *time.Timer
}

// NewPaperStatsPublisher constructs a PaperStatsPublisher wrapping hub.
func NewPaperStatsPublisher(hub Hub, interval time.Duration) *PaperStatsPublisher {
	if interval <= 0 {
		interval = time.Second
	}
	return &PaperStatsPublisher{
		hub:      hub,
		interval: interval,
		states:   make(map[string]*depThrottleState),
	}
}

// Publish emits a PAPER_STATS frame immediately if >= interval has elapsed since the last emit
// for deploymentID, or schedules a trailing-edge flush at the end of the window.
func (p *PaperStatsPublisher) Publish(payload PaperStatsPayload) {
	if p == nil || p.hub == nil {
		return
	}
	now := time.Now().UTC()

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	st, ok := p.states[payload.DeploymentID]
	if !ok {
		st = &depThrottleState{}
		p.states[payload.DeploymentID] = st
	}

	elapsed := now.Sub(st.lastSent)
	if st.lastSent.IsZero() || elapsed >= p.interval {
		if st.timer != nil {
			st.timer.Stop()
			st.timer = nil
		}
		st.pending = nil
		st.lastSent = now
		p.mu.Unlock()
		p.send(payload, now)
		return
	}

	// Inside throttle window: store latest payload and schedule trailing flush if not already armed.
	cp := payload
	st.pending = &cp
	if st.timer == nil {
		wait := p.interval - elapsed
		depID := payload.DeploymentID
		st.timer = time.AfterFunc(wait, func() {
			p.flush(depID)
		})
	}
	p.mu.Unlock()
}

func (p *PaperStatsPublisher) flush(depID string) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	st, ok := p.states[depID]
	if !ok || st.pending == nil {
		if ok {
			st.timer = nil
		}
		p.mu.Unlock()
		return
	}
	payload := *st.pending
	st.pending = nil
	st.timer = nil
	now := time.Now().UTC()
	st.lastSent = now
	p.mu.Unlock()

	p.send(payload, now)
}

func (p *PaperStatsPublisher) send(payload PaperStatsPayload, ts time.Time) {
	p.hub.BroadcastAll(Frame{
		Type:       FramePaperStats,
		TS:         ts,
		PaperStats: &payload,
	})
}

// Close cancels any pending trailing timers.
func (p *PaperStatsPublisher) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for _, st := range p.states {
		if st.timer != nil {
			st.timer.Stop()
			st.timer = nil
		}
	}
}
