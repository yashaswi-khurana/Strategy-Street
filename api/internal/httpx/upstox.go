package httpx

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/strategy-street/api/internal/upstox/auth"
)

const (
	DefaultUpstoxLoginPath         = "/api/v1/admin/upstox/login"
	DefaultUpstoxCallbackPath      = "/api/v1/admin/upstox/callback"
	defaultFrontendSettingsURL     = "/settings"
	upstoxCallbackOperationTimeout = 15 * time.Second
)

// UpstoxOAuthClient builds the login dialog URL and exchanges an authorization code.
type UpstoxOAuthClient interface {
	URL() string
	Exchange(ctx context.Context, code string) (auth.Token, error)
}

// UpstoxTokenUpserter persists an exchanged Upstox token.
type UpstoxTokenUpserter interface {
	Upsert(ctx context.Context, tok auth.Token) error
}

// UpstoxTokenRefresher reloads the in-memory TokenSource state from persistent storage.
type UpstoxTokenRefresher interface {
	Refresh(ctx context.Context) error
}

// TokenProvider returns a valid Upstox access token or an error when re-authentication is required.
type TokenProvider interface {
	Token(ctx context.Context) (string, error)
}

// UpstoxLoginHandler redirects admin users to the Upstox OAuth2 authorization dialog.
func UpstoxLoginHandler(client UpstoxOAuthClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if client == nil {
			WriteError(w, r, http.StatusServiceUnavailable, "upstox_not_configured", "upstox oauth is not configured", nil)
			return
		}
		http.Redirect(w, r, client.URL(), http.StatusFound)
	}
}

// UpstoxCallbackHandler exchanges the OAuth2 authorization code, persists the token,
// refreshes TokenSource, and redirects to the configured frontend settings URL.
func UpstoxCallbackHandler(
	client UpstoxOAuthClient,
	store UpstoxTokenUpserter,
	refresher UpstoxTokenRefresher,
	frontendSettingsURL string,
	logger *slog.Logger,
) http.HandlerFunc {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	return func(w http.ResponseWriter, r *http.Request) {
		if client == nil || store == nil {
			WriteError(w, r, http.StatusServiceUnavailable, "upstox_not_configured", "upstox oauth is not configured", nil)
			return
		}

		code := strings.TrimSpace(r.URL.Query().Get("code"))
		if code == "" {
			WriteError(w, r, http.StatusBadRequest, "invalid_request", "missing authorization code", nil)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), upstoxCallbackOperationTimeout)
		defer cancel()

		tok, err := client.Exchange(ctx, code)
		if err != nil {
			logger.WarnContext(r.Context(), "upstox token exchange failed", slog.String("error", err.Error()))
			WriteError(w, r, http.StatusBadRequest, "upstox_exchange_failed", "failed to exchange upstox authorization code", nil)
			return
		}

		if err := store.Upsert(ctx, tok); err != nil {
			logger.ErrorContext(r.Context(), "failed to persist upstox token", slog.String("error", err.Error()))
			WriteError(w, r, http.StatusInternalServerError, "upstox_store_failed", "failed to store upstox token", nil)
			return
		}

		if refresher != nil {
			if err := refresher.Refresh(ctx); err != nil {
				logger.ErrorContext(r.Context(), "failed to refresh upstox token source", slog.String("error", err.Error()))
				WriteError(w, r, http.StatusInternalServerError, "upstox_refresh_failed", "failed to refresh upstox token source", nil)
				return
			}
		}

		http.Redirect(w, r, buildConnectedRedirectURL(frontendSettingsURL), http.StatusFound)
	}
}

// RequireUpstoxToken rejects requests with 503 upstox_auth_required when no valid Upstox token is available.
func RequireUpstoxToken(provider TokenProvider, loginURL string) func(http.Handler) http.Handler {
	resolvedLoginURL := strings.TrimSpace(loginURL)
	if resolvedLoginURL == "" {
		resolvedLoginURL = DefaultUpstoxLoginPath
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if provider == nil {
				WriteError(w, r, http.StatusServiceUnavailable, "upstox_auth_required", "upstox authentication required", map[string]string{
					"login_url": resolvedLoginURL,
				})
				return
			}

			if _, err := provider.Token(r.Context()); err != nil {
				WriteError(w, r, http.StatusServiceUnavailable, "upstox_auth_required", "upstox authentication required", map[string]string{
					"login_url": resolvedLoginURL,
				})
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

func buildConnectedRedirectURL(base string) string {
	target := strings.TrimSpace(base)
	if target == "" {
		target = defaultFrontendSettingsURL
	}

	parsed, err := url.Parse(target)
	if err != nil {
		return defaultFrontendSettingsURL + "?status=connected"
	}

	q := parsed.Query()
	q.Set("status", "connected")
	parsed.RawQuery = q.Encode()
	return parsed.String()
}
