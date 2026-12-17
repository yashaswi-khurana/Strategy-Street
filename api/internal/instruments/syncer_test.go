package instruments_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/instruments"
	"github.com/strategy-street/api/internal/store/metadata"
)

type fakeStore struct {
	got     []metadata.StockMasterRecord
	summary metadata.StockSyncSummary
	err     error
}

func (f *fakeStore) SyncStockMaster(_ context.Context, records []metadata.StockMasterRecord) (metadata.StockSyncSummary, error) {
	f.got = records
	return f.summary, f.err
}

func TestSyncerFetchesAndUpsertsMasterRecords(t *testing.T) {
	payload := gzippedJSON(t, `[
		{"segment":"NSE_EQ","name":"JOCIL LIMITED","exchange":"NSE","instrument_type":"EQ","instrument_key":"NSE_EQ|INE839G01010","lot_size":1,"tick_size":5.0,"trading_symbol":"JOCIL"}
	]`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	store := &fakeStore{summary: metadata.StockSyncSummary{Inserted: 1}}
	syncer := instruments.NewSyncer(store, instruments.Config{
		URL:    server.URL,
		Client: server.Client(),
	})
	got, err := syncer.Sync(context.Background())
	require.NoError(t, err)
	require.Equal(t, instruments.SyncResult{Fetched: 1, Inserted: 1, Updated: 0}, got)
	require.Len(t, store.got, 1)
	require.Equal(t, metadata.StockMasterRecord{
		InstrumentKey: "NSE_EQ|INE839G01010",
		Symbol:        "JOCIL",
		CompanyName:   "JOCIL LIMITED",
		Exchange:      "NSE",
		LotSize:       1,
		TickSize:      0.05,
	}, store.got[0])
}

func TestSyncerPropagatesStoreErrors(t *testing.T) {
	payload := gzippedJSON(t, `[
		{"segment":"NSE_EQ","name":"JOCIL LIMITED","exchange":"NSE","instrument_type":"EQ","instrument_key":"NSE_EQ|INE839G01010","lot_size":1,"tick_size":5.0,"trading_symbol":"JOCIL"}
	]`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	syncer := instruments.NewSyncer(&fakeStore{err: errors.New("db down")}, instruments.Config{
		URL:    server.URL,
		Client: server.Client(),
	})
	_, err := syncer.Sync(context.Background())
	require.ErrorContains(t, err, "db down")
}
