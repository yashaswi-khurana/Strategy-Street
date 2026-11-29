package scoring_test

import (
	"math"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/analytics/scoring"
)

func TestScoreSectors_FiveSectorSyntheticAndHandComputed(t *testing.T) {
	cfg := scoring.DefaultConfig()
	inputs := []scoring.SectorInput{
		{SectorID: 1, AvgWinRatePct: 70, MedianSharpe: 2.2, AvgProfitFactor: 2.4, AvgMaxDrawdownPct: 5, TotalTrades: 100, AdequateStockCount: 3, TotalStockCount: 3},
		{SectorID: 2, AvgWinRatePct: 60, MedianSharpe: 1.5, AvgProfitFactor: 1.8, AvgMaxDrawdownPct: 10, TotalTrades: 80, AdequateStockCount: 3, TotalStockCount: 3},
		{SectorID: 3, AvgWinRatePct: 50, MedianSharpe: 1.0, AvgProfitFactor: 1.4, AvgMaxDrawdownPct: 15, TotalTrades: 60, AdequateStockCount: 3, TotalStockCount: 3},
		{SectorID: 4, AvgWinRatePct: 45, MedianSharpe: 0.6, AvgProfitFactor: 1.1, AvgMaxDrawdownPct: 20, TotalTrades: 50, AdequateStockCount: 3, TotalStockCount: 3},
		{SectorID: 5, AvgWinRatePct: 35, MedianSharpe: 0.1, AvgProfitFactor: 0.8, AvgMaxDrawdownPct: 30, TotalTrades: 40, AdequateStockCount: 3, TotalStockCount: 3},
	}

	res, meta := scoring.ScoreSectors(inputs, cfg)
	require.Equal(t, "run_winsorised_p5_p95", meta.Normalisation)
	require.Len(t, res, 5)

	// Sector 1 has highest win rate, sharpe, PF, and lowest drawdown -> Rank 1
	require.Equal(t, int64(1), res[0].SectorID)
	require.Equal(t, 1, res[0].Rank)
	require.Equal(t, int64(5), res[4].SectorID)
	require.Equal(t, 5, res[4].Rank)

	// Verify hand-computed bounds & breakdown sum for all 5 sectors
	// With 5 sorted values, p5 = 0.2*x1 + 0.8*x0, p95 = 0.8*x4 + 0.2*x3
	// For Sector 1 (max): all positive norms = 100, drawdown norm = 0 -> 0.35*100 + 0.35*100 + 0.30*100 - 0 = 100.00
	require.InDelta(t, 100.00, res[0].CompositeScore, 0.01)

	for _, r := range res {
		raw := r.Breakdown.WinRateComponent + r.Breakdown.SharpeComponent + r.Breakdown.PFComponent - r.Breakdown.DrawdownPenalty
		expected := math.Max(0, math.Min(100, raw))
		require.InDelta(t, expected, r.CompositeScore, 1e-9)
	}
}

func TestScoreSectors_InsufficientDataCannotOutrankAdequate(t *testing.T) {
	cfg := scoring.DefaultConfig()
	inputs := []scoring.SectorInput{
		{SectorID: 10, AvgWinRatePct: 100, MedianSharpe: 10, AvgProfitFactor: 10, AvgMaxDrawdownPct: 0, TotalTrades: 1, AdequateStockCount: 0, TotalStockCount: 1},
		{SectorID: 20, AvgWinRatePct: 55, MedianSharpe: 1.2, AvgProfitFactor: 1.5, AvgMaxDrawdownPct: 12, TotalTrades: 50, AdequateStockCount: 2, TotalStockCount: 2},
	}

	res, _ := scoring.ScoreSectors(inputs, cfg)
	require.Len(t, res, 2)
	require.Equal(t, int64(20), res[0].SectorID)
	require.False(t, res[0].InsufficientData)
	require.Equal(t, int64(10), res[1].SectorID)
	require.True(t, res[1].InsufficientData)
}

func TestScoreSectors_PropertyBoundsMonotonicityDeterminism(t *testing.T) {
	cfg := scoring.DefaultConfig()
	rng := rand.New(rand.NewSource(42))

	// 1,000 random metric sets -> all scores in [0, 100] and deterministic
	for trial := 0; trial < 1000; trial++ {
		n := 2 + rng.Intn(10)
		inputs := make([]scoring.SectorInput, n)
		for i := 0; i < n; i++ {
			inputs[i] = scoring.SectorInput{
				SectorID:           int64(i + 1),
				AvgWinRatePct:      rng.Float64() * 100,
				MedianSharpe:       rng.Float64()*6 - 2,
				AvgProfitFactor:    rng.Float64() * 5,
				AvgMaxDrawdownPct:  rng.Float64() * 60,
				TotalTrades:        20 + rng.Intn(200),
				AdequateStockCount: 1 + rng.Intn(10),
				TotalStockCount:    1 + rng.Intn(10),
			}
		}

		res1, meta1 := scoring.ScoreSectors(inputs, cfg)
		res2, meta2 := scoring.ScoreSectors(inputs, cfg)
		require.Equal(t, meta1, meta2)
		require.Equal(t, res1, res2)

		for _, r := range res1 {
			require.GreaterOrEqual(t, r.CompositeScore, 0.0)
			require.LessOrEqual(t, r.CompositeScore, 100.0)
		}
	}

	// Monotonicity: increasing win rate on one sector (with < 5 sectors using fixed global bounds)
	// yields a >= score.
	base := []scoring.SectorInput{
		{SectorID: 1, AvgWinRatePct: 40, MedianSharpe: 1.0, AvgProfitFactor: 1.5, AvgMaxDrawdownPct: 10, TotalTrades: 40, AdequateStockCount: 2},
		{SectorID: 2, AvgWinRatePct: 50, MedianSharpe: 1.0, AvgProfitFactor: 1.5, AvgMaxDrawdownPct: 10, TotalTrades: 40, AdequateStockCount: 2},
	}
	rBase, _ := scoring.ScoreSectors(base, cfg)
	improved := []scoring.SectorInput{
		{SectorID: 1, AvgWinRatePct: 65, MedianSharpe: 1.0, AvgProfitFactor: 1.5, AvgMaxDrawdownPct: 10, TotalTrades: 40, AdequateStockCount: 2},
		{SectorID: 2, AvgWinRatePct: 50, MedianSharpe: 1.0, AvgProfitFactor: 1.5, AvgMaxDrawdownPct: 10, TotalTrades: 40, AdequateStockCount: 2},
	}
	rImp, _ := scoring.ScoreSectors(improved, cfg)

	findScore := func(list []scoring.SectorResult, id int64) float64 {
		for _, item := range list {
			if item.SectorID == id {
				return item.CompositeScore
			}
		}
		return -1
	}
	require.GreaterOrEqual(t, findScore(rImp, 1), findScore(rBase, 1))
}
