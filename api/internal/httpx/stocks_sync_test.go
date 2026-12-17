package httpx_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/httpx"
)

type fakeStockSyncer struct {
	result httpx.StockSyncResult
	err    error
	calls  int
}

func (f *fakeStockSyncer) Sync(_ context.Context) (httpx.StockSyncResult, error) {
	f.calls++
	return f.result, f.err
}

func TestStocksSyncHandlerRunsSyncAndReturnsCounts(t *testing.T) {
	syncer := &fakeStockSyncer{result: httpx.StockSyncResult{Fetched: 2814, Inserted: 2797, Updated: 17}}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := httpx.NewRouter(logger, nil, httpx.WithStockSync(syncer))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/stocks/sync", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 1, syncer.calls)
	require.JSONEq(t, `{"fetched":2814,"inserted":2797,"updated":17}`, rec.Body.String())
}

func TestStocksSyncHandlerSurfacesSyncErrors(t *testing.T) {
	syncer := &fakeStockSyncer{err: errors.New("upstream down")}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := httpx.NewRouter(logger, nil, httpx.WithStockSync(syncer))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/stocks/sync", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.Contains(t, rec.Body.String(), "stock_sync_failed")
}

func TestStocksSyncHandlerUnavailableWithoutService(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := httpx.NewRouter(logger, nil)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/stocks/sync", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Contains(t, rec.Body.String(), "stock_sync_unavailable")
}
