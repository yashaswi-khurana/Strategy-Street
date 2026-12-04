package backtest

import (
	"errors"
	"testing"
)

func floatPtr(v float64) *float64 { return &v }
func intPtr(v int) *int           { return &v }

func TestNormalizePortfolioParams(t *testing.T) {
	tests := []struct {
		name    string
		input   PortfolioParams
		want    map[string]any
		wantErr bool
	}{
		{
			name:  "empty keeps legacy fan-out",
			input: PortfolioParams{},
			want:  map[string]any{},
		},
		{
			name: "valid intraday portfolio",
			input: PortfolioParams{
				Mode:         "intraday",
				Capital:      floatPtr(10000),
				MaxPositions: intPtr(5),
				Allocation:   "confidence",
			},
			want: map[string]any{
				"portfolio_mode": "intraday",
				"capital":        float64(10000),
				"max_positions":  5,
				"allocation":     "confidence",
			},
		},
		{
			name:    "invalid mode",
			input:   PortfolioParams{Mode: "swing"},
			wantErr: true,
		},
		{
			name:    "non-positive capital",
			input:   PortfolioParams{Mode: "long_term", Capital: floatPtr(0)},
			wantErr: true,
		},
		{
			name:    "zero positions",
			input:   PortfolioParams{Mode: "intraday", MaxPositions: intPtr(0)},
			wantErr: true,
		},
		{
			name:    "invalid allocation",
			input:   PortfolioParams{Mode: "intraday", Allocation: "random"},
			wantErr: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := NormalizePortfolioParams(test.input)
			if test.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %v", got)
				}
				if !errors.Is(err, ErrInvalidRequest) {
					t.Fatalf("expected ErrInvalidRequest, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(got) != len(test.want) {
				t.Fatalf("got %v, want %v", got, test.want)
			}
			for key, want := range test.want {
				if got[key] != want {
					t.Fatalf("key %s: got %v, want %v", key, got[key], want)
				}
			}
		})
	}
}
