package backfill

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/strategy-street/api/internal/store/candles"
)

const gapReasonMissingCandles = "missing_candles"

// gapDetectionQuery computes expected 1-minute trading-session buckets in Asia/Kolkata
// (honoring market_sessions overrides, excluding exchange_holidays and weekends) and
// subtracts existing candles_1m buckets via EXCEPT, returning missing intervals per IST day.
const gapDetectionQuery = `
WITH floor AS (
	SELECT MIN(earliest_available_at) AS earliest
	FROM backfill_jobs
	WHERE stock_id = $1
	  AND earliest_available_at IS NOT NULL
	  AND range_from <= $2
	  AND range_to >= $3
),
params AS (
	SELECT
		$1::int AS stock_id,
		GREATEST($2::timestamptz, COALESCE((SELECT earliest FROM floor), $2::timestamptz)) AS range_from,
		$3::timestamptz AS range_to,
		COALESCE((SELECT exchange FROM stocks WHERE id = $1), 'NSE') AS exchange
),
days AS (
	SELECT d::date AS session_date, p.exchange, p.stock_id, p.range_from, p.range_to
	FROM params p
	CROSS JOIN LATERAL generate_series(
		(p.range_from AT TIME ZONE 'Asia/Kolkata')::date,
		(p.range_to   AT TIME ZONE 'Asia/Kolkata')::date,
		interval '1 day'
	) AS d
),
sessions AS (
	SELECT
		d.stock_id,
		d.session_date,
		GREATEST(
			d.range_from,
			((d.session_date + COALESCE(ms.open_time, TIME '09:15:00')) AT TIME ZONE 'Asia/Kolkata')
		) AS win_from,
		LEAST(
			d.range_to,
			((d.session_date + COALESCE(ms.close_time, TIME '15:30:00') - interval '1 minute') AT TIME ZONE 'Asia/Kolkata')
		) AS win_to
	FROM days d
	LEFT JOIN market_sessions ms
		ON ms.exchange = d.exchange AND ms.session_date = d.session_date
	LEFT JOIN exchange_holidays eh
		ON eh.exchange = d.exchange AND eh.holiday = d.session_date
	WHERE ms.session_date IS NOT NULL
	   OR (eh.holiday IS NULL AND EXTRACT(ISODOW FROM d.session_date) < 6)
),
expected_buckets AS (
	SELECT gs AS bucket_time
	FROM sessions s
	CROSS JOIN LATERAL generate_series(
		date_trunc('minute', s.win_from),
		date_trunc('minute', s.win_to),
		interval '1 minute'
	) AS gs
	WHERE s.win_from <= s.win_to
),
missing_buckets AS (
	SELECT bucket_time FROM expected_buckets
	EXCEPT
	SELECT bucket_time FROM candles_1m
	WHERE stock_id = $1 AND bucket_time >= $2 AND bucket_time <= $3
)
SELECT
	(bucket_time AT TIME ZONE 'Asia/Kolkata')::date AS missing_day,
	MIN(bucket_time) AS min_missing,
	MAX(bucket_time) AS max_missing,
	COUNT(*) AS missing_count
FROM missing_buckets
GROUP BY missing_day
ORDER BY missing_day ASC;
`

const dataFloorQuery = `
SELECT MIN(earliest_available_at)
FROM backfill_jobs
WHERE stock_id = $1
  AND earliest_available_at IS NOT NULL
  AND range_from <= $2
  AND range_to >= $3;
`

// DataFloor returns the earliest vendor-available bar for stockID within [from, to],
// derived from prior same-range backfill jobs. Returns nil when no evidence exists.
func (p *SQLPlanner) DataFloor(ctx context.Context, stockID int, from, to time.Time) (*time.Time, error) {
	if p.db == nil {
		return nil, fmt.Errorf("backfill: nil database in SQLPlanner")
	}
	qCtx, cancel := context.WithTimeout(ctx, defaultQueryTimeout)
	defer cancel()
	var floor *time.Time
	if err := p.db.QueryRow(qCtx, dataFloorQuery, stockID, from.UTC(), to.UTC()).Scan(&floor); err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("backfill: data floor query failed for stock %d: %w", stockID, err)
	}
	if floor == nil {
		return nil, nil
	}
	t := floor.UTC()
	return &t, nil
}

