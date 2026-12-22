package portfolio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	defaultBaseURL = "https://api.upstox.com"
	holdingsPath   = "/v2/portfolio/long-term-holdings"
	maxBodyBytes   = 1 << 20
)

var (
	// ErrUnauthorized indicates Upstox rejected the access token (HTTP 401) or token retrieval failed.
	ErrUnauthorized = errors.New("upstox portfolio: unauthorized")
	// ErrNotConfigured indicates portfolio access is unavailable (no token provider).
	ErrNotConfigured = errors.New("upstox portfolio: not configured")
)

// TokenProvider returns a valid Upstox access token.
type TokenProvider interface {
	Token(ctx context.Context) (string, error)
}

// Holding is one long-term holding returned by Upstox.
type Holding struct {
	Symbol        string  `json:"trading_symbol"`
	CompanyName   string  `json:"company_name"`
	Quantity      float64 `json:"quantity"`
	AveragePrice  float64 `json:"average_price"`
	LastPrice     float64 `json:"last_price"`
	InstrumentKey string  `json:"instrument_token"`
}

// Client fetches holdings from the Upstox Portfolio API.
type Client struct {
	baseURL    string
	tokens     TokenProvider
	httpClient *http.Client
}

// NewClient constructs a Client. baseURL and httpClient default when empty/nil.
func NewClient(tokens TokenProvider, baseURL string, httpClient *http.Client) *Client {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &Client{baseURL: baseURL, tokens: tokens, httpClient: httpClient}
}

type holdingsResponse struct {
	Status string    `json:"status"`
	Data   []Holding `json:"data"`
}

// FetchHoldings calls GET /v2/portfolio/long-term-holdings with the current access token.
func (c *Client) FetchHoldings(ctx context.Context) ([]Holding, error) {
	if c == nil || c.tokens == nil {
		return nil, ErrNotConfigured
	}
	token, err := c.tokens.Token(ctx)
	if err != nil || strings.TrimSpace(token) == "" {
		return nil, fmt.Errorf("%w: %v", ErrUnauthorized, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+holdingsPath, nil)
	if err != nil {
		return nil, fmt.Errorf("build holdings request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch upstox holdings: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return nil, ErrUnauthorized
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch upstox holdings: status %d", resp.StatusCode)
	}

	var parsed holdingsResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBodyBytes)).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("decode upstox holdings: %w", err)
	}
	if parsed.Status != "" && parsed.Status != "success" {
		return nil, fmt.Errorf("fetch upstox holdings: status %q", parsed.Status)
	}
	return parsed.Data, nil
}
