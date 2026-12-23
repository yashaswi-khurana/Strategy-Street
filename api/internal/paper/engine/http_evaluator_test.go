package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHTTPEvaluator_EvaluateBar(t *testing.T) {
	var got EvaluateRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/paper/evaluate", r.URL.Path)
		require.Equal(t, http.MethodPost, r.Method)
		require.NoError(t, json.NewDecoder(r.Body).Decode(&got))
		_ = json.NewEncoder(w).Encode(Decision{Signal: 1})
	}))
	defer srv.Close()

	eval := NewHTTPEvaluator(srv.URL)
	dec, err := eval.EvaluateBar(context.Background(), EvaluateRequest{
		DeploymentID:      "dep-1",
		StrategyVersionID: "ver-1",
		Symbol:            "TCS",
		Timeframe:         "15m",
	})
	require.NoError(t, err)
	require.Equal(t, 1, dec.Signal)
	require.Equal(t, "ver-1", got.StrategyVersionID)
	require.Equal(t, "dep-1", got.DeploymentID)
}

func TestHTTPEvaluator_Non200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	defer srv.Close()

	_, err := NewHTTPEvaluator(srv.URL).EvaluateBar(context.Background(), EvaluateRequest{})
	require.ErrorContains(t, err, "status 502")
}
