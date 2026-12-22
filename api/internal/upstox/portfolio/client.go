package portfolio

import (
	"context"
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
	defaultBaseURL = "https://api.upstox.com"
	holdingsPath   = "/v2/portfolio/long-term-holdings"
	ohlcPath       = "/v3/market-quote/ohlc"
	maxQuoteKeys   = 500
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

type ohlcEntry struct {
	InstrumentToken string `json:"instrument_token"`
	LastPrice       float64 `json:"last_price"`
	LiveOHLC        *struct {
		Close float64 `json:"close"`
	} `json:"live_ohlc"`
	PrevOHLC *struct {
		Close float64 `json:"close"`
	} `json:"prev_ohlc"`
}

type ohlcResponse struct {
	Status string               `json:"status"`
	Data   map[string]ohlcEntry `json:"data"`
}

// FetchQuotes returns the latest day's close (or last price) per instrument key.
func (c *Client) FetchQuotes(ctx context.Context, instrumentKeys []string) (map[string]float64, error) {
	if c == nil || c.tokens == nil {
		return nil, ErrNotConfigured
	}
	if len(instrumentKeys) == 0 {
		return map[string]float64{}, nil
	}
	if len(instrumentKeys) > maxQuoteKeys {
		instrumentKeys = instrumentKeys[:maxQuoteKeys]
	}
	token, err := c.tokens.Token(ctx)
	if err != nil || strings.TrimSpace(token) == "" {
		return nil, fmt.Errorf("%w: %v", ErrUnauthorized, err)
	}

	params := url.Values{}
	params.Set("instrument_key", strings.Join(instrumentKeys, ","))
	params.Set("interval", "1d")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+ohlcPath+"?"+params.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("build quotes request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch upstox quotes: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return nil, ErrUnauthorized
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch upstox quotes: status %d", resp.StatusCode)
	}

	var parsed ohlcResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBodyBytes)).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("decode upstox quotes: %w", err)
	}
	if parsed.Status != "" && parsed.Status != "success" {
		return nil, fmt.Errorf("fetch upstox quotes: status %q", parsed.Status)
	}
	out := make(map[string]float64, len(parsed.Data))
	for _, entry := range parsed.Data {
		if entry.InstrumentToken == "" {
			continue
		}
		price := entry.LastPrice
		if entry.LiveOHLC != nil && entry.LiveOHLC.Close > 0 {
			price = entry.LiveOHLC.Close
		} else if entry.PrevOHLC != nil && entry.PrevOHLC.Close > 0 && price <= 0 {
			price = entry.PrevOHLC.Close
		}
		if price > 0 {
			out[entry.InstrumentToken] = price
		}
	}
	return out, nil
}
