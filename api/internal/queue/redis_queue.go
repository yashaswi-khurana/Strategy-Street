package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	StreamJobs     = "jobs:backtest"
	StreamDead     = "jobs:dead"
	GroupWorkers   = "engine-workers"
	ProgressPrefix = "jobs:progress:"
	ResultPrefix   = "jobs:result:"
	PendingPrefix  = "jobs:pending:"
	CancelPrefix   = "cancel:"

	defaultMaxStreamLen = 10_000
	defaultRetryCount   = 3
	defaultBaseBackoff  = 50 * time.Millisecond
)

var ErrBackpressure = errors.New("queue stream backpressure limit reached")

// RedisQueueOptions configures RedisQueue behavior.
type RedisQueueOptions struct {
	StreamName   string
	DeadStream   string
	GroupName    string
	MaxStreamLen int64
	MaxRetries   int
	BaseBackoff  time.Duration
	Metrics      *Metrics
}

// RedisQueue implements Queue over Redis 7 Streams.
type RedisQueue struct {
	rdb          *redis.Client
	streamName   string
	deadStream   string
	groupName    string
	maxStreamLen int64
	maxRetries   int
	baseBackoff  time.Duration
	metrics      *Metrics
}

// NewRedisQueue constructs a RedisQueue backed by rdb.
func NewRedisQueue(rdb *redis.Client, opts RedisQueueOptions) *RedisQueue {
	stream := opts.StreamName
	if stream == "" {
		stream = StreamJobs
	}
	dead := opts.DeadStream
	if dead == "" {
		dead = StreamDead
	}
	group := opts.GroupName
	if group == "" {
		group = GroupWorkers
	}
	maxLen := opts.MaxStreamLen
	if maxLen <= 0 {
		maxLen = defaultMaxStreamLen
	}
	retries := opts.MaxRetries
	if retries <= 0 {
		retries = defaultRetryCount
	}
	backoff := opts.BaseBackoff
	if backoff <= 0 {
		backoff = defaultBaseBackoff
	}
	return &RedisQueue{
		rdb:          rdb,
		streamName:   stream,
		deadStream:   dead,
		groupName:    group,
		maxStreamLen: maxLen,
		maxRetries:   retries,
		baseBackoff:  backoff,
		metrics:      opts.Metrics,
	}
}

