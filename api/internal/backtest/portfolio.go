package backtest

import (
	"fmt"
	"strings"
)

// PortfolioParams are the optional SS-048 run-level portfolio controls. They
// are merged into the job params so the engine can run a shared-cash backtest
// instead of treating each stock as an independent allocation.
type PortfolioParams struct {
	Mode         string   `json:"mode,omitempty"`
	Capital      *float64 `json:"capital,omitempty"`
	MaxPositions *int     `json:"max_positions,omitempty"`
	Allocation   string   `json:"allocation,omitempty"`
}

// NormalizePortfolioParams validates portfolio controls and returns the
// engine param keys. An empty mode means "single-stock fan-out" (legacy).
func NormalizePortfolioParams(p PortfolioParams) (map[string]any, error) {
	params := make(map[string]any, 4)

	if raw := strings.ToLower(strings.TrimSpace(p.Mode)); raw != "" {
		switch raw {
		case "intraday", "long_term":
			params["portfolio_mode"] = raw
		default:
			return nil, fmt.Errorf("%w: mode must be intraday or long_term", ErrInvalidRequest)
		}
	}
	if p.Capital != nil {
		if *p.Capital <= 0 {
			return nil, fmt.Errorf("%w: capital must be positive", ErrInvalidRequest)
		}
		params["capital"] = *p.Capital
	}
	if p.MaxPositions != nil {
		if *p.MaxPositions < 1 {
			return nil, fmt.Errorf("%w: max_positions must be >= 1", ErrInvalidRequest)
		}
		params["max_positions"] = *p.MaxPositions
	}
	if raw := strings.ToLower(strings.TrimSpace(p.Allocation)); raw != "" {
		switch raw {
		case "equal", "volatility", "confidence":
			params["allocation"] = raw
		default:
			return nil, fmt.Errorf(
				"%w: allocation must be equal, volatility or confidence",
				ErrInvalidRequest,
			)
		}
	}
	return params, nil
}
