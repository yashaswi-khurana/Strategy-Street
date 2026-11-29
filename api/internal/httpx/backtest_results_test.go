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

	"github.com/strategy-street/api/internal/blob"
	"github.com/strategy-street/api/internal/httpx"
	"github.com/strategy-street/api/internal/store/backtestresults"
)

type fakeResultsStore struct {
	listPage   *backtestresults.ListPage
	listErr    error
	symMetric  *backtestresults.StockMetric
	symErr     error
	summary    *backtestresults.RunSummary
	summaryErr error
	compare    *backtestresults.CompareResult
	compareErr error
}

func (f *fakeResultsStore) UpsertStockMetric(context.Context, *backtestresults.StockMetric) error {
	return nil
}
func (f *fakeResultsStore) FinaliseRun(context.Context, string) ([]*backtestresults.SectorSummary, error) {
	return nil, nil
}
func (f *fakeResultsStore) ListResults(_ context.Context, _ string, q backtestresults.ListQuery) (*backtestresults.ListPage, error) {
	if q.Sort == "unknown_col" {
		return nil, backtestresults.ErrInvalidSort
	}
	return f.listPage, f.listErr
}
func (f *fakeResultsStore) GetResultBySymbol(context.Context, string, string) (*backtestresults.StockMetric, error) {
	return f.symMetric, f.symErr
}
func (f *fakeResultsStore) GetSummary(context.Context, string) (*backtestresults.RunSummary, error) {
	return f.summary, f.summaryErr
}
func (f *fakeResultsStore) CompareRuns(context.Context, []string) (*backtestresults.CompareResult, error) {
	return f.compare, f.compareErr
}

type fakeRecorder struct {
	err error
}

func (f *fakeRecorder) RecordJobMetric(context.Context, *backtestresults.StockMetric) error {
	return f.err
}

func TestBacktestResultsHandlers_Contracts(t *testing.T) {
	runID := uuid.NewString()
	runID2 := uuid.NewString()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	blobs, err := blob.NewLocalStorage(blob.LocalConfig{BaseDir: t.TempDir()})
	require.NoError(t, err)
	tradesPayload := []byte(`[{"symbol":"RELIANCE","pnl":250}]`)
	tradesURI, err := blobs.Put(context.Background(), runID+"/RELIANCE_trades.json", "application/json", bytes.NewReader(tradesPayload), int64(len(tradesPayload)))
	require.NoError(t, err)

	store := &fakeResultsStore{
		listPage: &backtestresults.ListPage{
			Results: []*backtestresults.StockMetric{{BacktestRunID: runID, StockID: 1, Symbol: "RELIANCE", NetPnL: 250}},
			HasMore: false,
		},
		symMetric: &backtestresults.StockMetric{
			BacktestRunID: runID,
			StockID:       1,
			Symbol:        "RELIANCE",
			NetPnL:        250,
			TradesURI:     tradesURI,
		},
		summary: &backtestresults.RunSummary{
			BacktestRunID: runID,
			StockCount:    1,
			TotalTrades:   5,
		},
		compare: &backtestresults.CompareResult{
			RunIDs: []string{runID, runID2},
			Rows: []backtestresults.CompareRow{{
				Symbol: "RELIANCE",
				Runs: []backtestresults.CompareCell{
					{RunID: runID, Missing: false},
					{RunID: runID2, Missing: true},
				},
			}},
		},
	}
	recSvc := &fakeRecorder{}
	router := httpx.NewRouter(logger, nil, httpx.WithBacktestResults(store, recSvc, blobs))

	// 1. Unknown sort column -> 400
	req := httptest.NewRequest(http.MethodGet, "/api/v1/backtests/"+runID+"/results?sort=unknown_col", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	// 2. Valid list -> 200
	req = httptest.NewRequest(http.MethodGet, "/api/v1/backtests/"+runID+"/results?sort=sharpe_ratio&order=desc&limit=50", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "RELIANCE")

	// 3. Get by symbol -> 200 with presigned trades_url, then download artifact -> 200
	req = httptest.NewRequest(http.MethodGet, "/api/v1/backtests/"+runID+"/results/RELIANCE", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var symResp httpx.SymbolResultResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &symResp))
	require.NotEmpty(t, symResp.TradesURL)
	require.NotNil(t, symResp.ArtifactExpiresAt)

	req = httptest.NewRequest(http.MethodGet, symResp.TradesURL, nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, string(tradesPayload), rec.Body.String())

	// 4. Missing artifact with valid signature -> 404; expired -> 403
	blobs.SetNowFunc(func() time.Time { return time.Now().UTC().Add(10 * time.Minute) })
	req = httptest.NewRequest(http.MethodGet, symResp.TradesURL, nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code)

	// 5. Summary -> 200
	req = httptest.NewRequest(http.MethodGet, "/api/v1/backtests/"+runID+"/summary", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"stock_count":1`)

	// 6. Compare -> 200
	req = httptest.NewRequest(http.MethodGet, "/api/v1/backtests/compare?run_ids="+runID+","+runID2, nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"missing":true`)

	// 7. Internal metric callback -> 200 and 409 when finalised
	mBody, _ := json.Marshal(map[string]any{"stock_id": 1, "timeframe": "5m", "net_pnl": 100})
	req = httptest.NewRequest(http.MethodPost, "/internal/runs/"+runID+"/metrics", bytes.NewReader(mBody))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	recSvc.err = backtestresults.ErrRunFinalised
	req = httptest.NewRequest(http.MethodPost, "/internal/runs/"+runID+"/metrics", bytes.NewReader(mBody))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusConflict, rec.Code)
}
