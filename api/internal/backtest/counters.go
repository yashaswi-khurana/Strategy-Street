package backtest

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	counterKeyPrefix = "run:"
	counterTTL       = 24 * time.Hour
)

// RedisCounterStore implements CounterStore using Redis hashes (HINCRBY run:<id>).
type RedisCounterStore struct {
	rdb *redis.Client
}

// NewRedisCounterStore constructs a RedisCounterStore backed by rdb.
func NewRedisCounterStore(rdb *redis.Client) *RedisCounterStore {
	return &RedisCounterStore{rdb: rdb}
}

func counterKey(runID string) string {
	return counterKeyPrefix + runID
}

// InitRun initializes the Redis counter hash for a run.
func (s *RedisCounterStore) InitRun(ctx context.Context, runID string, total int) error {
	if s.rdb == nil {
		return nil
	}
	key := counterKey(runID)
	pipe := s.rdb.TxPipeline()
	pipe.HSet(ctx, key, map[string]any{
		"completed": 0,
		"failed":    0,
		"total":     total,
	})
	pipe.Expire(ctx, key, counterTTL)
	_, err := pipe.Exec(ctx)
	return err
}

// IncrCompleted atomically increments completed and returns the updated (completed, failed) counts.
func (s *RedisCounterStore) IncrCompleted(ctx context.Context, runID string) (int, int, error) {
	if s.rdb == nil {
		return 0, 0, nil
	}
	key := counterKey(runID)
	pipe := s.rdb.TxPipeline()
	compCmd := pipe.HIncrBy(ctx, key, "completed", 1)
	failCmd := pipe.HGet(ctx, key, "failed")
	if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
		return 0, 0, fmt.Errorf("hincrby completed: %w", err)
	}
	failed, _ := strconv.Atoi(failCmd.Val())
	return int(compCmd.Val()), failed, nil
}

// IncrFailed atomically increments failed and returns the updated (completed, failed) counts.
func (s *RedisCounterStore) IncrFailed(ctx context.Context, runID string) (int, int, error) {
	if s.rdb == nil {
		return 0, 0, nil
	}
	key := counterKey(runID)
	pipe := s.rdb.TxPipeline()
	failCmd := pipe.HIncrBy(ctx, key, "failed", 1)
	compCmd := pipe.HGet(ctx, key, "completed")
	if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
		return 0, 0, fmt.Errorf("hincrby failed: %w", err)
	}
	completed, _ := strconv.Atoi(compCmd.Val())
	return completed, int(failCmd.Val()), nil
}

// GetCounters reads the hot-path counters from Redis.
func (s *RedisCounterStore) GetCounters(ctx context.Context, runID string) (int, int, bool, error) {
	if s.rdb == nil {
		return 0, 0, false, nil
	}
	vals, err := s.rdb.HGetAll(ctx, counterKey(runID)).Result()
	if err != nil {
		return 0, 0, false, fmt.Errorf("hgetall counters: %w", err)
	}
	if len(vals) == 0 {
		return 0, 0, false, nil
	}
	completed, _ := strconv.Atoi(vals["completed"])
	failed, _ := strconv.Atoi(vals["failed"])
	return completed, failed, true, nil
}
