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
