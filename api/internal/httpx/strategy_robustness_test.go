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

func TestStrategyRobustnessProxy(t *testing.T) {
	var received url.Values
	engineCalls := 0
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/robustness", r.URL.Path)
		engineCalls++
		received = r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","walkforward":{"overfit_flag":false},"best_params":{"ema_fast":9}}`))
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

	createRec := httptest.NewRecorder()
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/strategies", bytes.NewBufferString(
		`{"name":"Robustness Strategy","python_code":"from sdk.base_strategy import BaseStrategy\n"}`,
	))
	createReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(createRec, createReq)
	require.Equal(t, http.StatusCreated, createRec.Code)
	var created struct {
		VersionID string `json:"version_id"`
	}
	require.NoError(t, json.Unmarshal(createRec.Body.Bytes(), &created))

	path := "/api/v1/strategy-versions/" + created.VersionID + "/robustness?symbol=tcs&tf=5m" +
		"&grid=" + url.QueryEscape(`{"ema_fast":[5,9],"ema_slow":[15,21]}`) +
		"&folds=3&is_pct=0.7&mode=rolling&iterations=500&seed=11"
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))

	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "best_params")
	require.Equal(t, created.VersionID, received.Get("version_id"))
	require.Equal(t, "tcs", received.Get("symbol"))
	require.Equal(t, "5m", received.Get("tf"))
	require.Equal(t, `{"ema_fast":[5,9],"ema_slow":[15,21]}`, received.Get("grid"))
	require.Equal(t, "3", received.Get("folds"))
	require.Equal(t, "rolling", received.Get("mode"))
	require.Equal(t, "500", received.Get("iterations"))
	require.Equal(t, "11", received.Get("seed"))

	// Missing grid is rejected before the engine is called.
	callsBefore := engineCalls
	missingGrid := httptest.NewRecorder()
	router.ServeHTTP(missingGrid, httptest.NewRequest(http.MethodGet,
		"/api/v1/strategy-versions/"+created.VersionID+"/robustness?symbol=tcs", nil))
	require.Equal(t, http.StatusBadRequest, missingGrid.Code)
	require.Equal(t, callsBefore, engineCalls)

	// Unknown versions never reach the engine.
	unknown := httptest.NewRecorder()
	router.ServeHTTP(unknown, httptest.NewRequest(http.MethodGet,
		"/api/v1/strategy-versions/missing/robustness?symbol=tcs&grid=%7B%7D", nil))
	require.Equal(t, http.StatusNotFound, unknown.Code)
}

func TestStrategyRobustnessPropagatesEngineValidation(t *testing.T) {
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"folds must be in [1, 10]"}`))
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

	createRec := httptest.NewRecorder()
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/strategies", bytes.NewBufferString(
		`{"name":"Robustness Validation","python_code":"from sdk.base_strategy import BaseStrategy\n"}`,
	))
	createReq.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(createRec, createReq)
	require.Equal(t, http.StatusCreated, createRec.Code)
	var created struct {
		VersionID string `json:"version_id"`
	}
	require.NoError(t, json.Unmarshal(createRec.Body.Bytes(), &created))

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"/api/v1/strategy-versions/"+created.VersionID+"/robustness?symbol=TCS&grid=%7B%7D&folds=99", nil))
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "folds must be")
}