// Enqueue dispatches a BacktestJob to Redis Streams with backpressure and exponential backoff.
func (q *RedisQueue) Enqueue(ctx context.Context, job BacktestJob) error {
	if job.JobID == "" || job.RunID == "" {
		return errors.New("job_id and run_id are required")
	}
	payload, err := json.Marshal(job)
	if err != nil {
		return fmt.Errorf("marshal job: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt < q.maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		active, err := q.activeDepth(ctx)
		if err == nil && active >= q.maxStreamLen {
			lastErr = ErrBackpressure
		} else if err != nil {
			lastErr = err
		} else {
			pipe := q.rdb.TxPipeline()
			pipe.SAdd(ctx, PendingPrefix+job.RunID, job.JobID)
			pipe.XAdd(ctx, &redis.XAddArgs{
				Stream: q.streamName,
				Values: map[string]any{"payload": string(payload)},
			})
			if _, err := pipe.Exec(ctx); err != nil {
				lastErr = err
			} else {
				if q.metrics != nil {
					q.metrics.QueueDepth.Set(float64(active + 1))
				}
				return nil
			}
		}

		if attempt+1 < q.maxRetries {
			delay := q.baseBackoff << attempt
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		}
	}

	if q.metrics != nil {
		q.metrics.Failures.Inc()
	}
	return fmt.Errorf("enqueue failed after %d attempts: %w", q.maxRetries, lastErr)
}

// activeDepth counts unacknowledged and undelivered jobs, ignoring historical
// stream entries that workers have already acknowledged.
func (q *RedisQueue) activeDepth(ctx context.Context) (int64, error) {
	groups, err := q.rdb.XInfoGroups(ctx, q.streamName).Result()
	if err != nil {
		return q.rdb.XLen(ctx, q.streamName).Result()
	}
	for _, group := range groups {
		if group.Name != q.groupName {
			continue
		}
		if group.Lag < 0 {
			return q.rdb.XLen(ctx, q.streamName).Result()
		}
		return group.Pending + group.Lag, nil
	}
	return q.rdb.XLen(ctx, q.streamName).Result()
}

// Progress subscribes to monotonic progress events for runID.
func (q *RedisQueue) Progress(
	ctx context.Context,
	runID string,
) (<-chan Progress, func(), error) {
	if runID == "" {
		return nil, nil, errors.New("run_id is required")
	}
	subCtx, cancel := context.WithCancel(ctx)
	ch := make(chan Progress, 64)
	stream := ProgressPrefix + runID

	go func() {
		defer close(ch)
		lastID := "0-0"
		var maxPct float64
		var maxDone int32

		for {
			if subCtx.Err() != nil {
				return
			}
			res, err := q.rdb.XRead(subCtx, &redis.XReadArgs{
				Streams: []string{stream, lastID},
				Count:   32,
				Block:   200 * time.Millisecond,
			}).Result()
			if err != nil {
				if errors.Is(err, redis.Nil) || errors.Is(err, context.Canceled) {
					continue
				}
				return
			}
			for _, s := range res {
				for _, msg := range s.Messages {
					lastID = msg.ID
					p := parseProgress(msg.Values)
					if p.StocksDone < maxDone {
						p.StocksDone = maxDone
					} else {
						maxDone = p.StocksDone
					}
					if p.Percent < maxPct {
						p.Percent = maxPct
					} else {
						maxPct = p.Percent
					}

					select {
					case ch <- p:
					case <-subCtx.Done():
						return
					}

					if p.Percent >= 100.0 || p.Status == "failed" || p.Status == "cancelled" {
						return
					}
				}
			}
		}
	}()

	return ch, cancel, nil
}

// Cancel signals any in-flight job for runID and removes its queued jobs,
// pending set, progress stream, and cached results from Redis.
func (q *RedisQueue) Cancel(ctx context.Context, runID string) error {
	if runID == "" {
		return errors.New("run_id is required")
	}
	if err := q.rdb.Set(ctx, CancelPrefix+runID, "1", time.Hour).Err(); err != nil {
		return fmt.Errorf("set cancel key: %w", err)
	}
	q.purgeRun(ctx, runID)
	return nil
}

// purgeRun best-effort deletes every queued stream entry and ephemeral Redis
// key belonging to runID. Already-persisted stock results are left untouched.
func (q *RedisQueue) purgeRun(ctx context.Context, runID string) {
	const batch = 500
	start := "-"
	for {
		msgs, err := q.rdb.XRangeN(ctx, q.streamName, start, "+", batch).Result()
		if err != nil || len(msgs) == 0 {
			break
		}
		ids := make([]string, 0)
		for _, msg := range msgs {
			raw, _ := msg.Values["payload"].(string)
			var meta struct {
				RunID string `json:"run_id"`
			}
			if json.Unmarshal([]byte(raw), &meta) == nil && meta.RunID == runID {
				ids = append(ids, msg.ID)
			}
		}
		if len(ids) > 0 {
			_ = q.rdb.XDel(ctx, q.streamName, ids...).Err()
		}
		if len(msgs) < batch {
			break
		}
		start = "(" + msgs[len(msgs)-1].ID
	}

	pending := PendingPrefix + runID
	keys := []string{pending, ProgressPrefix + runID, "jobs:run_meta:" + runID}
	if jobIDs, err := q.rdb.SMembers(ctx, pending).Result(); err == nil {
		for _, jid := range jobIDs {
			keys = append(keys, ResultPrefix+jid)
		}
	}
	_ = q.rdb.Del(ctx, keys...).Err()
}

// GetResult fetches a cached JobResult by jobID. Returns nil if not found.
func (q *RedisQueue) GetResult(ctx context.Context, jobID string) (*JobResult, error) {
	vals, err := q.rdb.HGetAll(ctx, ResultPrefix+jobID).Result()
	if err != nil {
		return nil, err
	}
	if len(vals) == 0 {
		return nil, nil
	}
	out := &JobResult{
		JobID:     vals["job_id"],
		RunID:     vals["run_id"],
		Status:    vals["status"],
		TradesURI: vals["trades_uri"],
		Error:     vals["error"],
	}
	if mj := vals["metrics_json"]; mj != "" && mj != "null" {
		_ = json.Unmarshal([]byte(mj), &out.Metrics)
	}
	if uj := vals["usage_json"]; uj != "" {
		_ = json.Unmarshal([]byte(uj), &out.Usage)
	}
	return out, nil
}

// DeadLetters returns up to count entries from the dead-letter stream.
func (q *RedisQueue) DeadLetters(ctx context.Context, count int64) ([]DeadLetter, error) {
	if count <= 0 {
		count = 100
	}
	msgs, err := q.rdb.XRangeN(ctx, q.deadStream, "-", "+", count).Result()
	if err != nil {
		return nil, err
	}
	out := make([]DeadLetter, 0, len(msgs))
	for _, m := range msgs {
		attempts, _ := strconv.Atoi(fmt.Sprint(m.Values["attempts"]))
		out = append(out, DeadLetter{
			StreamID: m.ID,
			JobID:    fmt.Sprint(m.Values["job_id"]),
			RunID:    fmt.Sprint(m.Values["run_id"]),
			Payload:  fmt.Sprint(m.Values["payload"]),
			Error:    fmt.Sprint(m.Values["error"]),
			Attempts: attempts,
		})
	}
	return out, nil
}

// Stats returns live queue depth and pending (in-flight) count.
func (q *RedisQueue) Stats(ctx context.Context) (WorkerStats, error) {
	xlen, err := q.rdb.XLen(ctx, q.streamName).Result()
	if err != nil {
		return WorkerStats{}, err
	}
	pend, err := q.rdb.XPending(ctx, q.streamName, q.groupName).Result()
	var inFlight int
	if err == nil && pend != nil {
		inFlight = int(pend.Count)
	}
	if q.metrics != nil {
		q.metrics.QueueDepth.Set(float64(xlen))
		q.metrics.InFlight.Set(float64(inFlight))
	}
	return WorkerStats{
		InFlight: inFlight,
	}, nil
}

func parseProgress(vals map[string]any) Progress {
	done, _ := strconv.Atoi(fmt.Sprint(vals["stocks_done"]))
	total, _ := strconv.Atoi(fmt.Sprint(vals["stocks_total"]))
	pct, _ := strconv.ParseFloat(fmt.Sprint(vals["percent"]), 64)
	eta, _ := strconv.ParseFloat(fmt.Sprint(vals["eta_seconds"]), 64)
	return Progress{
		JobID:         fmt.Sprint(vals["job_id"]),
		RunID:         fmt.Sprint(vals["run_id"]),
		StocksDone:    int32(done),
		StocksTotal:   int32(total),
		Percent:       pct,
		CurrentSymbol: fmt.Sprint(vals["current_symbol"]),
		EtaSeconds:    eta,
		Status:        fmt.Sprint(vals["status"]),
	}
}