// MissingDay represents the missing-bucket summary for a single IST trading day.
type MissingDay struct {
	Day          time.Time
	MinMissing   time.Time
	MaxMissing   time.Time
	MissingCount int64
}

// SQLPlanner implements GapPlanner using PostgreSQL generate_series EXCEPT queries.
type SQLPlanner struct {
	db DB
}

// NewSQLPlanner constructs a SQLPlanner backed by db.
func NewSQLPlanner(db DB) *SQLPlanner {
	return &SQLPlanner{db: db}
}

// Plan detects missing trading-session intervals for stockID and tf within [from, to].
// Returns ErrNotBackfillable immediately for candles.Timeframe1s.
func (p *SQLPlanner) Plan(ctx context.Context, stockID int, tf candles.Timeframe, from, to time.Time) ([]Gap, error) {
	if tf == candles.Timeframe1s {
		return nil, ErrNotBackfillable
	}
	if _, err := tf.TableName(); err != nil {
		return nil, err
	}
	if stockID <= 0 {
		return nil, fmt.Errorf("backfill: stock_id must be positive, got %d", stockID)
	}
	if from.IsZero() || to.IsZero() || from.After(to) {
		return nil, fmt.Errorf("backfill: invalid range [%s, %s]", from.Format(time.RFC3339), to.Format(time.RFC3339))
	}
	if p.db == nil {
		return nil, fmt.Errorf("backfill: nil database in SQLPlanner")
	}

	qCtx := ctx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		qCtx, cancel = context.WithTimeout(ctx, defaultQueryTimeout)
		defer cancel()
	}

	rows, err := p.db.Query(qCtx, gapDetectionQuery, stockID, from.UTC(), to.UTC())
	if err != nil {
		return nil, fmt.Errorf("backfill: gap detection query failed for stock %d: %w", stockID, err)
	}
	defer rows.Close()

	var missingDays []MissingDay
	for rows.Next() {
		var md MissingDay
		if err := rows.Scan(&md.Day, &md.MinMissing, &md.MaxMissing, &md.MissingCount); err != nil {
			return nil, fmt.Errorf("backfill: scanning missing day row: %w", err)
		}
		md.MinMissing = md.MinMissing.UTC()
		md.MaxMissing = md.MaxMissing.UTC()
		missingDays = append(missingDays, md)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("backfill: reading missing day rows: %w", err)
	}

	return CoalesceMonthlyGaps(missingDays), nil
}

// CoalesceMonthlyGaps merges missing trading days within the same IST calendar month
// into a single Gap so sparse/50%-gappy months converge in <= 2 vendor requests per month.
func CoalesceMonthlyGaps(days []MissingDay) []Gap {
	if len(days) == 0 {
		return nil
	}

	var gaps []Gap
	var cur *Gap
	var curYear int
	var curMonth time.Month

	for _, d := range days {
		if d.MissingCount <= 0 {
			continue
		}
		ref := d.MinMissing
		if ref.IsZero() {
			ref = d.Day
		}
		ist := ref.In(candles.LocationIST)
		y, m := ist.Year(), ist.Month()

		if cur == nil || y != curYear || m != curMonth {
			if cur != nil {
				gaps = append(gaps, *cur)
			}
			cur = &Gap{
				From:   d.MinMissing.UTC(),
				To:     d.MaxMissing.UTC(),
				Reason: gapReasonMissingCandles,
			}
			curYear = y
			curMonth = m
			continue
		}

		if d.MinMissing.Before(cur.From) {
			cur.From = d.MinMissing.UTC()
		}
		if d.MaxMissing.After(cur.To) {
			cur.To = d.MaxMissing.UTC()
		}
	}

	if cur != nil {
		gaps = append(gaps, *cur)
	}
	return gaps
}
