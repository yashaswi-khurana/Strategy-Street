package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// HTTPEvaluator calls the Python engine's /paper/evaluate endpoint.
type HTTPEvaluator struct {
	BaseURL string
	Client  *http.Client
}

// NewHTTPEvaluator constructs an HTTPEvaluator for baseURL.
func NewHTTPEvaluator(baseURL string) *HTTPEvaluator {
	return &HTTPEvaluator{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Client:  &http.Client{Timeout: 10 * time.Second},
	}
}

func (e *HTTPEvaluator) EvaluateBar(ctx context.Context, req EvaluateRequest) (Decision, error) {
	if e.BaseURL == "" {
		return Decision{}, fmt.Errorf("engine: evaluator base URL is required")
	}
	body, err := json.Marshal(req)
	if err != nil {
		return Decision{}, fmt.Errorf("engine: marshal evaluate request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, e.BaseURL+"/paper/evaluate", bytes.NewReader(body))
	if err != nil {
		return Decision{}, fmt.Errorf("engine: build evaluate request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	client := e.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return Decision{}, fmt.Errorf("engine: evaluate request: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Decision{}, fmt.Errorf("engine: read evaluate response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return Decision{}, fmt.Errorf("engine: evaluate status %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var dec Decision
	if err := json.Unmarshal(raw, &dec); err != nil {
		return Decision{}, fmt.Errorf("engine: decode evaluate response: %w", err)
	}
	return dec, nil
}
