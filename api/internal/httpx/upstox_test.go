package httpx_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/strategy-street/api/internal/httpx"
	"github.com/strategy-street/api/internal/upstox/auth"
)

type fakeOAuthClient struct {
	authURL     string
	exchangeTok auth.Token
	exchangeErr error
	gotCode     string
}

func (f *fakeOAuthClient) URL() string {
	return f.authURL
}

func (f *fakeOAuthClient) Exchange(ctx context.Context, code string) (auth.Token, error) {
	f.gotCode = code
	if f.exchangeErr != nil {
		return auth.Token{}, f.exchangeErr
	}
	return f.exchangeTok, nil
}

type fakeTokenStore struct {
	upsertErr   error
	upsertCalls int
	lastToken   auth.Token
}

func (f *fakeTokenStore) Upsert(ctx context.Context, tok auth.Token) error {
	f.upsertCalls++
	f.lastToken = tok
	return f.upsertErr
}

type fakeTokenSource struct {
	token        string
	tokenErr     error
	status       auth.Status
	refreshErr   error
	refreshCalls int
}

func (f *fakeTokenSource) Token(ctx context.Context) (string, error) {
	if f.tokenErr != nil {
		return "", f.tokenErr
	}
	return f.token, nil
}

func (f *fakeTokenSource) Status() auth.Status {
	return f.status
}

func (f *fakeTokenSource) Refresh(ctx context.Context) error {
	f.refreshCalls++
	return f.refreshErr
}

func TestUpstoxLoginHandler(t *testing.T) {
	var buf bytes.Buffer
	logger := testLogger(&buf)
	client := &fakeOAuthClient{
		authURL: "https://api.upstox.com/v2/login/authorization/dialog?client_id=cid&redirect_uri=cb&response_type=code",
	}

	source := &fakeTokenSource{status: auth.StatusValid}
	router := httpx.NewRouter(logger, &mockReadinessChecker{}, httpx.WithUpstox(client, &fakeTokenStore{}, source, source, "/settings"))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/upstox/login", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != client.authURL {
		t.Fatalf("expected Location %q, got %q", client.authURL, got)
	}
}

func TestUpstoxCallbackHandler(t *testing.T) {
	tests := []struct {
		name             string
		target           string
		frontendURL      string
		exchangeErr      error
		upsertErr        error
		refreshErr       error
		wantStatus       int
		wantErrorCode    string
		wantLocation     string
		wantUpsertCalls  int
		wantRefreshCalls int
	}{
		{
			name:             "missing code returns 400 and stores nothing",
			target:           "/api/v1/admin/upstox/callback",
			frontendURL:      "/settings",
			wantStatus:       http.StatusBadRequest,
			wantErrorCode:    "invalid_request",
			wantUpsertCalls:  0,
			wantRefreshCalls: 0,
		},
		{
			name:             "whitespace code returns 400 and stores nothing",
			target:           "/api/v1/admin/upstox/callback?code=%20%20",
			frontendURL:      "/settings",
			wantStatus:       http.StatusBadRequest,
			wantErrorCode:    "invalid_request",
			wantUpsertCalls:  0,
			wantRefreshCalls: 0,
		},
		{
			name:             "exchange failure returns 400 and stores nothing",
			target:           "/api/v1/admin/upstox/callback?code=bad-code",
			frontendURL:      "/settings",
			exchangeErr:      errors.New("upstox 401"),
			wantStatus:       http.StatusBadRequest,
			wantErrorCode:    "upstox_exchange_failed",
			wantUpsertCalls:  0,
			wantRefreshCalls: 0,
		},
		{
			name:             "store failure returns 500 and skips refresh",
			target:           "/api/v1/admin/upstox/callback?code=good-code",
			frontendURL:      "/settings",
			upsertErr:        errors.New("db down"),
			wantStatus:       http.StatusInternalServerError,
			wantErrorCode:    "upstox_store_failed",
			wantUpsertCalls:  1,
			wantRefreshCalls: 0,
		},
		{
			name:             "refresh failure returns 500",
			target:           "/api/v1/admin/upstox/callback?code=good-code",
			frontendURL:      "/settings",
			refreshErr:       errors.New("refresh failed"),
			wantStatus:       http.StatusInternalServerError,
			wantErrorCode:    "upstox_refresh_failed",
			wantUpsertCalls:  1,
			wantRefreshCalls: 1,
		},
		{
			name:             "valid code exchanges upserts refreshes and redirects",
			target:           "/api/v1/admin/upstox/callback?code=valid-code",
			frontendURL:      "http://localhost:3000/settings",
			wantStatus:       http.StatusFound,
			wantLocation:     "http://localhost:3000/settings?status=connected",
			wantUpsertCalls:  1,
			wantRefreshCalls: 1,
		},
		{
			name:             "empty frontend url defaults to /settings?status=connected",
			target:           "/api/v1/admin/upstox/callback?code=valid-code",
			frontendURL:      "",
			wantStatus:       http.StatusFound,
			wantLocation:     "/settings?status=connected",
			wantUpsertCalls:  1,
			wantRefreshCalls: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			logger := testLogger(&buf)
			client := &fakeOAuthClient{
				authURL: "https://api.upstox.com/v2/login/authorization/dialog",
				exchangeTok: auth.Token{
					AccessToken: "secret.jwt.token",
					UserID:      "USR123",
					IssuedAt:    time.Now().UTC(),
					ExpiresAt:   time.Now().UTC().Add(12 * time.Hour),
				},
				exchangeErr: tt.exchangeErr,
			}
			store := &fakeTokenStore{upsertErr: tt.upsertErr}
			source := &fakeTokenSource{refreshErr: tt.refreshErr, status: auth.StatusValid}

			router := httpx.NewRouter(logger, &mockReadinessChecker{}, httpx.WithUpstox(client, store, source, source, tt.frontendURL))

			req := httptest.NewRequest(http.MethodGet, tt.target, nil)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("expected status %d, got %d (body=%s)", tt.wantStatus, rec.Code, rec.Body.String())
			}
			if store.upsertCalls != tt.wantUpsertCalls {
				t.Fatalf("expected upsertCalls=%d, got %d", tt.wantUpsertCalls, store.upsertCalls)
			}
			if source.refreshCalls != tt.wantRefreshCalls {
				t.Fatalf("expected refreshCalls=%d, got %d", tt.wantRefreshCalls, source.refreshCalls)
			}
			if tt.wantLocation != "" {
				if got := rec.Header().Get("Location"); got != tt.wantLocation {
					t.Fatalf("expected Location %q, got %q", tt.wantLocation, got)
				}
			}
			if tt.wantErrorCode != "" {
				var env httpx.ErrorEnvelope
				if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
					t.Fatalf("decode error envelope: %v", err)
				}
				if env.Error.Code != tt.wantErrorCode {
					t.Fatalf("expected error code %q, got %q", tt.wantErrorCode, env.Error.Code)
				}
			}
			if strings.Contains(buf.String(), "secret.jwt.token") {
				t.Fatalf("log output leaked access token")
			}
		})
	}
}

