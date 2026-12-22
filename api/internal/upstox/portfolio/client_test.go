package portfolio

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

type staticToken string

func (t staticToken) Token(context.Context) (string, error) { return string(t), nil }

func TestFetchHoldings(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != holdingsPath {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer tok-1" {
			t.Errorf("unexpected auth header %q", got)
		}
		_, _ = w.Write([]byte(`{"status":"success","data":[{"trading_symbol":"RELIANCE","quantity":3,"average_price":2500.5,"last_price":2600}]}`))
	}))
	defer srv.Close()

	holdings, err := NewClient(staticToken("tok-1"), srv.URL, srv.Client()).FetchHoldings(context.Background())
	if err != nil {
		t.Fatalf("FetchHoldings: %v", err)
	}
	if len(holdings) != 1 || holdings[0].Symbol != "RELIANCE" || holdings[0].Quantity != 3 || holdings[0].AveragePrice != 2500.5 {
		t.Fatalf("unexpected holdings: %+v", holdings)
	}
}

func TestFetchHoldingsUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	_, err := NewClient(staticToken("bad"), srv.URL, srv.Client()).FetchHoldings(context.Background())
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
}

func TestFetchQuotes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != ohlcPath {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("instrument_key"); got != "NSE_EQ|INE012G01022,NSE_EQ|INF204KB17I5" {
			t.Errorf("unexpected instrument_key %q", got)
		}
		if got := r.URL.Query().Get("interval"); got != "1d" {
			t.Errorf("unexpected interval %q", got)
		}
		_, _ = w.Write([]byte(`{"status":"success","data":{
			"NSE_EQ:HEROMOTORS":{"instrument_token":"NSE_EQ|INE012G01022","last_price":101.98,"live_ohlc":{"close":102.5}},
			"NSE_EQ:GOLDBEES":{"instrument_token":"NSE_EQ|INF204KB17I5","last_price":101.27,"live_ohlc":{"close":0},"prev_ohlc":{"close":100.9}}
		}}`))
	}))
	defer srv.Close()

	quotes, err := NewClient(staticToken("tok-1"), srv.URL, srv.Client()).FetchQuotes(context.Background(), []string{
		"NSE_EQ|INE012G01022", "NSE_EQ|INF204KB17I5",
	})
	if err != nil {
		t.Fatalf("FetchQuotes: %v", err)
	}
	if quotes["NSE_EQ|INE012G01022"] != 102.5 {
		t.Fatalf("expected live close 102.5, got %v", quotes)
	}
	if quotes["NSE_EQ|INF204KB17I5"] != 101.27 {
		t.Fatalf("expected last price 101.27 when live close is 0, got %v", quotes)
	}
}
