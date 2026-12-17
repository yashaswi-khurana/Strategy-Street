package instruments_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/instruments"
)

func gzippedJSON(t *testing.T, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, err := zw.Write([]byte(body))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func TestFetchUpstoxNSEFiltersEquitiesAndConvertsTickSize(t *testing.T) {
	payload := gzippedJSON(t, `[
		{"segment":"NSE_EQ","name":"RELIANCE INDUSTRIES LTD","exchange":"NSE","instrument_type":"EQ","instrument_key":"NSE_EQ|INE002A01018","lot_size":1,"tick_size":10.0,"trading_symbol":"RELIANCE"},
		{"segment":"NSE_EQ","name":"NINTEC SYSTEMS LIMITED","exchange":"NSE","instrument_type":"BE","instrument_key":"NSE_EQ|INE395U01014","lot_size":1,"tick_size":10.0,"trading_symbol":"NINSYS"},
		{"segment":"NSE_FO","name":"RELIANCE FUT","exchange":"NSE","instrument_type":"FUT","instrument_key":"NSE_FO|12345","lot_size":500,"tick_size":10.0,"trading_symbol":"RELIANCE FUT 25 DEC 26"},
		{"segment":"NSE_EQ","name":"JOCIL LIMITED","exchange":"NSE","instrument_type":"EQ","instrument_key":"NSE_EQ|INE839G01010","lot_size":1,"tick_size":5.0,"trading_symbol":"JOCIL"}
	]`)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/gzip")
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	got, err := instruments.FetchUpstoxNSE(context.Background(), server.Client(), server.URL)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, "JOCIL", got[0].Symbol)
	require.Equal(t, "JOCIL LIMITED", got[0].CompanyName)
	require.Equal(t, "NSE_EQ|INE839G01010", got[0].InstrumentKey)
	require.Equal(t, "NSE", got[0].Exchange)
	require.Equal(t, 1, got[0].LotSize)
	require.Equal(t, 0.05, got[0].TickSize)
	require.Equal(t, "RELIANCE", got[1].Symbol)
	require.Equal(t, 0.10, got[1].TickSize)
}

func TestFetchUpstoxNSEFailsOnHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()

	_, err := instruments.FetchUpstoxNSE(context.Background(), server.Client(), server.URL)
	require.Error(t, err)
}
