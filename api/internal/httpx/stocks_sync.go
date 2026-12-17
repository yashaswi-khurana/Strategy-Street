package httpx

import (
	"context"
	"log/slog"
	"net/http"
	"time"
)

const stockSyncTimeout = 2 * time.Minute

// StocksSyncHandler serves POST /api/v1/stocks/sync, refreshing the active
// NSE stock universe from Upstox's public beginning-of-day instrument master.
func StocksSyncHandler(svc StockSyncService, logger *slog.Logger) http.HandlerFunc {
	if logger == nil {
		logger = slog.Default()
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			WriteError(w, r, http.StatusServiceUnavailable, "stock_sync_unavailable", "stock sync is not configured", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), stockSyncTimeout)
		defer cancel()
		result, err := svc.Sync(ctx)
		if err != nil {
			logger.Error("stock master sync failed", slog.String("error", err.Error()))
			WriteError(w, r, http.StatusBadGateway, "stock_sync_failed", "failed to sync Upstox instrument master", nil)
			return
		}
		_ = WriteJSON(w, http.StatusOK, result)
	}
}
