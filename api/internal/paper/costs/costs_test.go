package costs_test

import (
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/paper/costs"
)

func TestParticipationCap_MatchesSS016(t *testing.T) {
	cap10 := decimal.RequireFromString("0.10")

	q, err := costs.ApplyParticipationCap(100, 200, cap10)
	require.NoError(t, err)
	require.Equal(t, 20, q)

	q2, err := costs.ApplyParticipationCap(15, 200, cap10)
	require.NoError(t, err)
	require.Equal(t, 15, q2)

	q3, err := costs.ApplyParticipationCap(10, 5, cap10)
	require.NoError(t, err)
	require.Equal(t, 0, q3)
}

func TestSlippage_FillPriceAndTickRounding(t *testing.T) {
	tick := decimal.RequireFromString("0.05")
	ref := decimal.RequireFromString("100.00")

	// 1 tick adverse slippage
	buyP, err := costs.FillPrice(costs.SideBuy, ref, tick, costs.FixedTicksSlippage{Ticks: 1})
	require.NoError(t, err)
	require.True(t, buyP.Equal(decimal.RequireFromString("100.05")), "got %s", buyP)

	sellP, err := costs.FillPrice(costs.SideSell, ref, tick, costs.FixedTicksSlippage{Ticks: 1})
	require.NoError(t, err)
	require.True(t, sellP.Equal(decimal.RequireFromString("99.95")), "got %s", sellP)

	// 5 bps percent slippage on 100.00 -> 0.05 -> 1 tick
	bps5 := costs.PercentSlippage{Rate: decimal.RequireFromString("0.0005")}
	buyBps, err := costs.FillPrice(costs.SideBuy, ref, tick, bps5)
	require.NoError(t, err)
	require.True(t, buyBps.Equal(decimal.RequireFromString("100.05")), "got %s", buyBps)
}

func TestChargesFor_MatchesSS016(t *testing.T) {
	turnover := decimal.RequireFromString("100000.00")

	buyIntraday, err := costs.ChargesFor(costs.SideBuy, costs.SegmentIntraday, turnover, nil)
	require.NoError(t, err)
	// Brokerage: min(100000 * 0.0003 = 30, 20) = 20.00
	// STT buy intraday: 0.00
	// Exchange: 100000 * 0.0000297 = 2.97
	// SEBI: 100000 * (10 / 10_000_000) = 0.10
	// Stamp buy intraday: 100000 * 0.00003 = 3.00
	// GST: 0.18 * (20 + 2.97 + 0.10) = 0.18 * 23.07 = 4.1526 -> 4.15
	// Total = 20 + 0 + 2.97 + 0.10 + 3.00 + 4.15 = 30.22
	require.Equal(t, "20.00", buyIntraday.Brokerage.StringFixed(2))
	require.Equal(t, "0.00", buyIntraday.STT.StringFixed(2))
	require.Equal(t, "2.97", buyIntraday.Exchange.StringFixed(2))
	require.Equal(t, "0.10", buyIntraday.SEBI.StringFixed(2))
	require.Equal(t, "3.00", buyIntraday.Stamp.StringFixed(2))
	require.Equal(t, "4.15", buyIntraday.GST.StringFixed(2))
	require.Equal(t, "30.22", buyIntraday.Total().StringFixed(2))

	sellIntraday, err := costs.ChargesFor(costs.SideSell, costs.SegmentIntraday, turnover, nil)
	require.NoError(t, err)
	// STT sell intraday: 100000 * 0.00025 = 25.00; Stamp sell: 0.00 -> Total = 20 + 25 + 2.97 + 0.10 + 0 + 4.15 = 52.22
	require.Equal(t, "25.00", sellIntraday.STT.StringFixed(2))
	require.Equal(t, "52.22", sellIntraday.Total().StringFixed(2))
}
