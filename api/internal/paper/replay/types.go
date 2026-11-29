package replay

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/strategy-street/api/internal/paper/engine"
	"github.com/strategy-street/api/internal/paper/sizing"
	"github.com/strategy-street/api/internal/store/paperledger"
)

const FixtureVersion = "1.0.0"

var ErrLeverMismatch = errors.New("replay: determinism lever mismatch")

// Levers records every configuration and input hash that must match for a valid replay.
type Levers struct {
	BarListHash       string          `json:"bar_list_hash"`
	StrategySourceRef string          `json:"strategy_source_ref"`
	ASTHash           string          `json:"ast_hash"`
	CostConfigVersion string          `json:"cost_config_version"`
	SlippageConfig    json.RawMessage `json:"slippage_config"`
	RiskConfig        json.RawMessage `json:"risk_config"`
	RulesVersion      string          `json:"rules_version"`
}

// FixtureBar is a JSON-serializable OHLCV bar for golden fixtures.
type FixtureBar struct {
	StockID    int64     `json:"stock_id"`
	Timeframe  string    `json:"timeframe"`
	BucketTime time.Time `json:"bucket_time"`
	Open       float64   `json:"open"`
	High       float64   `json:"high"`
	Low        float64   `json:"low"`
	Close      float64   `json:"close"`
	Volume     int64     `json:"volume"`
}

// FixtureTrade is a canonical decimal-string representation of a closed trade.
type FixtureTrade struct {
	Side            string    `json:"side"`
	EntryTime       time.Time `json:"entry_time"`
	EntryPrice      string    `json:"entry_price"`
	ExitTime        time.Time `json:"exit_time"`
	ExitPrice       string    `json:"exit_price"`
	Qty             int       `json:"qty"`
	GrossPnl        string    `json:"gross_pnl"`
	ChargesAndTaxes string    `json:"charges_and_taxes"`
	NetPnl          string    `json:"net_pnl"`
	IsWin           bool      `json:"is_win"`
}

// Snapshot holds the recorded execution output of a replay or live session.
type Snapshot struct {
	Trades       []FixtureTrade            `json:"trades"`
	Events       []paperledger.LedgerEvent `json:"events"`
	FinalEquity  string                    `json:"final_equity"`
	TotalCharges string                    `json:"total_charges"`
	LedgerHash   string                    `json:"ledger_hash"`
}

// Fixture is a versioned deterministic replay artifact.
type Fixture struct {
	Version        string            `json:"version"`
	Scenario       string            `json:"scenario"`
	DeploymentID   string            `json:"deployment_id"`
	Day            string            `json:"day"`
	Symbol         string            `json:"symbol"`
	StockID        int64             `json:"stock_id"`
	Timeframe      string            `json:"timeframe"`
	InitialCapital float64           `json:"initial_capital"`
	SizingMode     sizing.Mode       `json:"sizing_mode"`
	SizingValue    float64           `json:"sizing_value"`
	Levers         Levers            `json:"levers"`
	Bars           []FixtureBar      `json:"bars"`
	Decisions      []engine.Decision `json:"decisions"`
	Expected       Snapshot          `json:"expected"`
}

// ComputeBarListHash computes a deterministic SHA-256 hex digest of a bar slice.
func ComputeBarListHash(bars []FixtureBar) string {
	h := sha256.New()
	for _, b := range bars {
		_, _ = fmt.Fprintf(h, "%d|%s|%d|%.4f|%.4f|%.4f|%.4f|%d\n",
			b.StockID, b.Timeframe, b.BucketTime.UTC().UnixNano(),
			b.Open, b.High, b.Low, b.Close, b.Volume)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ValidateLevers ensures every determinism lever matches before replaying.
func ValidateLevers(expected, current Levers) error {
	checks := []struct {
		name string
		a, b string
	}{
		{"bar_list_hash", expected.BarListHash, current.BarListHash},
		{"strategy_source_ref", expected.StrategySourceRef, current.StrategySourceRef},
		{"ast_hash", expected.ASTHash, current.ASTHash},
		{"cost_config_version", expected.CostConfigVersion, current.CostConfigVersion},
		{"rules_version", expected.RulesVersion, current.RulesVersion},
		{"slippage_config", string(expected.SlippageConfig), string(current.SlippageConfig)},
		{"risk_config", string(expected.RiskConfig), string(current.RiskConfig)},
	}
	for _, c := range checks {
		if c.a != c.b {
			return fmt.Errorf("%w: %s mismatch (fixture=%q current=%q)", ErrLeverMismatch, c.name, c.a, c.b)
		}
	}
	return nil
}
