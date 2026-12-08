package backtest

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/strategy-street/api/internal/backfill"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/store/metadata"
	"github.com/strategy-street/api/internal/upstox/historical"
)

const preflightConcurrency = 16

type coverageItem struct {
	stock        *metadata.Stock
	underCovered *UnderCoveredSymbol
	gaps         []backfill.Gap
}

func (o *Orchestrator) checkCoverage(
	ctx context.Context,
	stocks []*metadata.Stock,
	tf candles.Timeframe,
	from, to time.Time,
	dataSource string,
) ([]UnderCoveredSymbol, error) {
	if o.candles == nil && o.planner == nil {
		return nil, nil
	}
	// Smart runs source history from yfinance and fall back per job, so the
	// DB gap planner is advisory only and adds no value here.
	if dataSource == DataSourceSmart {
		return nil, nil
	}
	strict := dataSource == DataSourceStrict
	// Auto runs are advisory: for large universes the per-job DB-first fetch
	// performs the top-up, so skip the expensive synchronous gap planner.
	if !strict && len(stocks) > 25 {
		return nil, nil
	}

	results := make([]coverageItem, len(stocks))
	sem := make(chan struct{}, preflightConcurrency)
	var wg sync.WaitGroup

	for i, st := range stocks {
		wg.Add(1)
		go func(idx int, stock *metadata.Stock) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}

			item := o.checkStockCoverage(ctx, stock, tf, from, to)
			results[idx] = item
		}(i, st)
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var underCovered []UnderCoveredSymbol
	for _, item := range results {
		if item.underCovered != nil {
			underCovered = append(underCovered, *item.underCovered)
			if !strict && o.backfill != nil {
				// Durable P2 top-up; EnsureFresh dedupes against in-flight jobs.
				st := item.stock
				go func() {
					bCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
					defer cancel()
					_, _ = o.backfill.EnsureFresh(bCtx, int(st.ID), st.InstrumentKey, tf, from, to, historical.P2PaperWarmup)
				}()
			}
		}
	}

	if strict && len(underCovered) > 0 {
		return underCovered, &InsufficientCoverageError{
			WarmupRequired: true,
			Symbols:        underCovered,
			Threshold:      o.coverageThreshold,
		}
	}

	return underCovered, nil
}

func (o *Orchestrator) checkStockCoverage(
	ctx context.Context,
	stock *metadata.Stock,
	tf candles.Timeframe,
	from, to time.Time,
) coverageItem {
	item := coverageItem{stock: stock}
	var earliest *time.Time
	if stock.ListingDate != nil {
		ld := stock.ListingDate.UTC()
		earliest = &ld
	}

	if o.candles != nil {
		latest, err := o.candles.LatestTime(ctx, int(stock.ID), tf)
		if err != nil {
			if errors.Is(err, candles.ErrNotFound) {
				item.underCovered = &UnderCoveredSymbol{
					Symbol:            stock.Symbol,
					StockID:           stock.ID,
					EarliestAvailable: earliest,
					MissingGaps:       1,
					WarmupRequired:    true,
				}
			}
		} else {
			if earliest == nil {
				lt := latest.UTC()
				earliest = &lt
			}
			if latest.Before(from) {
				item.underCovered = &UnderCoveredSymbol{
					Symbol:            stock.Symbol,
					StockID:           stock.ID,
					EarliestAvailable: earliest,
					MissingGaps:       1,
					WarmupRequired:    true,
				}
			}
		}
	}

	if o.planner != nil {
		gaps, err := o.planner.Plan(ctx, int(stock.ID), tf, from, to)
		if err == nil && len(gaps) > 0 {
			item.gaps = gaps
			totalSpan := to.Sub(from)
			var missingSpan time.Duration
			for _, g := range gaps {
				if g.To.After(g.From) {
					missingSpan += g.To.Sub(g.From)
				}
			}
			coverage := 1.0
			if totalSpan > 0 {
				coverage = 1.0 - float64(missingSpan)/float64(totalSpan)
			}
			if coverage < o.coverageThreshold {
				item.underCovered = &UnderCoveredSymbol{
					Symbol:            stock.Symbol,
					StockID:           stock.ID,
					EarliestAvailable: earliest,
					MissingGaps:       len(gaps),
					WarmupRequired:    true,
				}
			}
		}
	}

	return item
}
