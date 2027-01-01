package main

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/store/candles"
)

func TestGenerateDeterministicBarsReproducible(t *testing.T) {
	start := time.Date(2025, 11, 3, 0, 0, 0, 0, candles.LocationIST)
	end := time.Date(2025, 11, 7, 0, 0, 0, 0, candles.LocationIST)
	holidays := map[string]bool{"2025-11-05": true}

	b1 := generateDeterministicBars(1, start, end, holidays)
	b2 := generateDeterministicBars(1, start, end, holidays)

	// 4 trading days (Mon, Tue, Thu, Fri) * 375 1m bars = 1500
	require.Len(t, b1, 1500)
	require.Equal(t, b1, b2)
}

func TestSeedVWAPCrossoverMatchesEngineExample(t *testing.T) {
	example, err := os.ReadFile("../../../engine/examples/vwap_crossover_intraday.py")
	require.NoError(t, err)
	require.Equal(t, string(example), vwapCrossoverIntradayCode)
}

func TestSeedBollingerSqueezeMatchesEngineExample(t *testing.T) {
	example, err := os.ReadFile("../../../engine/examples/bollinger_squeeze_intraday.py")
	require.NoError(t, err)
	require.Equal(t, string(example), bollingerSqueezeIntradayCode)
}
