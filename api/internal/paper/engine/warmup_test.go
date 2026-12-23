package engine

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/store/candles"
	paperstore "github.com/strategy-street/api/internal/store/paper"
	"github.com/strategy-street/api/internal/store/paperledger"
)

func warmupBar(i int, base time.Time) candles.Candle {
	o, _ := candles.Float64ToNumeric(100 + float64(i))
	h, _ := candles.Float64ToNumeric(101 + float64(i))
	l, _ := candles.Float64ToNumeric(99 + float64(i))
	c, _ := candles.Float64ToNumeric(100.5 + float64(i))
	return candles.Candle{
		StockID:    1,
		BucketTime: base.Add(time.Duration(i) * time.Minute),
		Open:       o, High: h, Low: l, Close: c,
		Volume: 100,
	}
}

func TestLoadWarmup_UsesLoaderWhenDBIsShort(t *testing.T) {
	base := time.Date(2026, 12, 23, 3, 45, 0, 0, time.UTC)
	mem := candles.NewMemoryStore()
	require.NoError(t, mem.UpsertBatch(context.Background(), candles.Timeframe1m, []candles.Candle{warmupBar(0, base)}))

	loaderCalls := 0
	eng := NewPaperEngine(Config{
		Candles:    mem,
		WarmupBars: 5,
		WarmupLoader: func(_ context.Context, stockID int, _ string, tf candles.Timeframe, _, _ time.Time) ([]candles.Candle, error) {
			loaderCalls++
			require.Equal(t, 1, stockID)
			require.Equal(t, candles.Timeframe1m, tf)
			bars := make([]candles.Candle, 6)
			for i := range bars {
				bars[i] = warmupBar(i, base)
			}
			return bars, nil
		},
	})
	w := &deploymentWorker{
		eng:    eng,
		rt:     paperledger.ActiveDeploymentRuntime{Deployment: paperstore.Deployment{ID: "dep-1", StockID: 1, Symbol: "TCS", Timeframe: "1m"}},
		wallet: paperstore.Wallet{DeploymentID: "dep-1", Cash: 100000, Equity: 100000},
	}

	require.NoError(t, w.loadWarmup(context.Background()))
	require.Equal(t, 1, loaderCalls)
	require.True(t, w.warmedUp)
	require.Len(t, w.bars, 6)
}
