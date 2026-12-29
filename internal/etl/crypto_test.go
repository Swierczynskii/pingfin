package etl

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestCryptoYFinanceSymbolResolution(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		inst       MarketInstrument
		wantSymbol string
		wantCands  string
		supported  bool
	}{
		{
			name:       "bitcoin unknown mic pln",
			inst:       MarketInstrument{ExchangeMIC: "XXXX", Ticker: "BITCOIN", Name: "BITCOIN", AssetClass: "OTHER", Currency: "PLN"},
			wantSymbol: "BTC-USD",
			wantCands:  "BTC-USD|BTC-PLN",
			supported:  true,
		},
		{
			name:       "bitcoin unknown mic usd",
			inst:       MarketInstrument{ExchangeMIC: "XXXX", Ticker: "BTC", Name: "Bitcoin", AssetClass: "OTHER", Currency: "USD"},
			wantSymbol: "BTC-USD",
			wantCands:  "BTC-USD",
			supported:  true,
		},
		{
			name:       "ethereum crypto class eur",
			inst:       MarketInstrument{ExchangeMIC: "XXXX", Ticker: "ETHEREUM", Name: "Ethereum", AssetClass: "CRYPTO", Currency: "EUR"},
			wantSymbol: "ETH-USD",
			wantCands:  "ETH-USD|ETH-EUR",
			supported:  true,
		},
		{
			name:       "bitcoin inferred stock mic",
			inst:       MarketInstrument{ExchangeMIC: "XWAR", Ticker: "BITCOIN", Name: "BITCOIN", AssetClass: "OTHER", Currency: "PLN"},
			wantSymbol: "BTC-USD",
			wantCands:  "BTC-USD|BTC-PLN",
			supported:  true,
		},
		{
			name:       "explicit override preserved",
			inst:       MarketInstrument{ExchangeMIC: "XXXX", Ticker: "BITCOIN", Name: "BITCOIN", AssetClass: "OTHER", Currency: "PLN", YfinanceSymbol: "CUSTOM-BTC"},
			wantSymbol: "CUSTOM-BTC",
			wantCands:  "CUSTOM-BTC",
			supported:  true,
		},
		{
			name:       "unsupported other unknown mic",
			inst:       MarketInstrument{ExchangeMIC: "XXXX", Ticker: "UNKNOWN", Name: "Unknown Asset", AssetClass: "OTHER", Currency: "PLN"},
			wantSymbol: "UNKNOWN",
			wantCands:  "UNKNOWN",
			supported:  false,
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ResolveYFinanceSymbol(tc.inst); got != tc.wantSymbol {
				t.Fatalf("ResolveYFinanceSymbol = %q, want %q", got, tc.wantSymbol)
			}
			cands := strings.Join(CandidateYFinanceSymbols(tc.inst), "|")
			if cands != tc.wantCands {
				t.Fatalf("CandidateYFinanceSymbols = %q, want %q", cands, tc.wantCands)
			}
			if got := AutoYFinanceSymbolSupported(tc.inst); got != tc.supported {
				t.Fatalf("AutoYFinanceSymbolSupported = %v, want %v", got, tc.supported)
			}
		})
	}
}

func TestYFinanceProviderCryptoHistoryCurrency(t *testing.T) {
	t.Parallel()
	inst := MarketInstrument{ID: 1, ExchangeMIC: "XXXX", Ticker: "BITCOIN", Name: "BITCOIN", Currency: "PLN", AssetClass: "OTHER"}

	usdFetcher := &fakeYFFetcher{responses: map[string]any{
		"BTC-USD": RawYFinanceHistory{
			Currency: "USD",
			Prices:   []RawPriceRow{{Date: "2026-12-01", Close: 100}},
		},
	}}
	result, err := (&YFinanceProvider{Fetcher: usdFetcher}).Fetch(context.Background(), inst, "2026-12-01", "2026-12-02")
	if err != nil {
		t.Fatal(err)
	}
	if len(usdFetcher.calls) != 1 || usdFetcher.calls[0][0] != "BTC-USD" {
		t.Fatalf("calls = %v, want only BTC-USD", usdFetcher.calls)
	}
	if len(result.Prices) != 1 || result.Prices[0].Currency != "USD" || result.Prices[0].CloseMicros != 100_000_000 {
		t.Fatalf("prices = %+v", result.Prices)
	}
	if result.ResolvedSymbol == nil || *result.ResolvedSymbol != "BTC-USD" {
		t.Fatalf("resolved = %v", result.ResolvedSymbol)
	}

	fallbackCurrencyFetcher := &fakeYFFetcher{responses: map[string]any{
		"BTC-USD": RawYFinanceHistory{
			Prices: []RawPriceRow{{Date: "2026-12-01", Close: 42}},
		},
	}}
	result, err = (&YFinanceProvider{Fetcher: fallbackCurrencyFetcher}).Fetch(context.Background(), inst, "2026-12-01", "2026-12-02")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Prices) != 1 || result.Prices[0].Currency != "USD" || result.Prices[0].CloseMicros != 42_000_000 {
		t.Fatalf("fallback currency prices = %+v", result.Prices)
	}

	pairFetcher := &fakeYFFetcher{responses: map[string]any{
		"BTC-USD": RawYFinanceHistory{Currency: "USD", Prices: []RawPriceRow{}},
		"BTC-PLN": RawYFinanceHistory{
			Currency: "PLN",
			Prices:   []RawPriceRow{{Date: "2026-12-01", Close: 400000}},
		},
	}}
	result, err = (&YFinanceProvider{Fetcher: pairFetcher}).Fetch(context.Background(), inst, "2026-12-01", "2026-12-02")
	if err != nil {
		t.Fatal(err)
	}
	if len(pairFetcher.calls) != 2 || pairFetcher.calls[0][0] != "BTC-USD" || pairFetcher.calls[1][0] != "BTC-PLN" {
		t.Fatalf("pair calls = %v", pairFetcher.calls)
	}
	if result.ResolvedSymbol == nil || *result.ResolvedSymbol != "BTC-PLN" ||
		len(result.Prices) != 1 || result.Prices[0].Currency != "PLN" || result.Prices[0].CloseMicros != 400_000_000_000 {
		t.Fatalf("pair result = %+v", result)
	}
}

