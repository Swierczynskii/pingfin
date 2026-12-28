package etl

import (
	"testing"
	"time"
)

func TestMarketHoursWarsawAndNewYork(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		mic  string
		at   time.Time
		want bool
	}{
		{"warsaw winter open", "XWAR", time.Date(2026, 1, 15, 11, 30, 0, 0, time.UTC), true},
		{"warsaw winter before open", "XWAR", time.Date(2026, 1, 15, 7, 59, 0, 0, time.UTC), false},
		{"warsaw winter at open", "XWAR", time.Date(2026, 1, 15, 8, 0, 0, 0, time.UTC), true},
		{"warsaw winter at close", "XWAR", time.Date(2026, 1, 15, 16, 0, 0, 0, time.UTC), false},
		{"warsaw summer open", "XWAR", time.Date(2026, 7, 15, 7, 0, 0, 0, time.UTC), true},
		{"warsaw summer at close", "XWAR", time.Date(2026, 7, 15, 15, 0, 0, 0, time.UTC), false},
		{"warsaw weekend", "XWAR", time.Date(2026, 1, 17, 11, 30, 0, 0, time.UTC), false},
		{"nyse winter before open", "XNYS", time.Date(2026, 1, 15, 14, 0, 0, 0, time.UTC), false},
		{"nyse winter open", "XNYS", time.Date(2026, 1, 15, 15, 0, 0, 0, time.UTC), true},
		{"nyse winter at close", "XNYS", time.Date(2026, 1, 15, 21, 0, 0, 0, time.UTC), false},
		{"nasdaq summer open", "XNAS", time.Date(2026, 7, 15, 13, 30, 0, 0, time.UTC), true},
		{"nasdaq summer at close", "XNAS", time.Date(2026, 7, 15, 20, 0, 0, 0, time.UTC), false},
		{"nasdaq weekend", "XNAS", time.Date(2026, 7, 18, 14, 0, 0, 0, time.UTC), false},
		{"unknown mic weekend", "XXXX", time.Date(2026, 7, 18, 14, 0, 0, 0, time.UTC), true},
		{"unknown mic weekday", "XXXX", time.Date(2026, 7, 15, 11, 0, 0, 0, time.UTC), true},
		{"crypto mic overnight", "XCRY", time.Date(2026, 1, 15, 2, 0, 0, 0, time.UTC), true},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := IsMarketOpenForMIC(tc.mic, tc.at); got != tc.want {
				t.Fatalf("IsMarketOpenForMIC(%s, %s) = %v, want %v", tc.mic, tc.at.Format(time.RFC3339), got, tc.want)
			}
		})
	}
}

func TestIsMarketOpenForCryptoInstrument(t *testing.T) {
	t.Parallel()
	weekend := time.Date(2026, 1, 17, 2, 0, 0, 0, time.UTC)
	for _, inst := range []MarketInstrument{
		{ExchangeMIC: "XXXX", Ticker: "BITCOIN", Name: "BITCOIN", AssetClass: "OTHER"},
		{ExchangeMIC: "XWAR", Ticker: "BTC", Name: "Bitcoin", AssetClass: "CRYPTO"},
		{ExchangeMIC: "XNYS", Ticker: "ETHEREUM", Name: "Ethereum", AssetClass: "CRYPTO"},
	} {
		if !IsMarketOpenForInstrument(inst, weekend) {
			t.Errorf("IsMarketOpenForInstrument(%+v, weekend) = false, want true", inst)
		}
	}
	stock := MarketInstrument{ExchangeMIC: "XWAR", Ticker: "PKN", Name: "Orlen", AssetClass: "EQUITY"}
	if IsMarketOpenForInstrument(stock, weekend) {
		t.Fatal("stock should be closed on weekend")
	}
}

func TestIsAnyMarketOpenOvernightAndWeekend(t *testing.T) {
	t.Parallel()
	if IsAnyMarketOpen(time.Date(2026, 1, 15, 2, 0, 0, 0, time.UTC)) {
		t.Fatal("overnight should be closed in all sessions")
	}
	if IsMarketOpen(time.Date(2026, 1, 17, 12, 0, 0, 0, time.UTC)) {
		t.Fatal("weekend should be closed in all sessions")
	}
	if !IsAnyMarketOpen(time.Date(2026, 1, 15, 15, 0, 0, 0, time.UTC)) {
		t.Fatal("weekday US session should be open")
	}
}
