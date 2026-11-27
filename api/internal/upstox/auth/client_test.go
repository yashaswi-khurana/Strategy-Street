package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func makeTestJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	rawClaims, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	payload := base64.RawURLEncoding.EncodeToString(rawClaims)
	return header + "." + payload + ".fakesig"
}

func TestNewClientValidation(t *testing.T) {
	valid := Config{
		ClientID:     "cid",
		ClientSecret: "csec",
		RedirectURI:  "http://localhost:8080/callback",
	}

	if _, err := NewClient(valid); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	cases := []struct {
		name string
		cfg  Config
	}{
		{name: "missing_client_id", cfg: Config{ClientSecret: "s", RedirectURI: "http://x"}},
		{name: "missing_client_secret", cfg: Config{ClientID: "c", RedirectURI: "http://x"}},
		{name: "missing_redirect_uri", cfg: Config{ClientID: "c", ClientSecret: "s"}},
		{name: "invalid_base_url", cfg: Config{ClientID: "c", ClientSecret: "s", RedirectURI: "http://x", BaseURL: "://bad"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewClient(tc.cfg); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestClientURL(t *testing.T) {
	c, err := NewClient(Config{
		ClientID:     "my-client",
		ClientSecret: "my-secret",
		RedirectURI:  "http://localhost:8080/api/v1/admin/upstox/callback",
		BaseURL:      "https://api.upstox.com/",
	})
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	got := c.URL()
	parsed, err := url.Parse(got)
	if err != nil {
		t.Fatalf("parse URL %q: %v", got, err)
	}
	if parsed.Scheme != "https" || parsed.Host != "api.upstox.com" || parsed.Path != "/v2/login/authorization/dialog" {
		t.Fatalf("unexpected URL base/path: %s", got)
	}
	q := parsed.Query()
	if q.Get("response_type") != "code" {
		t.Fatalf("response_type = %q, want code", q.Get("response_type"))
	}
	if q.Get("client_id") != "my-client" {
		t.Fatalf("client_id = %q, want my-client", q.Get("client_id"))
	}
	if q.Get("redirect_uri") != "http://localhost:8080/api/v1/admin/upstox/callback" {
		t.Fatalf("redirect_uri = %q", q.Get("redirect_uri"))
	}
}

func TestClientExchange_SuccessAndFailures(t *testing.T) {
	expUnix := time.Date(2026, 11, 28, 3, 30, 0, 0, time.FixedZone("IST", 5*3600+30*60)).UTC().Unix()
	jwtToken := makeTestJWT(t, map[string]any{"exp": expUnix, "sub": "U999"})

	t.Run("success", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				t.Fatalf("method = %s, want POST", r.Method)
			}
			if r.URL.Path != "/v2/login/authorization/token" {
				t.Fatalf("path = %s", r.URL.Path)
			}
			if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
				t.Fatalf("Content-Type = %q", ct)
			}
			if err := r.ParseForm(); err != nil {
				t.Fatalf("ParseForm: %v", err)
			}
			if r.Form.Get("code") != "auth-code-123" ||
				r.Form.Get("client_id") != "cid" ||
				r.Form.Get("client_secret") != "csec" ||
				r.Form.Get("redirect_uri") != "http://localhost/cb" ||
				r.Form.Get("grant_type") != "authorization_code" {
				t.Fatalf("unexpected form values: %v", r.Form)
			}

			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"` + jwtToken + `","user_id":"U123"}`))
		}))
		defer srv.Close()

		c, err := NewClient(Config{
			ClientID:     "cid",
			ClientSecret: "csec",
			RedirectURI:  "http://localhost/cb",
			BaseURL:      srv.URL,
		})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		fixedNow := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)
		c.now = func() time.Time { return fixedNow }

		tok, err := c.Exchange(context.Background(), "auth-code-123")
		if err != nil {
			t.Fatalf("Exchange: %v", err)
		}
		if tok.AccessToken != jwtToken {
			t.Fatalf("AccessToken mismatch")
		}
		if tok.UserID != "U123" {
			t.Fatalf("UserID = %q, want U123", tok.UserID)
		}
		if !tok.IssuedAt.Equal(fixedNow) || tok.IssuedAt.Location() != time.UTC {
			t.Fatalf("IssuedAt = %v, want %v UTC", tok.IssuedAt, fixedNow)
		}
		if tok.ExpiresAt.Unix() != expUnix || tok.ExpiresAt.Location() != time.UTC {
			t.Fatalf("ExpiresAt = %v, want unix %d UTC", tok.ExpiresAt, expUnix)
		}
	})

	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{name: "401_unauthorized", status: http.StatusUnauthorized, body: `{"status":"error"}`},
		{name: "500_internal_error", status: http.StatusInternalServerError, body: `internal error`},
		{name: "200_error_status", status: http.StatusOK, body: `{"status":"error"}`},
		{name: "200_missing_token", status: http.StatusOK, body: `{"user_id":"U123"}`},
		{name: "200_malformed_json", status: http.StatusOK, body: `{bad`},
		{name: "200_non_jwt_token", status: http.StatusOK, body: `{"access_token":"opaque","user_id":"U123"}`},
		{name: "200_jwt_missing_exp", status: http.StatusOK, body: `{"access_token":"` + makeTestJWT(t, map[string]any{"sub": "U123"}) + `","user_id":"U123"}`},
		{name: "200_jwt_zero_exp", status: http.StatusOK, body: `{"access_token":"` + makeTestJWT(t, map[string]any{"exp": 0}) + `","user_id":"U123"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c, err := NewClient(Config{
				ClientID:     "cid",
				ClientSecret: "csec-secret-value",
				RedirectURI:  "http://localhost/cb",
				BaseURL:      srv.URL,
			})
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}

			_, err = c.Exchange(context.Background(), "code-1")
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if strings.Contains(err.Error(), "csec-secret-value") {
				t.Fatalf("client_secret leaked in error: %v", err)
			}
		})
	}

	t.Run("timeout", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(200 * time.Millisecond):
			}
		}))
		defer srv.Close()

		c, err := NewClient(Config{
			ClientID:     "cid",
			ClientSecret: "csec",
			RedirectURI:  "http://localhost/cb",
			BaseURL:      srv.URL,
			HTTPClient:   &http.Client{Timeout: 20 * time.Millisecond},
		})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()

		_, err = c.Exchange(ctx, "code-1")
		if err == nil {
			t.Fatalf("expected timeout error")
		}
		if !errors.Is(err, context.DeadlineExceeded) && !strings.Contains(err.Error(), "Client.Timeout") {
			t.Fatalf("expected deadline/timeout error, got: %v", err)
		}
	})

	t.Run("empty_code", func(t *testing.T) {
		c, _ := NewClient(Config{ClientID: "cid", ClientSecret: "csec", RedirectURI: "http://localhost/cb"})
		if _, err := c.Exchange(context.Background(), "   "); err == nil {
			t.Fatalf("expected error on empty code")
		}
	})
}
