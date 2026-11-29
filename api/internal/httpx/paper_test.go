package httpx_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/httpx"
	"github.com/strategy-street/api/internal/paper/sizing"
	paperstore "github.com/strategy-street/api/internal/store/paper"
)

type stubPaperStore struct {
	createFn   func(ctx context.Context, input paperstore.CreateDeploymentInput) (*paperstore.DeploymentDetail, error)
	getFn      func(ctx context.Context, id, userID string) (*paperstore.DeploymentDetail, error)
	listFn     func(ctx context.Context, filter paperstore.ListFilter) ([]paperstore.Deployment, error)
	activateFn func(ctx context.Context, id, userID string) (*paperstore.Deployment, error)
	pauseFn    func(ctx context.Context, id, userID string) (*paperstore.Deployment, error)
	resumeFn   func(ctx context.Context, id, userID string) (*paperstore.Deployment, error)
	killFn     func(ctx context.Context, id, userID, reason string) (*paperstore.Deployment, error)
}

func (s *stubPaperStore) CreateDeployment(ctx context.Context, input paperstore.CreateDeploymentInput) (*paperstore.DeploymentDetail, error) {
	return s.createFn(ctx, input)
}

func (s *stubPaperStore) GetDeployment(ctx context.Context, id, userID string) (*paperstore.DeploymentDetail, error) {
	return s.getFn(ctx, id, userID)
}

func (s *stubPaperStore) ListDeployments(ctx context.Context, filter paperstore.ListFilter) ([]paperstore.Deployment, error) {
	return s.listFn(ctx, filter)
}

func (s *stubPaperStore) Activate(ctx context.Context, id, userID string) (*paperstore.Deployment, error) {
	return s.activateFn(ctx, id, userID)
}

func (s *stubPaperStore) Pause(ctx context.Context, id, userID string) (*paperstore.Deployment, error) {
	return s.pauseFn(ctx, id, userID)
}

func (s *stubPaperStore) PauseWithReason(ctx context.Context, id, userID, _ string) (*paperstore.Deployment, error) {
	return s.pauseFn(ctx, id, userID)
}

func (s *stubPaperStore) Resume(ctx context.Context, id, userID string) (*paperstore.Deployment, error) {
	return s.resumeFn(ctx, id, userID)
}

func (s *stubPaperStore) Kill(ctx context.Context, id, userID, reason string) (*paperstore.Deployment, error) {
	return s.killFn(ctx, id, userID, reason)
}

func (s *stubPaperStore) ApplyFill(_ context.Context, _ string, _ paperstore.ApplyFillInput) (*paperstore.Wallet, error) {
	return nil, nil
}

func TestPaperHandlers_DeployAndTransitions(t *testing.T) {
	depID := uuid.NewString()
	verID := uuid.NewString()

	stub := &stubPaperStore{
		createFn: func(_ context.Context, in paperstore.CreateDeploymentInput) (*paperstore.DeploymentDetail, error) {
			if in.InitialCapital < 10000 {
				return nil, paperstore.ErrCapitalBelowMinimum
			}
			return &paperstore.DeploymentDetail{
				Deployment: paperstore.Deployment{
					ID:                depID,
					UserID:            in.UserID,
					StrategyVersionID: in.StrategyVersionID,
					StockID:           in.StockID,
					Timeframe:         in.Timeframe,
					InitialCapital:    in.InitialCapital,
					CurrentEquity:     in.InitialCapital,
					SizingMode:        in.SizingMode,
					SizingValue:       in.SizingValue,
					Status:            paperstore.StatusDraft,
				},
				Wallet: paperstore.Wallet{
					DeploymentID:   depID,
					InitialCapital: in.InitialCapital,
					Cash:           in.InitialCapital,
					Equity:         in.InitialCapital,
				},
				Positions: []paperstore.Position{},
			}, nil
		},
		activateFn: func(_ context.Context, id, _ string) (*paperstore.Deployment, error) {
			return &paperstore.Deployment{ID: id, Status: paperstore.StatusActive}, nil
		},
		pauseFn: func(_ context.Context, id, _ string) (*paperstore.Deployment, error) {
			return nil, &paperstore.TransitionError{From: paperstore.StatusKilled, To: paperstore.StatusPaused}
		},
		getFn: func(_ context.Context, id, _ string) (*paperstore.DeploymentDetail, error) {
			return &paperstore.DeploymentDetail{
				Deployment: paperstore.Deployment{ID: id, Status: paperstore.StatusActive},
				Wallet:     paperstore.Wallet{DeploymentID: id, Cash: 100000, Equity: 100000},
				Positions:  []paperstore.Position{},
			}, nil
		},
		listFn: func(_ context.Context, _ paperstore.ListFilter) ([]paperstore.Deployment, error) {
			return []paperstore.Deployment{{ID: depID, Status: paperstore.StatusActive}}, nil
		},
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := httpx.NewRouter(logger, nil, httpx.WithPaperTrading(stub))

	// 1. Capital < 10000 -> 422
	badBody, _ := json.Marshal(map[string]any{
		"strategy_version_id": verID,
		"stock_id":            1,
		"timeframe":           "5m",
		"initial_capital":     5000,
		"sizing_mode":         sizing.ModePctEquity,
		"sizing_value":        100,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/paper-trading/deploy", bytes.NewReader(badBody))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)

	// 2. Valid deploy -> 201 DRAFT
	okBody, _ := json.Marshal(map[string]any{
		"strategy_version_id": verID,
		"stock_id":            1,
		"timeframe":           "5m",
		"initial_capital":     100000,
		"sizing_mode":         sizing.ModePctEquity,
		"sizing_value":        100,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/paper-trading/deploy", bytes.NewReader(okBody))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code)

	var detail paperstore.DeploymentDetail
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &detail))
	require.Equal(t, paperstore.StatusDraft, detail.Status)
	require.Equal(t, 100000.0, detail.Wallet.Cash)

	// 3. Activate -> 200 ACTIVE
	req = httptest.NewRequest(http.MethodPost, "/api/v1/paper-trading/deployments/"+depID+"/activate", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// 4. Illegal transition -> 409 naming both states
	req = httptest.NewRequest(http.MethodPost, "/api/v1/paper-trading/deployments/"+depID+"/pause", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Contains(t, rec.Body.String(), "KILLED")
	require.Contains(t, rec.Body.String(), "PAUSED")

	// 5. GET list & GET detail -> 200
	req = httptest.NewRequest(http.MethodGet, "/api/v1/paper-trading/deployments?status=ACTIVE", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	req = httptest.NewRequest(http.MethodGet, "/api/v1/paper-trading/deployments/"+depID, nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// 6. GET /risk -> 200
	req = httptest.NewRequest(http.MethodGet, "/api/v1/paper-trading/deployments/"+depID+"/risk", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "max_daily_loss_pct")
}
