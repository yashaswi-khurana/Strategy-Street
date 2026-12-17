package instruments_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

func masterServer(t *testing.T) *httptest.Server {
	t.Helper()
	nsePayload := gzippedJSON(t, `[
		{"segment":"NSE_EQ","name":"JOCIL LIMITED","exchange":"NSE","instrument_type":"EQ","instrument_key":"NSE_EQ|INE839G01010","lot_size":1,"tick_size":5.0,"trading_symbol":"JOCIL"}
	]`)
	mcxPayload := gzippedJSON(t, `[
		{"segment":"MCX_FO","name":"GOLD","exchange":"MCX","expiry":1801823399000,"instrument_type":"FUT","underlying_symbol":"GOLD","instrument_key":"MCX_FO|559933","lot_size":1,"tick_size":100.0,"trading_symbol":"GOLD FUT 05 FEB 27","strike_price":0.0}
	]`)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "MCX") {
			_, _ = w.Write(mcxPayload)
			return
		}
		_, _ = w.Write(nsePayload)
	}))
}

func TestSyncerFetchesAndUpsertsNSEMasterRecords(t *testing.T) {
	server := masterServer(t)
	defer server.Close()

	store := &fakeStore{summary: metadata.StockSyncSummary{Inserted: 2}}
	syncer := instruments.NewSyncer(store, instruments.Config{
		NSEURL: server.URL + "/NSE.json.gz",
		MCXURL: server.URL + "/MCX.json.gz",
		Client: server.Client(),
		Now: func() time.Time {
			return time.Date(2026, 12, 17, 19, 0, 0, 0, time.FixedZone("IST", 5*3600+30*60))
		},
	})
	got, err := syncer.Sync(context.Background())
	require.NoError(t, err)
	require.Equal(t, instruments.SyncResult{Fetched: 2, Inserted: 2, Updated: 0}, got)
	require.Len(t, store.got, 2)
	require.Equal(t, metadata.StockMasterRecord{
		InstrumentKey: "NSE_EQ|INE839G01010",
		Symbol:        "JOCIL",
		CompanyName:   "JOCIL LIMITED",
		Exchange:      "NSE",
		LotSize:       1,
		TickSize:      0.05,
	}, store.got[0])
	require.Equal(t, metadata.StockMasterRecord{
		InstrumentKey: "MCX_FO|559933",
		Symbol:        "MCX_GOLD_FUT_05FEB27",
		CompanyName:   "GOLD FUT 05 FEB 27",
		Exchange:      "MCX",
		LotSize:       1,
		TickSize:      1.00,
		SectorName:    "Commodities",
	}, store.got[1])
}

func TestSyncerPropagatesStoreErrors(t *testing.T) {
	server := masterServer(t)
	defer server.Close()

	syncer := instruments.NewSyncer(&fakeStore{err: errors.New("db down")}, instruments.Config{
		NSEURL: server.URL + "/NSE.json.gz",
		MCXURL: server.URL + "/MCX.json.gz",
		Client: server.Client(),
		Now: func() time.Time {
			return time.Date(2026, 12, 17, 19, 0, 0, 0, time.FixedZone("IST", 5*3600+30*60))
		},
	})
	_, err := syncer.Sync(context.Background())
	require.ErrorContains(t, err, "db down")
}
