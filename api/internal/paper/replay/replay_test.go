package replay_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/paper/engine"
	"github.com/strategy-street/api/internal/paper/replay"
	"github.com/strategy-street/api/internal/paper/sizing"
)

func buildScenario(scenario string) (
	depID, day, symbol string,
	stockID int64,
	tf string,
	cap float64,
	mode sizing.Mode,
	val float64,
	levers replay.Levers,
	bars []replay.FixtureBar,
	decisions []engine.Decision,
) {
	base := time.Date(2026, 11, 2, 9, 15, 0, 0, time.UTC)
	levers = replay.Levers{
		StrategySourceRef: "strat-ref-v1",
		ASTHash:           "ast-hash-v1",
		CostConfigVersion: "v1",
		SlippageConfig:    json.RawMessage(`{"mode":"bps","bps":5}`),
		RiskConfig:        json.RawMessage(`{"max_daily_loss_pct":3,"max_position_value_pct":100,"max_open_positions":5}`),
		RulesVersion:      "1.0.0",
	}

	switch scenario {
	case "winner_day":
		depID = "11111111-1111-1111-1111-111111111111"
		bars = []replay.FixtureBar{
			{StockID: 1, Timeframe: "1m", BucketTime: base, Open: 100, High: 101, Low: 99, Close: 100, Volume: 10000},
			{StockID: 1, Timeframe: "1m", BucketTime: base.Add(time.Minute), Open: 101, High: 103, Low: 100, Close: 102, Volume: 10000},
			{StockID: 1, Timeframe: "1m", BucketTime: base.Add(2 * time.Minute), Open: 103, High: 108, Low: 102, Close: 107, Volume: 10000},
			{StockID: 1, Timeframe: "1m", BucketTime: base.Add(3 * time.Minute), Open: 107, High: 112, Low: 106, Close: 110, Volume: 10000},
		}
		decisions = []engine.Decision{{Signal: 1}, {Signal: 0}, {Signal: 0}, {Signal: -1}}
		return depID, "2026-11-02", "RELIANCE", 1, "1m", 100000, sizing.ModeFixedQty, 100, levers, bars, decisions

	case "loser_day":
		depID = "22222222-2222-2222-2222-222222222222"
		bars = []replay.FixtureBar{
			{StockID: 1, Timeframe: "1m", BucketTime: base, Open: 100, High: 101, Low: 99, Close: 100, Volume: 10000},
			{StockID: 1, Timeframe: "1m", BucketTime: base.Add(time.Minute), Open: 99, High: 100, Low: 98, Close: 98, Volume: 10000},
			{StockID: 1, Timeframe: "1m", BucketTime: base.Add(2 * time.Minute), Open: 98, High: 99, Low: 96, Close: 96, Volume: 10000},
			{StockID: 1, Timeframe: "1m", BucketTime: base.Add(3 * time.Minute), Open: 96, High: 97, Low: 94, Close: 95, Volume: 10000},
		}
		decisions = []engine.Decision{{Signal: 1}, {Signal: 0}, {Signal: 0}, {Signal: -1}}
		return depID, "2026-11-02", "RELIANCE", 1, "1m", 100000, sizing.ModeFixedQty, 100, levers, bars, decisions

	default: // kill_switch_day
		depID = "33333333-3333-3333-3333-333333333333"
		bars = []replay.FixtureBar{
			{StockID: 1, Timeframe: "1m", BucketTime: base, Open: 100, High: 101, Low: 99, Close: 100, Volume: 100000},
			{StockID: 1, Timeframe: "1m", BucketTime: base.Add(time.Minute), Open: 99, High: 99, Low: 91, Close: 92, Volume: 100000},
			{StockID: 1, Timeframe: "1m", BucketTime: base.Add(2 * time.Minute), Open: 92, High: 95, Low: 91, Close: 94, Volume: 100000},
		}
		decisions = []engine.Decision{{Signal: 1}, {Signal: 0}, {Signal: 1}}
		return depID, "2026-11-02", "RELIANCE", 1, "1m", 100000, sizing.ModeFixedQty, 500, levers, bars, decisions
	}
}

func TestGoldenFixtures_ReplayZeroDiff(t *testing.T) {
	ctx := context.Background()
	scenarios := []string{"winner_day", "loser_day", "kill_switch_day"}

	for _, sc := range scenarios {
		t.Run(sc, func(t *testing.T) {
			path := filepath.Join("testdata", sc+".json")
			if os.Getenv("UPDATE_GOLDEN") == "1" {
				depID, day, sym, sid, tf, cap, mode, val, levers, bars, decs := buildScenario(sc)
				fix, err := replay.Record(ctx, sc, depID, day, sym, sid, tf, cap, mode, val, levers, bars, decs)
				require.NoError(t, err)
				require.NoError(t, replay.SaveFixture(path, fix))
			}

			fix, err := replay.LoadFixture(path)
			require.NoError(t, err)
			require.NotEmpty(t, fix.Expected.Trades)

			diff, err := replay.Replay(ctx, fix, fix.Levers)
			require.NoError(t, err)
			require.True(t, diff.Match, "expected zero diff for %s, got %+v", sc, diff)
			require.Equal(t, "0.00", diff.WalletDelta)
			require.Equal(t, "0.00", diff.ChargesDelta)
		})
	}
}

func TestReplay_NegativePerturbedPriceAndLeverMismatch(t *testing.T) {
	ctx := context.Background()
	fix, err := replay.LoadFixture(filepath.Join("testdata", "winner_day.json"))
	require.NoError(t, err)

	// 1. Lever mismatch refused with ErrLeverMismatch
	badLevers := fix.Levers
	badLevers.CostConfigVersion = "v2"
	_, err = replay.Replay(ctx, fix, badLevers)
	require.ErrorIs(t, err, replay.ErrLeverMismatch)

	// 2. Perturbing a single bar price causes structural diff with FirstDivergentSeq
	perturbed := fix
	perturbed.Bars = append([]replay.FixtureBar(nil), fix.Bars...)
	perturbed.Bars[3].Close += 1.50
	perturbed.Levers.BarListHash = replay.ComputeBarListHash(perturbed.Bars)

	diff, err := replay.Replay(ctx, perturbed, perturbed.Levers)
	require.NoError(t, err)
	require.False(t, diff.Match)
	require.NotEqual(t, "0.00", diff.WalletDelta)
	require.Greater(t, diff.FirstDivergentSeq, int64(0))
	require.NotNil(t, diff.DivergentBar)
}
