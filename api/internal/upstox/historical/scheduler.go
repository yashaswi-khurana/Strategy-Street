package historical

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/strategy-street/api/internal/store/candles"
)

var errClientClosed = errors.New("upstox historical client closed")

type jobResult struct {
	candles []candles.Candle
	err     error
}

type jobFunc func(ctx context.Context, queueWait time.Duration) ([]candles.Candle, error)

type scheduledJob struct {
	ctx        context.Context
	priority   Priority
	enqueuedAt time.Time
	fn         jobFunc
	done       chan jobResult
}

const maxP1BurstWhenP2Waiting = 2

type priorityScheduler struct {
	mu              sync.Mutex
	cond            *sync.Cond
	queues          [3][]*scheduledJob
	p1Burst         int
	closed          bool
	closeOnce       sync.Once
	starvationAfter time.Duration
	now             func() time.Time
	metrics         *Metrics
	wg              sync.WaitGroup
}

func newPriorityScheduler(workers int, starvationAfter time.Duration, now func() time.Time, metrics *Metrics) *priorityScheduler {
	s := &priorityScheduler{
		starvationAfter: starvationAfter,
		now:             now,
		metrics:         metrics,
	}
	s.cond = sync.NewCond(&s.mu)

	for i := 0; i < workers; i++ {
		s.wg.Add(1)
		go s.worker()
	}
	return s
}

func (s *priorityScheduler) enqueueAndWait(ctx context.Context, p Priority, fn jobFunc) ([]candles.Candle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	job := &scheduledJob{
		ctx:        ctx,
		priority:   p,
		enqueuedAt: s.now(),
		fn:         fn,
		done:       make(chan jobResult, 1),
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errClientClosed
	}
	s.queues[p] = append(s.queues[p], job)
	s.metrics.incQueueDepth(p)
	s.cond.Signal()
	s.mu.Unlock()

	select {
	case res := <-job.done:
		return res.candles, res.err
	case <-ctx.Done():
		s.removeIfQueued(job)
		return nil, ctx.Err()
	}
}

func (s *priorityScheduler) removeIfQueued(target *scheduledJob) {
	s.mu.Lock()
	defer s.mu.Unlock()

	q := s.queues[target.priority]
	for i, j := range q {
		if j == target {
			copy(q[i:], q[i+1:])
			q[len(q)-1] = nil
			s.queues[target.priority] = q[:len(q)-1]
			s.metrics.decQueueDepth(target.priority)
			return
		}
	}
}

func (s *priorityScheduler) worker() {
	defer s.wg.Done()

	for {
		s.mu.Lock()
		for !s.closed && s.totalLenLocked() == 0 {
			s.cond.Wait()
		}
		if s.closed {
			s.mu.Unlock()
			return
		}
		job := s.popLocked(s.now())
		s.metrics.decQueueDepth(job.priority)
		s.mu.Unlock()

		if err := job.ctx.Err(); err != nil {
			job.done <- jobResult{err: err}
			continue
		}

		queueWait := s.now().Sub(job.enqueuedAt)
		bars, err := job.fn(job.ctx, queueWait)
		job.done <- jobResult{candles: bars, err: err}
	}
}

func (s *priorityScheduler) totalLenLocked() int {
	return len(s.queues[P1UI]) + len(s.queues[P2PaperWarmup]) + len(s.queues[P3Background])
}

func (s *priorityScheduler) popLocked(now time.Time) *scheduledJob {
	if p3 := s.queues[P3Background]; len(p3) > 0 && now.Sub(p3[0].enqueuedAt) >= s.starvationAfter {
		return s.popHeadLocked(P3Background)
	}
	if p2 := s.queues[P2PaperWarmup]; len(p2) > 0 {
		if s.p1Burst >= maxP1BurstWhenP2Waiting || now.Sub(p2[0].enqueuedAt) >= s.starvationAfter {
			s.p1Burst = 0
			return s.popHeadLocked(P2PaperWarmup)
		}
	}
	for _, p := range []Priority{P1UI, P2PaperWarmup, P3Background} {
		if len(s.queues[p]) > 0 {
			if p == P1UI && len(s.queues[P2PaperWarmup]) > 0 {
				s.p1Burst++
			} else if p != P1UI {
				s.p1Burst = 0
			}
			return s.popHeadLocked(p)
		}
	}
	return nil
}

func (s *priorityScheduler) popHeadLocked(p Priority) *scheduledJob {
	q := s.queues[p]
	job := q[0]
	q[0] = nil
	s.queues[p] = q[1:]
	return job
}

func (s *priorityScheduler) close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		for _, p := range []Priority{P1UI, P2PaperWarmup, P3Background} {
			for i, job := range s.queues[p] {
				s.metrics.decQueueDepth(p)
				job.done <- jobResult{err: errClientClosed}
				s.queues[p][i] = nil
			}
			s.queues[p] = nil
		}
		s.cond.Broadcast()
		s.mu.Unlock()

		s.wg.Wait()
	})
	return nil
}
