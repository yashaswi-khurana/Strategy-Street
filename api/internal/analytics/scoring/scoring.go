package scoring

import (
	"math"
	"sort"
)

// Config holds the single source of truth for Sector Composite Score constants.
type Config struct {
	WinRateWeight         float64 `json:"win_rate_weight"`
	SharpeWeight          float64 `json:"sharpe_weight"`
	ProfitFactorWeight    float64 `json:"profit_factor_weight"`
	DrawdownPenaltyWeight float64 `json:"drawdown_penalty_weight"`
	WinsorLowPct          float64 `json:"winsor_low_pct"`
	WinsorHighPct         float64 `json:"winsor_high_pct"`
	MinSectorsForRunNorm  int     `json:"min_sectors_for_run_norm"`
	MinTradesFloor        int     `json:"min_trades_floor"`
	GlobalBounds          Bounds  `json:"global_bounds"`
}

// Bounds defines [Low, High] normalisation intervals for each metric component.
type Bounds struct {
	WinRate     Range `json:"win_rate"`
	Sharpe      Range `json:"sharpe"`
	ProfitFactor Range `json:"profit_factor"`
	MaxDrawdown Range `json:"max_drawdown"`
}

// Range is a [Low, High] interval used for winsorised min-max normalisation.
type Range struct {
	Low  float64 `json:"low"`
	High float64 `json:"high"`
}

// DefaultConfig returns the production scoring configuration matching spec §8.1.
func DefaultConfig() Config {
	return Config{
		WinRateWeight:         0.35,
		SharpeWeight:          0.35,
		ProfitFactorWeight:    0.30,
		DrawdownPenaltyWeight: 0.50,
		WinsorLowPct:          0.05,
		WinsorHighPct:         0.95,
		MinSectorsForRunNorm:  5,
		MinTradesFloor:        20,
		GlobalBounds: Bounds{
			WinRate:      Range{Low: 0, High: 100},
			Sharpe:       Range{Low: -1.0, High: 3.0},
			ProfitFactor: Range{Low: 0.5, High: 3.0},
			MaxDrawdown:  Range{Low: 0, High: 50},
		},
	}
}

// SectorInput holds aggregated per-sector metrics computed from backtest_stock_metrics.
type SectorInput struct {
	SectorID           int64
	AvgWinRatePct      float64
	MedianSharpe       float64
	AvgProfitFactor    float64
	AvgMaxDrawdownPct  float64
	TotalTrades        int
	AdequateStockCount int
	TotalStockCount    int
}

// ScoreBreakdown explains each weighted component of the composite score.
type ScoreBreakdown struct {
	WinRateComponent float64 `json:"win_rate_component"`
	SharpeComponent  float64 `json:"sharpe_component"`
	PFComponent      float64 `json:"pf_component"`
	DrawdownPenalty  float64 `json:"drawdown_penalty"`
	Normalisation    string  `json:"normalisation"`
}

// ScoringMeta captures the exact parameters and bounds used for reproducibility.
type ScoringMeta struct {
	Config        Config `json:"config"`
	Normalisation string `json:"normalisation"`
	BoundsUsed    Bounds `json:"bounds_used"`
}

// SectorResult is the scored, ranked output for one sector.
type SectorResult struct {
	SectorID         int64          `json:"sector_id"`
	CompositeScore   float64        `json:"composite_score"`
	Rank             int            `json:"rank"`
	InsufficientData bool           `json:"insufficient_data"`
	Breakdown        ScoreBreakdown `json:"score_breakdown"`
}

