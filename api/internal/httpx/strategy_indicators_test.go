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

func TestStrategyIndicatorsProxy(t *testing.T) {
	var received url.Values
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/indicators", r.URL.Path)
		received = r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"overlays":[{"id":"ema_fast","name":"ema_fast","color":"#38bdf8","data":[{"time":1704095100,"value":101.5}]}],"subcharts":[]}`))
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

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var rdr io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rdr = bytes.NewReader(raw)
		}
		req := httptest.NewRequest(method, path, rdr)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	createRec := doReq(http.MethodPost, "/api/v1/strategies", map[string]any{
		"name":        "Chart Overlay Strategy",
		"python_code": "from sdk.base_strategy import BaseStrategy\n",
	})
	require.Equal(t, http.StatusCreated, createRec.Code)
	var created struct {
		VersionID string `json:"version_id"`
	}
	require.NoError(t, json.Unmarshal(createRec.Body.Bytes(), &created))
	require.NotEmpty(t, created.VersionID)

	rec := doReq(http.MethodGet,
		"/api/v1/strategy-versions/"+created.VersionID+"/indicators?symbol=tcs&tf=5m&from=2024-01-01T00:00:00Z&to=2024-01-02T00:00:00Z",
		nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "ema_fast")
	require.Equal(t, created.VersionID, received.Get("version_id"))
	require.Equal(t, "tcs", received.Get("symbol"))
	require.Equal(t, "5m", received.Get("tf"))
	require.Equal(t, "2024-01-01T00:00:00Z", received.Get("from"))
	require.Equal(t, "2024-01-02T00:00:00Z", received.Get("to"))

	traceRec := doReq(http.MethodGet,
		"/api/v1/strategy-versions/"+created.VersionID+"/indicators?symbol=tcs&tf=5m&trace=1", nil)
	require.Equal(t, http.StatusOK, traceRec.Code)
	require.Equal(t, "1", received.Get("trace"))

	missingSymbol := doReq(http.MethodGet,
		"/api/v1/strategy-versions/"+created.VersionID+"/indicators?tf=5m", nil)
	require.Equal(t, http.StatusBadRequest, missingSymbol.Code)

	unknownVersion := doReq(http.MethodGet,
		"/api/v1/strategy-versions/does-not-exist/indicators?symbol=TCS", nil)
	require.Equal(t, http.StatusNotFound, unknownVersion.Code)
}

func TestStrategyIndicatorsUnavailableWhenEngineDown(t *testing.T) {
	store := newMemStrategyStore()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := httpx.NewRouter(
		logger,
		nil,
		httpx.WithStrategies(store, fakeValidator{}),
		httpx.WithStrategyIndicators("http://127.0.0.1:1"),
	)

	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/strategies",
		bytes.NewBufferString(`{"name":"Down Engine","python_code":"from sdk.base_strategy import BaseStrategy\n"}`))
	createReq.Header.Set("Content-Type", "application/json")
	createRec := httptest.NewRecorder()
	router.ServeHTTP(createRec, createReq)
	require.Equal(t, http.StatusCreated, createRec.Code)

	var created struct {
		VersionID string `json:"version_id"`
	}
	require.NoError(t, json.Unmarshal(createRec.Body.Bytes(), &created))

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/strategy-versions/"+created.VersionID+"/indicators?symbol=TCS", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.Contains(t, rec.Body.String(), "indicators_unavailable")
}