func TestSyncMarketDataCryptoHistorical(t *testing.T) {
	mgr, _ := newTestManager(t)
	id := insertInstrument(t, mgr, "XXXX", "BITCOIN", "BITCOIN", "PLN", withAsset("OTHER"))
	seedOpenPositions(t, mgr, id)
	fetcher := &fakeYFFetcher{responses: map[string]any{
		"BTC-USD": RawYFinanceHistory{
			Currency: "USD",
			Prices:   []RawPriceRow{{Date: "2026-12-03", Close: 100}},
		},
	}}
	summary, err := SyncMarketData(context.Background(), mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate: "2026-12-04", YFinanceFetcher: fetcher, Log: func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(summary.Outcomes) != 1 || summary.Outcomes[0].InstrumentID != id ||
		summary.Outcomes[0].Status != "synced" || summary.Outcomes[0].PricesWritten != 1 {
		t.Fatalf("outcomes = %+v", summary.Outcomes)
	}
	if len(fetcher.calls) == 0 || fetcher.calls[0] != [3]string{"BTC-USD", "", "2026-12-04"} {
		t.Fatalf("calls = %v", fetcher.calls)
	}
	for _, call := range fetcher.calls {
		if strings.Contains(call[0], "BITCOIN") {
			t.Fatalf("unexpected bogus bitcoin call: %v", fetcher.calls)
		}
	}
	var closeMicros int64
	var currency string
	if err := mgr.DB().QueryRowContext(context.Background(),
		"SELECT close_micros, currency FROM market_prices WHERE instrument_id = ?", id).Scan(&closeMicros, &currency); err != nil {
		t.Fatal(err)
	}
	if closeMicros != 100_000_000 || currency != "USD" {
		t.Fatalf("market price = %d %s, want 100000000 USD", closeMicros, currency)
	}
}

func TestSyncLiveQuotesCryptoOpenOnWeekend(t *testing.T) {
	mgr, _ := newTestManager(t)
	accountID := insertAccount(t, mgr, "Main")
	instrumentID := insertInstrument(t, mgr, "XXXX", "BITCOIN", "BITCOIN", "PLN", withAsset("OTHER"), withPref("YFINANCE"))
	insertTransaction(t, mgr, accountID, instrumentID, "BUY", 100_000_000, "2026-01-02")
	var symbols []string
	fetcher := YFinanceQuoteFetcherFunc(func(_ context.Context, symbol string) (RawYFinanceQuote, error) {
		symbols = append(symbols, symbol)
		if symbol != "BTC-USD" {
			return RawYFinanceQuote{}, nil
		}
		return RawYFinanceQuote{
			Price: 100, PreviousClose: 90, Currency: "USD", QuotedAt: "2026-01-17T15:00:00Z",
		}, nil
	})
	now := time.Date(2026, 1, 17, 15, 0, 0, 0, time.UTC)
	summary, err := SyncLiveQuotes(context.Background(), mgr, LiveQuotesSyncOptions{
		YFinanceQuoteFetcher: fetcher,
		Now:                  func() time.Time { return now },
		MarketHoursOnly:      true,
		Max429Retries:        -1,
		Log:                  func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary.RowsWritten != 1 || summary.QuotesYFinance != 1 || summary.SkippedMarketClosed != 0 || summary.MarketClosed {
		t.Fatalf("summary = %+v", summary)
	}
	if strings.Join(symbols, "|") != "BTC-USD" {
		t.Fatalf("symbols = %v, want [BTC-USD]", symbols)
	}
	rows, err := mgr.ReadQueries().ListLiveQuotes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].PriceMicros != 100_000_000 || rows[0].Currency != "USD" ||
		!rows[0].PrevCloseMicros.Valid || rows[0].PrevCloseMicros.Int64 != 90_000_000 {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].Source != "YFINANCE" {
		t.Fatalf("source = %q, want YFINANCE", rows[0].Source)
	}
}
