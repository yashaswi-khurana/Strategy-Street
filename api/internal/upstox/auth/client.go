package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultBaseURL     = "https://api.upstox.com"
	defaultHTTPTimeout = 10 * time.Second
	maxResponseBytes   = 1 << 20 // 1 MiB cap to prevent unbounded body reads
	dialogPath         = "/v2/login/authorization/dialog"
	tokenPath          = "/v2/login/authorization/token"
)

// Config holds Upstox OAuth2 client settings.
type Config struct {
	ClientID     string
	ClientSecret string
	RedirectURI  string
	BaseURL      string
	HTTPClient   *http.Client
}

// Client handles Upstox OAuth2 authorization URL construction and code exchange.
type Client struct {
	clientID     string
	clientSecret string
	redirectURI  string
	baseURL      string
	httpClient   *http.Client
	now          func() time.Time
}

// NewClient validates cfg and returns an OAuth2 Client with safe defaults.
func NewClient(cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.ClientID) == "" {
		return nil, errors.New("upstox client_id is required")
	}
	if strings.TrimSpace(cfg.ClientSecret) == "" {
		return nil, errors.New("upstox client_secret is required")
	}
	if strings.TrimSpace(cfg.RedirectURI) == "" {
		return nil, errors.New("upstox redirect_uri is required")
	}

	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid upstox base_url %q", cfg.BaseURL)
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}

	return &Client{
		clientID:     cfg.ClientID,
		clientSecret: cfg.ClientSecret,
		redirectURI:  cfg.RedirectURI,
		baseURL:      baseURL,
		httpClient:   httpClient,
		now:          time.Now,
	}, nil
}

// URL builds the Upstox OAuth2 authorization dialog URL.
func (c *Client) URL() string {
	params := url.Values{}
	params.Set("response_type", "code")
	params.Set("client_id", c.clientID)
	params.Set("redirect_uri", c.redirectURI)
	return c.baseURL + dialogPath + "?" + params.Encode()
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	UserID      string `json:"user_id"`
	Status      string `json:"status"`
}

type jwtClaims struct {
	Exp *int64 `json:"exp"`
	Sub string `json:"sub"`
}

// Exchange exchanges an authorization code for a Token and derives ExpiresAt from the JWT exp claim.
func (c *Client) Exchange(ctx context.Context, code string) (Token, error) {
	if strings.TrimSpace(code) == "" {
		return Token{}, errors.New("authorization code is required")
	}

	form := url.Values{}
	form.Set("code", code)
	form.Set("client_id", c.clientID)
	form.Set("client_secret", c.clientSecret)
	form.Set("redirect_uri", c.redirectURI)
	form.Set("grant_type", "authorization_code")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+tokenPath, strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, fmt.Errorf("build token exchange request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return Token{}, fmt.Errorf("execute token exchange request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return Token{}, fmt.Errorf("read token exchange response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return Token{}, fmt.Errorf("upstox token exchange failed with status %d", resp.StatusCode)
	}

	var payload tokenResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return Token{}, fmt.Errorf("decode token exchange response: %w", err)
	}

	if payload.Status == "error" {
		return Token{}, errors.New("upstox token exchange returned error status")
	}
	if strings.TrimSpace(payload.AccessToken) == "" {
		return Token{}, errors.New("upstox token exchange response missing access_token")
	}

	expiresAt, sub, err := parseJWTExpiry(payload.AccessToken)
	if err != nil {
		return Token{}, fmt.Errorf("parse access token claims: %w", err)
	}

	userID := strings.TrimSpace(payload.UserID)
	if userID == "" {
		userID = strings.TrimSpace(sub)
	}
	if userID == "" {
		return Token{}, errors.New("upstox token exchange response missing user_id")
	}

	return Token{
		AccessToken: payload.AccessToken,
		UserID:      userID,
		IssuedAt:    c.now().UTC(),
		ExpiresAt:   expiresAt,
	}, nil
}

func parseJWTExpiry(token string) (time.Time, string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}, "", errors.New("invalid JWT format: expected 3 segments")
	}

	rawClaims, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, "", fmt.Errorf("decode JWT payload: %w", err)
	}

	var claims jwtClaims
	if err := json.Unmarshal(rawClaims, &claims); err != nil {
		return time.Time{}, "", fmt.Errorf("unmarshal JWT claims: %w", err)
	}

	if claims.Exp == nil || *claims.Exp <= 0 {
		return time.Time{}, "", errors.New("JWT missing valid positive exp claim")
	}

	return time.Unix(*claims.Exp, 0).UTC(), claims.Sub, nil
}
