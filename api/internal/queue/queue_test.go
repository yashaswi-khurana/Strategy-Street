package queue

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
	pb "github.com/strategy-street/api/internal/queue/pb"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
)

func testRedisClient(t *testing.T) *redis.Client {
	t.Helper()
	rdb := redis.NewClient(&redis.Options{Addr: "localhost:6379", DB: 14})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		t.Skipf("Redis unavailable for integration test: %v", err)
	}
	require.NoError(t, rdb.FlushDB(ctx).Err())
	t.Cleanup(func() {
		_ = rdb.FlushDB(context.Background()).Err()
		_ = rdb.Close()
	})
	return rdb
}

func TestRedisQueueEnqueueCancelDeadLettersAndBackpressure(t *testing.T) {
	rdb := testRedisClient(t)
	reg := prometheus.NewRegistry()
	m := NewMetrics(reg)

	q := NewRedisQueue(rdb, RedisQueueOptions{
		StreamName:   "jobs:test",
		DeadStream:   "jobs:test_dead",
		GroupName:    "g-test",
		MaxStreamLen: 2,
		MaxRetries:   2,
		BaseBackoff:  10 * time.Millisecond,
		Metrics:      m,
	})

	ctx := context.Background()
	require.NoError(t, q.Enqueue(ctx, BacktestJob{JobID: "j1", RunID: "r1", Symbol: "TCS"}))
	require.NoError(t, q.Enqueue(ctx, BacktestJob{JobID: "j2", RunID: "r1", Symbol: "INFY"}))

	// 3rd enqueue hits MaxStreamLen=2 backpressure
	err := q.Enqueue(ctx, BacktestJob{JobID: "j3", RunID: "r1", Symbol: "HDFC"})
	require.ErrorIs(t, err, ErrBackpressure)

	// A consumer group with no pending/undelivered jobs is not blocked by
	// historical entries still sitting in the stream.
	_, err = rdb.XGroupCreate(ctx, "jobs:test", "g-test", "$").Result()
	require.NoError(t, err)
	require.NoError(t, q.Enqueue(ctx, BacktestJob{JobID: "j4", RunID: "r1", Symbol: "SBIN"}))

	// Cancel sets cooperative cancel key
	require.NoError(t, q.Cancel(ctx, "r1"))
	val, err := rdb.Get(ctx, CancelPrefix+"r1").Result()
	require.NoError(t, err)
	require.Equal(t, "1", val)

	// DeadLetters reads jobs:test_dead
	_, err = rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: "jobs:test_dead",
		Values: map[string]any{
			"job_id":   "j-dead",
			"run_id":   "r1",
			"payload":  "{}",
			"error":    "boom",
			"attempts": "3",
		},
	}).Result()
	require.NoError(t, err)
	dls, err := q.DeadLetters(ctx, 10)
	require.NoError(t, err)
	require.Len(t, dls, 1)
	require.Equal(t, "j-dead", dls[0].JobID)
	require.Equal(t, 3, dls[0].Attempts)

	stats, err := q.Stats(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, stats.InFlight)
}

func TestRedisQueueCancelPurgesRunJobs(t *testing.T) {
	rdb := testRedisClient(t)
	q := NewRedisQueue(rdb, RedisQueueOptions{
		StreamName: "jobs:cancel-purge",
		GroupName:  "g-purge",
	})
	ctx := context.Background()

	require.NoError(t, q.Enqueue(ctx, BacktestJob{JobID: "r1:1", RunID: "r1", Symbol: "TCS"}))
	require.NoError(t, q.Enqueue(ctx, BacktestJob{JobID: "r1:2", RunID: "r1", Symbol: "INFY"}))
	require.NoError(t, q.Enqueue(ctx, BacktestJob{JobID: "r2:1", RunID: "r2", Symbol: "SBIN"}))

	require.NoError(t, rdb.HSet(ctx, ResultPrefix+"r1:1", "status", "ok").Err())
	_, _ = rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: ProgressPrefix + "r1",
		Values: map[string]any{"status": "ok"},
	}).Result()

	require.NoError(t, q.Cancel(ctx, "r1"))

	msgs, err := rdb.XRange(ctx, "jobs:cancel-purge", "-", "+").Result()
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	require.Contains(t, msgs[0].Values["payload"], `"run_id":"r2"`)
	require.EqualValues(t, 0, rdb.Exists(ctx, PendingPrefix+"r1").Val())
	require.EqualValues(t, 1, rdb.Exists(ctx, PendingPrefix+"r2").Val())
	require.EqualValues(t, 0, rdb.Exists(ctx, ResultPrefix+"r1:1").Val())
	require.EqualValues(t, 0, rdb.Exists(ctx, ProgressPrefix+"r1").Val())
	require.EqualValues(t, 1, rdb.Exists(ctx, CancelPrefix+"r1").Val())
}