func TestRequireUpstoxTokenMiddleware(t *testing.T) {
	const loginURL = "/api/v1/admin/upstox/login"

	t.Run("returns 503 with login_url when Token fails", func(t *testing.T) {
		provider := &fakeTokenSource{tokenErr: auth.ErrTokenExpired}
		called := false
		handler := httpx.RequireUpstoxToken(provider, loginURL)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/protected", nil)
		req = req.WithContext(httpx.WithRequestID(context.Background(), "req-503"))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if called {
			t.Fatalf("expected next handler not to be called")
		}
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d", rec.Code)
		}

		var env struct {
			Error struct {
				Code    string            `json:"code"`
				Message string            `json:"message"`
				Details map[string]string `json:"details"`
			} `json:"error"`
			RequestID string `json:"request_id"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if env.Error.Code != "upstox_auth_required" {
			t.Fatalf("expected code 'upstox_auth_required', got %q", env.Error.Code)
		}
		if env.Error.Details["login_url"] != loginURL {
			t.Fatalf("expected details.login_url %q, got %q", loginURL, env.Error.Details["login_url"])
		}
		if env.RequestID != "req-503" {
			t.Fatalf("expected request_id 'req-503', got %q", env.RequestID)
		}
	})

	t.Run("passes through when Token succeeds", func(t *testing.T) {
		provider := &fakeTokenSource{token: "valid-token"}
		called := false
		handler := httpx.RequireUpstoxToken(provider, loginURL)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/protected", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if !called {
			t.Fatalf("expected next handler to be called")
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})
}

func TestReadyzWithUpstoxNonFatal(t *testing.T) {
	statuses := []auth.Status{
		auth.StatusValid,
		auth.StatusExpiring,
		auth.StatusExpired,
		auth.StatusMissing,
	}

	for _, st := range statuses {
		t.Run(string(st), func(t *testing.T) {
			var buf bytes.Buffer
			logger := testLogger(&buf)
			source := &fakeTokenSource{status: st}
			router := httpx.NewRouter(
				logger,
				&mockReadinessChecker{},
				httpx.WithUpstox(&fakeOAuthClient{}, &fakeTokenStore{}, source, source, "/settings"),
			)

			req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200 even when upstox status is %q, got %d", st, rec.Code)
			}

			var res httpx.ReadyResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
				t.Fatalf("decode readyz: %v", err)
			}
			if res.Status != "ready" {
				t.Fatalf("expected status 'ready', got %q", res.Status)
			}
			if res.Upstox != string(st) {
				t.Fatalf("expected upstox %q, got %q", st, res.Upstox)
			}
		})
	}
}
