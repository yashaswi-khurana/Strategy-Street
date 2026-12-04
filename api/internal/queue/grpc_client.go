package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	pb "github.com/strategy-street/api/internal/queue/pb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// GRPCClient wraps the generated EngineService gRPC client.
type GRPCClient struct {
	conn   *grpc.ClientConn
	client pb.EngineServiceClient
}

// DialGRPC connects to a Python EngineService gRPC server at target.
func DialGRPC(target string) (*GRPCClient, error) {
	conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("dial grpc %s: %w", target, err)
	}
	return &GRPCClient{
		conn:   conn,
		client: pb.NewEngineServiceClient(conn),
	}, nil
}

// Close closes the underlying gRPC connection.
func (c *GRPCClient) Close() error {
	return c.conn.Close()
}

// Health queries EngineService.Health.
func (c *GRPCClient) Health(ctx context.Context) (*pb.HealthResponse, error) {
	return c.client.Health(ctx, &pb.HealthRequest{})
}

// RunBacktest streams jobs to EngineService and invokes onProgress / returns results.
func (c *GRPCClient) RunBacktest(
	ctx context.Context,
	jobs []BacktestJob,
	onProgress func(Progress),
) ([]JobResult, error) {
	stream, err := c.client.RunBacktest(ctx)
	if err != nil {
		return nil, err
	}

	for _, job := range jobs {
		paramsBytes, err := json.Marshal(job.Params)
		if err != nil {
			return nil, fmt.Errorf("marshal params: %w", err)
		}
		err = stream.Send(&pb.BacktestJob{
			JobId:             job.JobID,
			RunId:             job.RunID,
			StrategyVersionId: job.StrategyVersionID,
			StrategyId:        job.StrategyID,
			SourceRef:         job.SourceRef,
			StockId:           job.StockID,
			Symbol:            job.Symbol,
			Timeframe:         job.Timeframe,
			From:              job.From,
			To:                job.To,
			ParamsJson:        string(paramsBytes),
			CostConfigVersion: job.CostConfigVersion,
			Limits: &pb.JobLimits{
				TimeoutSeconds: job.Limits.TimeoutSeconds,
				MemoryMb:       job.Limits.MemoryMB,
				MaxBars:        job.Limits.MaxBars,
			},
		})
		if err != nil {
			return nil, fmt.Errorf("send job %s: %w", job.JobID, err)
		}
	}
	if err := stream.CloseSend(); err != nil {
		return nil, fmt.Errorf("close send: %w", err)
	}

	var results []JobResult
	for {
		ev, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return results, err
		}
		switch p := ev.Payload.(type) {
		case *pb.BacktestEvent_Progress:
			if onProgress != nil && p.Progress != nil {
				onProgress(Progress{
					JobID:         p.Progress.JobId,
					RunID:         p.Progress.RunId,
					StocksDone:    p.Progress.StocksDone,
					StocksTotal:   p.Progress.StocksTotal,
					Percent:       p.Progress.Percent,
					CurrentSymbol: p.Progress.CurrentSymbol,
					EtaSeconds:    p.Progress.EtaSeconds,
					Status:        p.Progress.Status,
				})
			}
		case *pb.BacktestEvent_Result:
			if p.Result != nil {
				jr := JobResult{
					JobID:     p.Result.JobId,
					RunID:     p.Result.RunId,
					Status:    p.Result.Status,
					TradesURI: p.Result.TradesUri,
					Error:     p.Result.Error,
				}
				if p.Result.MetricsJson != "" && p.Result.MetricsJson != "null" {
					_ = json.Unmarshal([]byte(p.Result.MetricsJson), &jr.Metrics)
				}
				if p.Result.Usage != nil {
					jr.Usage = ResourceUsage{
						CPUMS:      p.Result.Usage.CpuMs,
						PeakRSSMB:  p.Result.Usage.PeakRssMb,
						DurationMS: p.Result.Usage.DurationMs,
					}
				}
				results = append(results, jr)
			}
		}
	}
	return results, nil
}
