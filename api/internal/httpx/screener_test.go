package httpx_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/httpx"
)

func createScreenerStrategy(t *testing.T, router http.Handler) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/strategies",
		bytes.NewBufferString(`{"name":"Screener Strategy","python_code":"from sdk.base_strategy import BaseStrategy\n"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code)
	var created struct {
		VersionID string `json:"version_id"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	require.NotEmpty(t, created.VersionID)
	return created.VersionID
}

func TestScreenerProxiesSymbolsAndTimeframe(t *testing.T) {
	var received url.Values
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/screener", r.URL.Path)
		received = r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version_id":"v1","timeframe":"15m","results":[{"symbol":"TCS","signal":1,"state":"BUY","price":3500.5}],"errors":[]}`))
	}))
	defer engine.Close()

	store := newMemStrategyStore()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := httpx.NewRouter(
		logger,
		nil,
		httpx.WithStrategies(store, fakeValidator{}),
		httpx.WithStrategyIndicators(engine.URL),
	)
	vid := createScreenerStrategy(t, router)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/strategy-versions/"+vid+"/screen?symbols=tcs,%20infy,tcs&tf=15m", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"state":"BUY"`)
	require.Equal(t, vid, received.Get("version_id"))
	require.Equal(t, "TCS,INFY", received.Get("symbols"))
	require.Equal(t, "15m", received.Get("tf"))
}

func TestScreenerValidatesInputs(t *testing.T) {
	store := newMemStrategyStore()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := httpx.NewRouter(
		logger,
		nil,
		httpx.WithStrategies(store, fakeValidator{}),
		httpx.WithStrategyIndicators("http://127.0.0.1:1"),
	)
	vid := createScreenerStrategy(t, router)

	missingSymbols := httptest.NewRequest(http.MethodGet,
		"/api/v1/strategy-versions/"+vid+"/screen?tf=5m", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, missingSymbols)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "invalid_symbols")

	unknownVersion := httptest.NewRequest(http.MethodGet,
		"/api/v1/strategy-versions/does-not-exist/screen?symbols=TCS", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, unknownVersion)
	require.Equal(t, http.StatusNotFound, rec.Code)
	require.Contains(t, rec.Body.String(), "version_not_found")
}

func TestScreenerUnavailableWhenEngineDown(t *testing.T) {
	store := newMemStrategyStore()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := httpx.NewRouter(
		logger,
		nil,
		httpx.WithStrategies(store, fakeValidator{}),
		httpx.WithStrategyIndicators("http://127.0.0.1:1"),
	)
	vid := createScreenerStrategy(t, router)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/strategy-versions/"+vid+"/screen?symbols=TCS&tf=5m", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.Contains(t, rec.Body.String(), "screener_unavailable")
}

func TestScreenerPropagatesEngineDataPreparing(t *testing.T) {
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":"market data is still being prepared"}`))
	}))
	defer engine.Close()

	store := newMemStrategyStore()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := httpx.NewRouter(
		logger,
		nil,
		httpx.WithStrategies(store, fakeValidator{}),
		httpx.WithStrategyIndicators(engine.URL),
	)
	vid := createScreenerStrategy(t, router)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/strategy-versions/"+vid+"/screen?symbols=TCS&tf=5m", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Contains(t, rec.Body.String(), "market data is still being prepared")
}
