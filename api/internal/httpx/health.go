package httpx

import (
	"context"
	"net/http"
	"time"

	"github.com/strategy-street/api/internal/upstox/auth"
)

type ReadinessChecker interface {
	PingDatabase(ctx context.Context) error
	PingRedis(ctx context.Context) error
}

// UpstoxStatusProvider reports the current Upstox token status without blocking readiness.
type UpstoxStatusProvider interface {
	Status() auth.Status
}

type HealthResponse struct {
	Status string `json:"status"`
}

type ReadyResponse struct {
	Status   string `json:"status"`
	Database string `json:"database"`
	Redis    string `json:"redis"`
	Upstox   string `json:"upstox,omitempty"`
}

func HealthzHandler(w http.ResponseWriter, r *http.Request) {
	_ = WriteJSON(w, http.StatusOK, HealthResponse{
		Status: "ok",
	})
}

func ReadyzHandler(checker ReadinessChecker) http.HandlerFunc {
	return ReadyzHandlerWithUpstox(checker, nil)
}

func ReadyzHandlerWithUpstox(checker ReadinessChecker, upstox UpstoxStatusProvider) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()

		dbStatus := "ok"
		redisStatus := "ok"
		isReady := true

		if checker != nil {
			if err := checker.PingDatabase(ctx); err != nil {
				dbStatus = err.Error()
				isReady = false
			}

			if err := checker.PingRedis(ctx); err != nil {
				redisStatus = err.Error()
				isReady = false
			}
		} else {
			dbStatus = "not configured"
			redisStatus = "not configured"
			isReady = false
		}

		var upstoxStatus string
		if upstox != nil {
			upstoxStatus = string(upstox.Status())
		}

		if !isReady {
			_ = WriteJSON(w, http.StatusServiceUnavailable, ReadyResponse{
				Status:   "unavailable",
				Database: dbStatus,
				Redis:    redisStatus,
				Upstox:   upstoxStatus,
			})
			return
		}

		_ = WriteJSON(w, http.StatusOK, ReadyResponse{
			Status:   "ready",
			Database: dbStatus,
			Redis:    redisStatus,
			Upstox:   upstoxStatus,
		})
	}
}
