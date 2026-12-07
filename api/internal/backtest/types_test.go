package backtest

import (
	"errors"
	"testing"
)

func TestNormalizeEngine(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", EngineDefault},
		{"default", EngineDefault},
		{"bar-by-bar", EngineBarByBar},
		{"backtrader", EngineBacktrader},
		{"zipline", EngineZipline},
		{"ZIPLINE", EngineZipline},
	}
	for _, tc := range cases {
		got, err := NormalizeEngine(tc.in)
		if err != nil {
			t.Fatalf("NormalizeEngine(%q) error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("NormalizeEngine(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	if _, err := NormalizeEngine("quantopian"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest for unknown engine, got %v", err)
	}
}