func TestRedisQueueProgressMonotonicFanOut(t *testing.T) {
	rdb := testRedisClient(t)
	q := NewRedisQueue(rdb, RedisQueueOptions{})
	ctx := context.Background()

	ch, cancel, err := q.Progress(ctx, "run-mono")
	require.NoError(t, err)
	defer cancel()

	// Write non-monotonic out-of-order percentages to verify monotonic guard
	stream := ProgressPrefix + "run-mono"
	for _, pct := range []string{"25", "10", "60", "100"} {
		_, err := rdb.XAdd(ctx, &redis.XAddArgs{
			Stream: stream,
			Values: map[string]any{
				"job_id":         "j1",
				"run_id":         "run-mono",
				"stocks_done":    "1",
				"stocks_total":   "1",
				"percent":        pct,
				"current_symbol": "TCS",
				"eta_seconds":    "0",
				"status":         "ok",
			},
		}).Result()
		require.NoError(t, err)
	}

	var got []float64
	for p := range ch {
		got = append(got, p.Percent)
	}
	require.Equal(t, []float64{25, 25, 60, 100}, got)
}

type mockEngineServer struct {
	pb.UnimplementedEngineServiceServer
	receivedStrategyIDs []string
}

func (m *mockEngineServer) Health(ctx context.Context, req *pb.HealthRequest) (*pb.HealthResponse, error) {
	return &pb.HealthResponse{Ok: true, WarmPoolReady: true}, nil
}

func (m *mockEngineServer) RunBacktest(stream pb.EngineService_RunBacktestServer) error {
	for {
		job, err := stream.Recv()
		if err != nil {
			break
		}
		m.receivedStrategyIDs = append(m.receivedStrategyIDs, job.StrategyId)
		if err := stream.Send(&pb.BacktestEvent{
			Payload: &pb.BacktestEvent_Progress{
				Progress: &pb.Progress{JobId: job.JobId, RunId: job.RunId, Percent: 100, Status: "ok"},
			},
		}); err != nil {
			return err
		}
		if err := stream.Send(&pb.BacktestEvent{
			Payload: &pb.BacktestEvent_Result{
				Result: &pb.JobResult{JobId: job.JobId, RunId: job.RunId, Status: "ok"},
			},
		}); err != nil {
			return err
		}
	}
	return nil
}

func TestGRPCClientHealthAndRunBacktest(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := grpc.NewServer()
	mockSrv := &mockEngineServer{}
	pb.RegisterEngineServiceServer(srv, mockSrv)
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()

	client, err := DialGRPC(lis.Addr().String())
	require.NoError(t, err)
	defer func() { _ = client.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	h, err := client.Health(ctx)
	require.NoError(t, err)
	require.True(t, h.Ok)
	require.True(t, h.WarmPoolReady)

	var progs []Progress
	res, err := client.RunBacktest(ctx, []BacktestJob{
		{JobID: "gj1", RunID: "gr1", StrategyID: "strat-123", Symbol: "TCS"},
		{JobID: "gj2", RunID: "gr1", StrategyID: "", Symbol: "INFY"},
	}, func(p Progress) {
		progs = append(progs, p)
	})
	require.NoError(t, err)
	require.Len(t, progs, 2)
	require.Len(t, res, 2)
	require.Equal(t, "ok", res[0].Status)
	require.Equal(t, []string{"strat-123", ""}, mockSrv.receivedStrategyIDs)
}
