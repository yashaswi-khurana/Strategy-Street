package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/strategy-street/api/internal/mltrain"
)

// MLTrainingService starts and reports offline training jobs.
type MLTrainingService interface {
	Start(ctx context.Context, sources []string, seed int, modelID, modelVersion string) (*mltrain.Job, error)
	Get(id string) (*mltrain.Job, error)
}

// MLTrainHandler serves POST /api/v1/ml/train and GET /api/v1/ml/train/{job_id}.
type MLTrainHandler struct {
	svc MLTrainingService
}

// NewMLTrainHandler constructs the handler.
func NewMLTrainHandler(svc MLTrainingService) *MLTrainHandler {
	return &MLTrainHandler{svc: svc}
}

type mlTrainRequest struct {
	Sources      []string `json:"sources"`
	Seed         int      `json:"seed,omitempty"`
	ModelID      string   `json:"model_id,omitempty"`
	ModelVersion string   `json:"model_version,omitempty"`
}

// Start handles a training request and returns 202 with the job.
func (h *MLTrainHandler) Start(w http.ResponseWriter, r *http.Request) {
	if h.svc == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "service_unavailable", "training is not configured", nil)
		return
	}
	var req mlTrainRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		WriteError(w, r, http.StatusBadRequest, "invalid_json", "invalid JSON request body", nil)
		return
	}
	if req.Seed == 0 {
		req.Seed = 7
	}
	if req.ModelID == "" {
		req.ModelID = "rl_decision"
	}
	if req.ModelVersion == "" {
		req.ModelVersion = "1"
	}
	// The job must outlive the HTTP request, so use a background context.
	job, err := h.svc.Start(context.Background(), req.Sources, req.Seed, req.ModelID, req.ModelVersion)
	if err != nil {
		switch {
		case errors.Is(err, mltrain.ErrNotConfigured):
			WriteError(w, r, http.StatusServiceUnavailable, "training_unavailable", err.Error(), nil)
		case errors.Is(err, mltrain.ErrNoSources), errors.Is(err, mltrain.ErrSourceUnavailable):
			WriteError(w, r, http.StatusUnprocessableEntity, "invalid_source", err.Error(), nil)
		default:
			WriteError(w, r, http.StatusBadRequest, "invalid_request", err.Error(), nil)
		}
		return
	}
	_ = WriteJSON(w, http.StatusAccepted, job)
}

// Get returns the current training job state.
func (h *MLTrainHandler) Get(w http.ResponseWriter, r *http.Request) {
	if h.svc == nil {
		WriteError(w, r, http.StatusServiceUnavailable, "service_unavailable", "training is not configured", nil)
		return
	}
	job, err := h.svc.Get(chi.URLParam(r, "job_id"))
	if err != nil {
		WriteError(w, r, http.StatusNotFound, "not_found", "training job not found", nil)
		return
	}
	_ = WriteJSON(w, http.StatusOK, job)
}
