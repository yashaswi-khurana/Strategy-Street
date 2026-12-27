package feed

import (
	"fmt"
	"time"

	feedproto "github.com/strategy-street/api/internal/upstox/feed/proto"
	"google.golang.org/protobuf/proto"
)

func decodeFrame(data []byte, recvTS time.Time, filter func(instrumentKey string) bool) ([]Tick, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("empty binary frame")
	}

	var resp feedproto.FeedResponse
	if err := proto.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("unmarshal FeedResponse: %w", err)
	}

	if resp.Type == feedproto.Type_market_info || len(resp.Feeds) == 0 {
		return nil, nil
	}

	ticks := make([]Tick, 0, len(resp.Feeds))
	for key, f := range resp.Feeds {
		if key == "" || f == nil {
			continue
		}
		if filter != nil && !filter(key) {
			continue
		}

		tick, ok := extractTick(key, f, resp.CurrentTs, recvTS)
		if !ok {
			continue
		}
		ticks = append(ticks, tick)
	}

	return ticks, nil
}

func extractTick(key string, f *feedproto.Feed, respTs int64, recvTS time.Time) (Tick, bool) {
	var ltpc *feedproto.LTPC
	var totalVol int64
	var oi float64
	var buyQty, sellQty int64
	var inferredMode string

	switch u := f.FeedUnion.(type) {
	case *feedproto.Feed_Ltpc:
		if u.Ltpc == nil {
			return Tick{}, false
		}
		ltpc = u.Ltpc
		inferredMode = string(ModeLTPC)

	case *feedproto.Feed_FullFeed:
		if u.FullFeed == nil {
			return Tick{}, false
		}
		inferredMode = string(ModeFull)
		switch ff := u.FullFeed.FullFeedUnion.(type) {
		case *feedproto.FullFeed_MarketFF:
			if ff.MarketFF == nil || ff.MarketFF.Ltpc == nil {
				return Tick{}, false
			}
			ltpc = ff.MarketFF.Ltpc
			totalVol = ff.MarketFF.Vtt
			oi = ff.MarketFF.Oi
			buyQty, sellQty = orderBookTotals(ff.MarketFF)
		case *feedproto.FullFeed_IndexFF:
			if ff.IndexFF == nil || ff.IndexFF.Ltpc == nil {
				return Tick{}, false
			}
			ltpc = ff.IndexFF.Ltpc
		default:
			return Tick{}, false
		}

	case *feedproto.Feed_FirstLevelWithGreeks:
		if u.FirstLevelWithGreeks == nil || u.FirstLevelWithGreeks.Ltpc == nil {
			return Tick{}, false
		}
		ltpc = u.FirstLevelWithGreeks.Ltpc
		totalVol = u.FirstLevelWithGreeks.Vtt
		oi = u.FirstLevelWithGreeks.Oi
		inferredMode = string(ModeOptionGreeks)

	default:
		return Tick{}, false
	}

	tsMillis := ltpc.Ltt
	if tsMillis <= 0 {
		tsMillis = respTs
	}
	var exTS time.Time
	if tsMillis > 0 {
		exTS = time.UnixMilli(tsMillis).UTC()
	}

	mode := modeLabel(f.RequestMode, inferredMode)

	return Tick{
		InstrumentKey: key,
		LTP:           ltpc.Ltp,
		CP:            ltpc.Cp,
		Volume:        ltpc.Ltq,
		OI:            oi,
		TotalVolume:   totalVol,
		BuyQty:        buyQty,
		SellQty:       sellQty,
		ExchangeTS:    exTS,
		RecvTS:        recvTS,
		Mode:          mode,
	}, true
}

func modeLabel(rm feedproto.RequestMode, fallback string) string {
	switch rm {
	case feedproto.RequestMode_ltpc:
		if fallback != "" {
			return fallback
		}
		return string(ModeLTPC)
	case feedproto.RequestMode_full_d5, feedproto.RequestMode_full_d30:
		return string(ModeFull)
	case feedproto.RequestMode_option_greeks:
		return string(ModeOptionGreeks)
	default:
		if fallback != "" {
			return fallback
		}
		return "unknown"
	}
}

func orderBookTotals(m *feedproto.MarketFullFeed) (buy, sell int64) {
	if m.Tbq != 0 || m.Tsq != 0 {
		return int64(m.Tbq), int64(m.Tsq)
	}
	for _, q := range m.GetMarketLevel().GetBidAskQuote() {
		buy += q.GetBidQ()
		sell += q.GetAskQ()
	}
	return buy, sell
}
