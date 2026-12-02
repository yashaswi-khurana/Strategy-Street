package httpx_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/backtest"
	"github.com/strategy-street/api/internal/httpx"
	"github.com/strategy-street/api/internal/store/backtests"
)

type fakeBacktestService struct {
	startResp *backtest.StartRunResponse
	startErr  error
	startReq  backtest.StartRunRequest
	getResp   *backtest.RunStatusResponse
	getErr    error
	listResp  []*backtests.Run
	listErr   error
	cancelRun *backtests.Run
	cancelErr error
	deleteErr error
}

func (f *fakeBacktestService) StartRun(_ context.Context, req backtest.StartRunRequest) (*backtest.StartRunResponse, error) {
	f.startReq = req
	return f.startResp, f.startErr
}
func (f *fakeBacktestService) GetRun(_ context.Context, _ string) (*backtest.RunStatusResponse, error) {
	return f.getResp, f.getErr
}
func (f *fakeBacktestService) ListRuns(_ context.Context, _ backtests.ListFilter) ([]*backtests.Run, error) {
	return f.listResp, f.listErr
}
func (f *fakeBacktestService) CancelRun(_ context.Context, _ string) (*backtests.Run, error) {
	return f.cancelRun, f.cancelErr
}
func (f *fakeBacktestService) DeleteRun(_ context.Context, _ string) error {
	return f.deleteErr
}

func TestBacktestHandlers_Contracts(t *testing.T) {
	runID := uuid.NewString()
	verID := uuid.NewString()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	svc := &fakeBacktestService{
		startResp: &backtest.StartRunResponse{
			RunID:     runID,
			TotalJobs: 50,
			Status:    backtests.StatusQueued,
		},
		getResp: &backtest.RunStatusResponse{
			Run: &backtests.Run{
				ID:                runID,
				StrategyVersionID: verID,
				Status:            backtests.StatusRunning,
				TotalStocks:       50,
				CompletedStocks:   25,
			},
			Done:    25,
			Percent: 50.0,
		},
		listResp: []*backtests.Run{{ID: runID, StrategyVersionID: verID, Status: backtests.StatusRunning}},
		cancelRun: &backtests.Run{
			ID:              runID,
			Status:          backtests.StatusRunning,
			CancelRequested: true,
		},
	}

	router := httpx.NewRouter(logger, nil, httpx.WithBacktests(svc))

	// 1. POST /api/v1/backtests/run -> 202
	body, _ := json.Marshal(map[string]any{
		"strategy_version_id": verID,
		"timeframe":           "5m",
		"from":                time.Now().Add(-24 * time.Hour).UTC(),
		"to":                  time.Now().UTC(),
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/backtests/run", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusAccepted, rec.Code)

	// 2. POST /api/v1/backtests/run with insufficient coverage -> 422
	svc.startErr = &backtest.InsufficientCoverageError{
		WarmupRequired: true,
		Symbols:        []backtest.UnderCoveredSymbol{{Symbol: "INFY", StockID: 2, WarmupRequired: true}},
		Threshold:      0.8,
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/backtests/run", bytes.NewReader(body))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	require.Contains(t, rec.Body.String(), "INFY")
	require.Contains(t, rec.Body.String(), "warmup_required")

	// 3. GET /api/v1/backtests/{run_id} -> 200
	req = httptest.NewRequest(http.MethodGet, "/api/v1/backtests/"+runID, nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"percent":50`)

	// 4. POST /api/v1/backtests/{run_id}/cancel -> 200
	req = httptest.NewRequest(http.MethodPost, "/api/v1/backtests/"+runID+"/cancel", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"cancel_requested":true`)

	// 5. GET /api/v1/backtests -> 200
	req = httptest.NewRequest(http.MethodGet, "/api/v1/backtests?strategy_version_id="+verID+"&limit=10", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), runID)

	// 6. DELETE /api/v1/backtests/{run_id} -> 204
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/backtests/"+runID, nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNoContent, rec.Code)

	// 7. DELETE /api/v1/backtests/{run_id} not found -> 404
	svc.deleteErr = backtests.ErrNotFound
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/backtests/"+runID, nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestBacktestStartRunDataSourceAndAdvisoryContract(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	svc := &fakeBacktestService{
		startResp: &backtest.StartRunResponse{
			RunID:      uuid.NewString(),
			TotalJobs:  2,
			Status:     backtests.StatusQueued,
			DataSource: backtest.DataSourceAuto,
			UnderCovered: []backtest.UnderCoveredSymbol{
				{Symbol: "INFY", StockID: 2, WarmupRequired: true},
			},
		},
	}
	router := httpx.NewRouter(logger, nil, httpx.WithBacktests(svc))

	body := []byte(`{"strategy_version_id":"` + uuid.NewString() + `","timeframe":"5m","from":"2024-01-01T00:00:00Z","to":"2024-02-01T00:00:00Z","data_source":"auto"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/backtests/run", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusAccepted, rec.Code)
	require.Equal(t, backtest.DataSourceAuto, svc.startReq.DataSource)
	require.Contains(t, rec.Body.String(), `"data_source":"auto"`)
	require.Contains(t, rec.Body.String(), `"under_covered"`)
	require.Contains(t, rec.Body.String(), `"INFY"`)

	body = []byte(`{"strategy_version_id":"` + uuid.NewString() + `","timeframe":"5m","from":"2024-01-01T00:00:00Z","to":"2024-02-01T00:00:00Z","data_source":"strict"}`)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/backtests/run", bytes.NewReader(body))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusAccepted, rec.Code)
	require.Equal(t, backtest.DataSourceStrict, svc.startReq.DataSource)
}
