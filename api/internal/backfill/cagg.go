package backfill

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/strategy-street/api/internal/store/candles"
)

// caggRefreshChunk bounds each refresh_continuous_aggregate call. Backfilled
// 1m ranges can be multi-year; an unbounded refresh would monopolise a worker.
const caggRefreshChunk = 30 * 24 * time.Hour

type caggView struct {
	name string
	pad  time.Duration
}

// caggViews lists the aggregates that must be materialized for a timeframe, in
// dependency order, and the guard band needed so a refresh window covers whole
// buckets. Three-minute through daily views read candles_1m; macro views read
// candles_1d, so the parent is refreshed first.
var caggViews = map[candles.Timeframe][]caggView{
	candles.Timeframe3m:  {{name: "candles_3m", pad: 3 * time.Minute}},
	candles.Timeframe5m:  {{name: "candles_5m", pad: 5 * time.Minute}},
	candles.Timeframe10m: {{name: "candles_10m", pad: 10 * time.Minute}},
	candles.Timeframe15m: {{name: "candles_15m", pad: 15 * time.Minute}},
	candles.Timeframe30m: {{name: "candles_30m", pad: 30 * time.Minute}},
	candles.Timeframe1h:  {{name: "candles_1h", pad: time.Hour}},
	candles.Timeframe3h:  {{name: "candles_3h", pad: 3 * time.Hour}},
	candles.Timeframe1d:  {{name: "candles_1d", pad: 24 * time.Hour}},
	candles.Timeframe15d: {
		{name: "candles_1d", pad: 24 * time.Hour},
		{name: "candles_15d", pad: 15 * 24 * time.Hour},
	},
	candles.Timeframe1mo: {
		{name: "candles_1d", pad: 24 * time.Hour},
		{name: "candles_1mo", pad: 31 * 24 * time.Hour},
	},
	candles.Timeframe6mo: {
		{name: "candles_1d", pad: 24 * time.Hour},
		{name: "candles_6mo", pad: 184 * 24 * time.Hour},
	},
	candles.Timeframe1y: {
		{name: "candles_1d", pad: 24 * time.Hour},
		{name: "candles_1y", pad: 366 * 24 * time.Hour},
	},
}

type caggExecer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// refreshCAGGs materializes the aggregate hierarchy for tf over [from, to)
// from the 1m rows already stored. It is idempotent and safe to call again.
//
// shortcut: a multi-year macro range can outlast the 5 minute job timeout;
// move refresh to dedicated jobs if that becomes common.
func refreshCAGGs(ctx context.Context, db caggExecer, tf candles.Timeframe, from, to time.Time) error {
	if db == nil {
		return nil
	}
	views := caggViews[tf]
	if len(views) == 0 {
		return nil
	}
	start, end := from.UTC(), to.UTC()
	if start.IsZero() || !start.Before(end) {
		return nil
	}

	for chunkStart := start; chunkStart.Before(end); chunkStart = chunkStart.Add(caggRefreshChunk) {
		chunkEnd := chunkStart.Add(caggRefreshChunk)
		if chunkEnd.After(end) {
			chunkEnd = end
		}
		for _, view := range views {
			query := fmt.Sprintf(
				"CALL refresh_continuous_aggregate('%s', $1::timestamptz, $2::timestamptz)",
				view.name,
			)
			if _, err := db.Exec(ctx, query, chunkStart.Add(-view.pad), chunkEnd.Add(view.pad)); err != nil {
				return fmt.Errorf("backfill: refresh %s for %s: %w", view.name, tf, err)
			}
		}
	}
	return nil
}

// RefreshCAGGs materializes the derived candles for tf after a backfill has
// written 1m bars, so the requested timeframe is readable from the DB.
func (s *Scheduler) RefreshCAGGs(ctx context.Context, tf candles.Timeframe, from, to time.Time) error {
	if s == nil {
		return nil
	}
	return refreshCAGGs(ctx, s.cfg.DB, tf, from, to)
}