// ScoreSectors computes winsorised min-max normalised composite scores and deterministic ranks.
func ScoreSectors(inputs []SectorInput, cfg Config) ([]SectorResult, ScoringMeta) {
	if len(inputs) == 0 {
		return nil, ScoringMeta{Config: cfg, Normalisation: "global_fallback", BoundsUsed: cfg.GlobalBounds}
	}

	adequate := make([]SectorInput, 0, len(inputs))
	inadequateMap := make(map[int64]bool, len(inputs))
	for _, in := range inputs {
		insufficient := in.AdequateStockCount == 0 || in.TotalTrades < cfg.MinTradesFloor
		inadequateMap[in.SectorID] = insufficient
		if !insufficient {
			adequate = append(adequate, in)
		}
	}

	normMode := "global_fallback"
	bounds := cfg.GlobalBounds
	if len(adequate) >= cfg.MinSectorsForRunNorm {
		normMode = "run_winsorised_p5_p95"
		winRates := make([]float64, len(adequate))
		sharpes := make([]float64, len(adequate))
		pfs := make([]float64, len(adequate))
		dds := make([]float64, len(adequate))
		for i, a := range adequate {
			winRates[i] = sanitizeFloat(a.AvgWinRatePct)
			sharpes[i] = sanitizeFloat(a.MedianSharpe)
			pfs[i] = sanitizeFloat(a.AvgProfitFactor)
			dds[i] = math.Max(0, sanitizeFloat(a.AvgMaxDrawdownPct))
		}
		bounds = Bounds{
			WinRate:      winsorBounds(winRates, cfg.WinsorLowPct, cfg.WinsorHighPct),
			Sharpe:       winsorBounds(sharpes, cfg.WinsorLowPct, cfg.WinsorHighPct),
			ProfitFactor: winsorBounds(pfs, cfg.WinsorLowPct, cfg.WinsorHighPct),
			MaxDrawdown:  winsorBounds(dds, cfg.WinsorLowPct, cfg.WinsorHighPct),
		}
	}

	results := make([]SectorResult, len(inputs))
	byID := make(map[int64]SectorInput, len(inputs))
	for i, in := range inputs {
		byID[in.SectorID] = in
		nWin := normalise(sanitizeFloat(in.AvgWinRatePct), bounds.WinRate)
		nSharpe := normalise(sanitizeFloat(in.MedianSharpe), bounds.Sharpe)
		nPF := normalise(sanitizeFloat(in.AvgProfitFactor), bounds.ProfitFactor)
		nDD := normalise(math.Max(0, sanitizeFloat(in.AvgMaxDrawdownPct)), bounds.MaxDrawdown)

		winComp := cfg.WinRateWeight * nWin
		sharpeComp := cfg.SharpeWeight * nSharpe
		pfComp := cfg.ProfitFactorWeight * nPF
		ddPenalty := cfg.DrawdownPenaltyWeight * nDD

		score := clamp(winComp+sharpeComp+pfComp-ddPenalty, 0, 100)

		results[i] = SectorResult{
			SectorID:         in.SectorID,
			CompositeScore:   score,
			InsufficientData: inadequateMap[in.SectorID],
			Breakdown: ScoreBreakdown{
				WinRateComponent: winComp,
				SharpeComponent:  sharpeComp,
				PFComponent:      pfComp,
				DrawdownPenalty:  ddPenalty,
				Normalisation:    normMode,
			},
		}
	}

	// Deterministic tie-breaks: adequate before insufficient, score DESC, median sharpe DESC, sector_id ASC.
	sort.Slice(results, func(i, j int) bool {
		a, b := results[i], results[j]
		if a.InsufficientData != b.InsufficientData {
			return !a.InsufficientData
		}
		if a.CompositeScore != b.CompositeScore {
			return a.CompositeScore > b.CompositeScore
		}
		sa, sb := byID[a.SectorID].MedianSharpe, byID[b.SectorID].MedianSharpe
		if sa != sb {
			return sa > sb
		}
		return a.SectorID < b.SectorID
	})

	for i := range results {
		results[i].Rank = i + 1
	}

	meta := ScoringMeta{
		Config:        cfg,
		Normalisation: normMode,
		BoundsUsed:    bounds,
	}
	return results, meta
}

func winsorBounds(vals []float64, lowPct, highPct float64) Range {
	sorted := make([]float64, len(vals))
	copy(sorted, vals)
	sort.Float64s(sorted)
	return Range{
		Low:  quantile(sorted, lowPct),
		High: quantile(sorted, highPct),
	}
}

func quantile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	if p <= 0 {
		return sorted[0]
	}
	if p >= 1 {
		return sorted[len(sorted)-1]
	}
	pos := p * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}

func normalise(v float64, r Range) float64 {
	if r.High <= r.Low {
		return 50.0
	}
	clamped := clamp(v, r.Low, r.High)
	return ((clamped - r.Low) / (r.High - r.Low)) * 100.0
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func sanitizeFloat(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}
