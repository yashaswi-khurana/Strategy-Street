package main

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/strategy-street/api/internal/upstox/auth"
)

const (
	istHour          = 3
	istMinute        = 15
	markStaleTimeout = 10 * time.Second
)

type upstoxStaleMarker interface {
	MarkStale(ctx context.Context) error
	Status() auth.Status
}

func istLocation() *time.Location {
	loc, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		return time.FixedZone("IST", 5*3600+30*60)
	}
	return loc
}

func nextDailyISTRun(now time.Time, hour, minute int, loc *time.Location) time.Time {
	if loc == nil {
		loc = istLocation()
	}
	nowInLoc := now.In(loc)
	next := time.Date(nowInLoc.Year(), nowInLoc.Month(), nowInLoc.Day(), hour, minute, 0, 0, loc)
	if !next.After(nowInLoc) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

func runUpstoxStaleTrigger(ctx context.Context, marker upstoxStaleMarker, logger *slog.Logger, scheduled time.Time) {
	if marker == nil {
		return
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	callCtx, cancel := context.WithTimeout(ctx, markStaleTimeout)
	defer cancel()

	if err := marker.MarkStale(callCtx); err != nil {
		logger.Error("scheduled upstox mark-stale failed",
			slog.String("error", err.Error()),
			slog.String("scheduled_ist", scheduled.Format(time.RFC3339)),
		)
		return
	}

	logger.Warn("upstox daily token refresh reminder: token marked stale at 03:15 IST",
		slog.String("status", string(marker.Status())),
		slog.String("scheduled_ist", scheduled.Format(time.RFC3339)),
	)
}

func startUpstoxStaleScheduler(ctx context.Context, marker upstoxStaleMarker, logger *slog.Logger, wg *sync.WaitGroup) {
	if marker == nil {
		return
	}
	loc := istLocation()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			next := nextDailyISTRun(time.Now(), istHour, istMinute, loc)
			delay := time.Until(next)
			if delay < 0 {
				delay = 0
			}

			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				runUpstoxStaleTrigger(ctx, marker, logger, next)
			}
		}
	}()
}
