package httpx_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/analytics"
	"github.com/strategy-street/api/internal/analytics/scoring"
	"github.com/strategy-street/api/internal/httpx"
)

type fakeAnalyticsStore struct {
	lb   *analytics.SectorLeaderboardResponse
	best *analytics.BestStrategiesResponse
}

func (f *fakeAnalyticsStore) ScoreRun(context.Context, string) error { return nil }
func (f *fakeAnalyticsStore) GetSectorLeaderboard(context.Context, string, string, string) (*analytics.SectorLeaderboardResponse, error) {
	return f.lb, nil
}
func (f *fakeAnalyticsStore) GetBestStrategies(context.Context, string, string, int) (*analytics.BestStrategiesResponse, error) {
	return f.best, nil
}

func TestAnalyticsHandlers_Contracts(t *testing.T) {
	stratID := uuid.NewString()
	runID := uuid.NewString()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	liveWR := 66.7
	store := &fakeAnalyticsStore{
		lb: &analytics.SectorLeaderboardResponse{
			Run: analytics.RunContext{RunID: runID, StrategyID: stratID, Timeframe: "5m"},
			Sectors: []analytics.SectorLeaderboardRow{{
				SectorName:     "IT",
				Rank:           1,
				CompositeScore: 84.2,
			}},
		},
		best: &analytics.BestStrategiesResponse{
			Symbol:    "TCS",
			Timeframe: "5m",
			Strategies: []analytics.BestStrategyRow{{
				Symbol:           "TCS",
				StrategyID:       stratID,
				CompositeScore:   84.2,
				LivePaperWinRate: &liveWR,
			}},
		},
	}

	router := httpx.NewRouter(logger, nil, httpx.WithAnalytics(store, scoring.DefaultConfig()))

	// 1. Sector leaderboard
	req := httptest.NewRequest(http.MethodGet, "/api/v1/analytics/sectors/"+stratID+"?timeframe=5m", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "84.2")

	// 2. Best strategies per stock
	req = httptest.NewRequest(http.MethodGet, "/api/v1/analytics/stocks/TCS/best-strategies?timeframe=5m&limit=5", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "66.7")

	// 3. Scoring config
	req = httptest.NewRequest(http.MethodGet, "/api/v1/analytics/scoring-config", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"min_trades_floor":20`)
}
