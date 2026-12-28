package marketsymbols

import "testing"

func TestCryptoBaseSymbol(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		ticker string
		label  string
		want   string
		ok     bool
	}{
		{"bitcoin ticker", "BITCOIN", "", "BTC", true},
		{"bitcoin lowercase", "bitcoin", "", "BTC", true},
		{"btc ticker", "BTC", "", "BTC", true},
		{"ethereum ticker", "Ethereum", "", "ETH", true},
		{"eth ticker", "ETH", "", "ETH", true},
		{"bitcoin cash", "Bitcoin Cash", "", "BCH", true},
		{"bitcoin cash ticker", "BCH", "", "BCH", true},
		{"btc usd pair", "BTC-USD", "", "BTC", true},
		{"btc pln pair", "BTC-PLN", "", "BTC", true},
		{"eth usd pair", "ETH/USD", "", "ETH", true},
		{"parenthetical", "Bitcoin (BTC)", "", "BTC", true},
		{"name only", "", "Ethereum", "ETH", true},
		{"name when ticker unknown", "COIN", "Ethereum", "ETH", true},
		{"equity not crypto", "AAPL", "Apple Inc.", "", false},
		{"empty", "", "", "", false},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := CryptoBaseSymbol(tc.ticker, tc.label)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("CryptoBaseSymbol(%q, %q) = %q, %v; want %q, %v", tc.ticker, tc.label, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestIsConfidentCryptoName(t *testing.T) {
	t.Parallel()
	if !IsConfidentCryptoName("BITCOIN") || !IsConfidentCryptoName("ethereum") {
		t.Fatal("expected full names to be confident crypto")
	}
	for _, value := range []string{"BTC", "ETH", "DASH", "Apple Inc.", ""} {
		if IsConfidentCryptoName(value) {
			t.Errorf("IsConfidentCryptoName(%q) = true, want false", value)
		}
	}
}

func TestCryptoQuoteCurrency(t *testing.T) {
	t.Parallel()
	cases := []struct {
		symbol string
		want   string
		ok     bool
	}{
		{"BTC-USD", "USD", true},
		{"BTC-PLN", "PLN", true},
		{"eth/usd", "USD", true},
		{"BTC", "", false},
		{"BTC-USDT", "", false},
	}
	for _, tc := range cases {
		got, ok := CryptoQuoteCurrency(tc.symbol)
		if got != tc.want || ok != tc.ok {
			t.Errorf("CryptoQuoteCurrency(%q) = %q, %v; want %q, %v", tc.symbol, got, ok, tc.want, tc.ok)
		}
	}
}
