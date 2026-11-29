package backtestresults

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
)

var allowedSortColumns = map[string]string{
	"net_pnl":          "m.net_pnl",
	"sharpe_ratio":     "m.sharpe_ratio",
	"return_pct":       "m.return_pct",
	"win_rate_pct":     "m.win_rate_pct",
	"profit_factor":    "m.profit_factor",
	"max_drawdown_pct": "m.max_drawdown_pct",
	"total_trades":     "m.total_trades",
	"cagr":             "m.cagr",
	"sortino_ratio":    "m.sortino_ratio",
	"calmar_ratio":     "m.calmar_ratio",
	"expectancy":       "m.expectancy",
}

func validateSort(sortCol, order string) (string, string, error) {
	if sortCol == "" {
		sortCol = "net_pnl"
	}
	expr, ok := allowedSortColumns[strings.ToLower(strings.TrimSpace(sortCol))]
	if !ok {
		return "", "", fmt.Errorf("%w: unsupported sort column %q", ErrInvalidSort, sortCol)
	}

	if order == "" {
		order = "desc"
	}
	ord := strings.ToUpper(strings.TrimSpace(order))
	if ord != "ASC" && ord != "DESC" {
		return "", "", fmt.Errorf("%w: unsupported order %q", ErrInvalidSort, order)
	}
	return expr, ord, nil
}

func encodeCursor(sortVal float64, stockID int) string {
	raw := strconv.FormatFloat(sortVal, 'g', -1, 64) + "|" + strconv.Itoa(stockID)
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeCursor(cursor string) (float64, int, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cursor))
	if err != nil {
		return 0, 0, fmt.Errorf("%w: invalid cursor encoding", ErrInvalidInput)
	}
	parts := strings.SplitN(string(decoded), "|", 2)
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("%w: malformed cursor", ErrInvalidInput)
	}
	val, err := strconv.ParseFloat(parts[0], 64)
	if err != nil {
		return 0, 0, fmt.Errorf("%w: invalid cursor value", ErrInvalidInput)
	}
	stockID, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, fmt.Errorf("%w: invalid cursor stock_id", ErrInvalidInput)
	}
	return val, stockID, nil
}

func metricSortValue(m *StockMetric, sortCol string) float64 {
	switch strings.ToLower(strings.TrimSpace(sortCol)) {
	case "", "net_pnl":
		return m.NetPnL
	case "sharpe_ratio":
		return m.SharpeRatio
	case "return_pct":
		return m.ReturnPct
	case "win_rate_pct":
		return m.WinRatePct
	case "profit_factor":
		return m.ProfitFactor
	case "max_drawdown_pct":
		return m.MaxDrawdownPct
	case "total_trades":
		return float64(m.TotalTrades)
	case "cagr":
		return m.CAGR
	case "sortino_ratio":
		return m.SortinoRatio
	case "calmar_ratio":
		return m.CalmarRatio
	case "expectancy":
		return m.Expectancy
	default:
		return m.NetPnL
	}
}
