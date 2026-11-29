package replay

import (
	"fmt"

	"github.com/shopspring/decimal"

	"github.com/strategy-street/api/internal/store/paperledger"
)

// ChangedTrade captures a trade present at the same index with differing decimal fields.
type ChangedTrade struct {
	Index    int          `json:"index"`
	Expected FixtureTrade `json:"expected"`
	Actual   FixtureTrade `json:"actual"`
}

// DiffResult reports structural differences between expected and actual replay snapshots.
type DiffResult struct {
	Match             bool                     `json:"match"`
	AddedTrades       []FixtureTrade           `json:"added_trades,omitempty"`
	RemovedTrades     []FixtureTrade           `json:"removed_trades,omitempty"`
	ChangedTrades     []ChangedTrade           `json:"changed_trades,omitempty"`
	WalletDelta       string                   `json:"wallet_delta"`
	ChargesDelta      string                   `json:"charges_delta"`
	FirstDivergentSeq int64                    `json:"first_divergent_seq,omitempty"`
	DivergentBar      *FixtureBar              `json:"divergent_bar,omitempty"`
	ExpectedEvent     *paperledger.LedgerEvent `json:"expected_event,omitempty"`
	ActualEvent       *paperledger.LedgerEvent `json:"actual_event,omitempty"`
}

// DiffLedgers compares expected and actual snapshots using exact decimal string comparison.
func DiffLedgers(expected, actual Snapshot, bars []FixtureBar) DiffResult {
	res := DiffResult{
		Match:        true,
		WalletDelta:  "0.00",
		ChargesDelta: "0.00",
	}

	minTrades := len(expected.Trades)
	if len(actual.Trades) < minTrades {
		minTrades = len(actual.Trades)
	}
	for i := 0; i < minTrades; i++ {
		if expected.Trades[i] != actual.Trades[i] {
			res.Match = false
			res.ChangedTrades = append(res.ChangedTrades, ChangedTrade{
				Index:    i,
				Expected: expected.Trades[i],
				Actual:   actual.Trades[i],
			})
		}
	}
	if len(actual.Trades) > minTrades {
		res.Match = false
		res.AddedTrades = append(res.AddedTrades, actual.Trades[minTrades:]...)
	}
	if len(expected.Trades) > minTrades {
		res.Match = false
		res.RemovedTrades = append(res.RemovedTrades, expected.Trades[minTrades:]...)
	}

	expEq, _ := decimal.NewFromString(expected.FinalEquity)
	actEq, _ := decimal.NewFromString(actual.FinalEquity)
	wDelta := actEq.Sub(expEq)
	res.WalletDelta = wDelta.StringFixed(2)
	if !wDelta.IsZero() {
		res.Match = false
	}

	expCh, _ := decimal.NewFromString(expected.TotalCharges)
	actCh, _ := decimal.NewFromString(actual.TotalCharges)
	cDelta := actCh.Sub(expCh)
	res.ChargesDelta = cDelta.StringFixed(2)
	if !cDelta.IsZero() {
		res.Match = false
	}

	// Find first divergent ledger seq and attach both events + triggering bar for diagnostics.
	maxEv := len(expected.Events)
	if len(actual.Events) > maxEv {
		maxEv = len(actual.Events)
	}
	for i := 0; i < maxEv; i++ {
		var expEv, actEv *paperledger.LedgerEvent
		if i < len(expected.Events) {
			expEv = &expected.Events[i]
		}
		if i < len(actual.Events) {
			actEv = &actual.Events[i]
		}
		if expEv == nil || actEv == nil || expEv.EventHash != actEv.EventHash {
			res.Match = false
			seq := int64(i + 1)
			if expEv != nil {
				seq = expEv.Seq
			} else if actEv != nil {
				seq = actEv.Seq
			}
			res.FirstDivergentSeq = seq
			res.ExpectedEvent = expEv
			res.ActualEvent = actEv
			var btNano int64
			if expEv != nil {
				btNano = expEv.BucketTime.UTC().UnixNano()
			} else if actEv != nil {
				btNano = actEv.BucketTime.UTC().UnixNano()
			}
			for j := range bars {
				if bars[j].BucketTime.UTC().UnixNano() == btNano {
					b := bars[j]
					res.DivergentBar = &b
					break
				}
			}
			break
		}
	}

	if expected.LedgerHash != actual.LedgerHash {
		res.Match = false
	}
	return res
}

func formatMoney(v float64) string {
	return decimal.NewFromFloat(v).StringFixed(2)
}

func formatPrice(v float64) string {
	return fmt.Sprintf("%.4f", v)
}
