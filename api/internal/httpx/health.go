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

// SubsystemStatus represents the health of an individual platform subsystem.
type SubsystemStatus struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "ok" | "degraded" | "unavailable" | "disabled"
	Detail string `json:"detail,omitempty"`
}

// SystemStatusResponse is returned by GET /api/v1/status for the /status UI page.
type SystemStatusResponse struct {
	Overall    string            `json:"overall"`
	CheckedAt  time.Time         `json:"checked_at"`
	Subsystems []SubsystemStatus `json:"subsystems"`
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

// SystemStatusHandler returns a structured subsystem health breakdown for GET /api/v1/status.
func SystemStatusHandler(checker ReadinessChecker, upstox UpstoxStatusProvider) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()

		subsystems := make([]SubsystemStatus, 0, 5)
		overall := "healthy"

		subsystems = append(subsystems, SubsystemStatus{
			Name:   "API Server",
			Status: "ok",
			Detail: "HTTP/WS serving",
		})

		if checker == nil {
			overall = "degraded"
			subsystems = append(subsystems,
				SubsystemStatus{Name: "TimescaleDB", Status: "unavailable", Detail: "not configured"},
				SubsystemStatus{Name: "Redis", Status: "unavailable", Detail: "not configured"},
			)
		} else {
			if err := checker.PingDatabase(ctx); err != nil {
				overall = "degraded"
				subsystems = append(subsystems, SubsystemStatus{Name: "TimescaleDB", Status: "unavailable", Detail: err.Error()})
			} else {
				subsystems = append(subsystems, SubsystemStatus{Name: "TimescaleDB", Status: "ok", Detail: "connected"})
			}

			if err := checker.PingRedis(ctx); err != nil {
				overall = "degraded"
				subsystems = append(subsystems, SubsystemStatus{Name: "Redis", Status: "unavailable", Detail: err.Error()})
			} else {
				subsystems = append(subsystems, SubsystemStatus{Name: "Redis", Status: "ok", Detail: "PONG"})
			}
		}

		if upstox == nil {
			subsystems = append(subsystems, SubsystemStatus{Name: "Upstox Auth", Status: "disabled", Detail: "demo/offline mode"})
		} else {
			st := string(upstox.Status())
			uiSt := "ok"
			if st == string(auth.StatusExpired) || st == string(auth.StatusMissing) {
				uiSt = "degraded"
			}
			subsystems = append(subsystems, SubsystemStatus{Name: "Upstox Auth", Status: uiSt, Detail: st})
		}

		_ = WriteJSON(w, http.StatusOK, SystemStatusResponse{
			Overall:    overall,
			CheckedAt:  time.Now().UTC(),
			Subsystems: subsystems,
		})
	}
}
