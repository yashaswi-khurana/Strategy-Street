package metrics

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/backfill"
	"github.com/strategy-street/api/internal/httpapi/ws"
	"github.com/strategy-street/api/internal/marketdata/agg"
	"github.com/strategy-street/api/internal/marketdata/writer"
	"github.com/strategy-street/api/internal/queue"
	"github.com/strategy-street/api/internal/upstox/auth"
)

type stubUpstox struct {
	status auth.Status
}

func (s stubUpstox) Status() auth.Status { return s.status }

func TestRegistryHandlerExportsUnifiedMetrics(t *testing.T) {
	reg := NewRegistry()
	qMetrics := queue.NewMetrics(reg.PrometheusRegistry())
	qMetrics.QueueDepth.Set(7)

	bfMetrics := backfill.NewMetrics()
	bfMetrics.AddBarsWritten(12)
	reg.RegisterTextProvider(bfMetrics)

	aggMetrics := agg.NewMetrics()
	reg.RegisterTextProvider(aggMetrics)

	writerMetrics := writer.NewMetrics()
	reg.RegisterTextProvider(writerMetrics)

	wsMetrics := ws.NewMetrics()
	wsMetrics.IncDropped(ws.FrameTick)
	reg.RegisterWSMetrics(wsMetrics)

	reg.RegisterUpstoxStatus(stubUpstox{status: auth.StatusValid})
	reg.PaperFillsTotal.Inc()
	reg.PaperRiskBreachesTotal.Inc()
	reg.CandlesRollupMismatchTotal.Inc()
	reg.CandlesWritebackBarsTotal.Add(3)
	reg.CandlesWritebackRefreshSeconds.Observe(0.01)
	reg.CandlesWritebackSkippedTotal.Inc()
	reg.CandlesRequestsTotal.WithLabelValues("auto", "success").Inc()
	reg.CandlesFetchSeconds.WithLabelValues("auto", "5m").Observe(0.05)
	reg.CandlesPartialTotal.Inc()
	reg.CandlesCacheHitsTotal.Inc()
	reg.DatasetPinTotal.Inc()
	reg.CandlesCAGGLagSeconds.Set(42)

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	reg.Handler().ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()

	require.Contains(t, body, "strategy_street_queue_depth 7")
	require.Contains(t, body, "backfill_bars_written_total 12")
	require.Contains(t, body, "agg_ticks_in_total")
	require.Contains(t, body, "writer_queue_depth")
	require.Contains(t, body, `ws_dropped_frames_total{type="TICK"} 1`)
	require.Contains(t, body, "upstox_token_valid 1")
	require.Contains(t, body, "paper_fills_total 1")
	require.Contains(t, body, "paper_risk_breaches_total 1")
	require.Contains(t, body, "candles_rollup_mismatch_total 1")
	require.Contains(t, body, "candles_writeback_bars_total 3")
	require.Contains(t, body, "candles_writeback_refresh_seconds")
	require.Contains(t, body, "candles_writeback_skipped_total 1")
	require.Contains(t, body, `candles_requests_total{outcome="success",source="auto"} 1`)
	require.Contains(t, body, `candles_fetch_seconds_count{source="auto",tf="5m"} 1`)
	require.Contains(t, body, "candles_partial_total 1")
	require.Contains(t, body, "candles_cache_hits_total 1")
	require.Contains(t, body, "dataset_pin_total 1")
	require.Contains(t, body, "candles_cagg_refresh_lag_seconds 42")
}
