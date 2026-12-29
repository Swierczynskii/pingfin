package etl

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pingfin/internal/benchmarks"
	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
)

type fakeYFFetcher struct {
	responses map[string]any
	calls     [][3]string
}

func (f *fakeYFFetcher) FetchHistory(_ context.Context, symbol, start, end string) (RawYFinanceHistory, error) {
	f.calls = append(f.calls, [3]string{symbol, start, end})
	outcome, ok := f.responses[symbol]
	if !ok {
		return RawYFinanceHistory{}, nil
	}
	switch v := outcome.(type) {
	case error:
		return RawYFinanceHistory{}, v
	case RawYFinanceHistory:
		return v, nil
	default:
		return RawYFinanceHistory{}, fmt.Errorf("bad fake outcome %T", v)
	}
}

func insertInstrument(t *testing.T, mgr *db.DBManager, mic, ticker, name, currency string, opts ...func(*insertOpts)) int64 {
	t.Helper()
	o := insertOpts{assetClass: "EQUITY", pref: "AUTO", quantityUnit: "UNIT"}
	for _, fn := range opts {
		fn(&o)
	}
	var isin, yf any
	if o.isin != "" {
		isin = o.isin
	}
	if o.yfSymbol != "" {
		yf = o.yfSymbol
	}
	res, err := mgr.DB().ExecContext(context.Background(),
		`INSERT INTO instruments (isin, exchange_mic, ticker, name, asset_class, currency, quantity_unit, yfinance_symbol, preferred_provider)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		isin, mic, ticker, name, o.assetClass, currency, o.quantityUnit, yf, o.pref)
	if err != nil {
		t.Fatalf("insert instrument %s: %v", ticker, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

type insertOpts struct {
	isin, yfSymbol, pref, assetClass, quantityUnit string
}

func withPref(p string) func(*insertOpts) { return func(o *insertOpts) { o.pref = p } }

func seedOpenPositions(t *testing.T, mgr *db.DBManager, instrumentIDs ...int64) {
	t.Helper()
	var accID int64
	err := mgr.DB().QueryRowContext(context.Background(),
		`SELECT id FROM accounts WHERE is_archived = 0 ORDER BY id LIMIT 1`).Scan(&accID)
	if err != nil {
		accID = insertAccount(t, mgr, "Main Brokerage")
	}
	for _, id := range instrumentIDs {
		insertTransaction(t, mgr, accID, id, "BUY", 100_000_000, "2026-01-05")
	}
}
func withISIN(v string) func(*insertOpts)         { return func(o *insertOpts) { o.isin = v } }
func withAsset(v string) func(*insertOpts)        { return func(o *insertOpts) { o.assetClass = v } }
func withYFSymbol(v string) func(*insertOpts)     { return func(o *insertOpts) { o.yfSymbol = v } }
func withQuantityUnit(v string) func(*insertOpts) { return func(o *insertOpts) { o.quantityUnit = v } }

func TestResolveSymbols(t *testing.T) {
	t.Parallel()
	yfCases := []struct{ mic, ticker, override, want string }{
		{"XWAR", "PKN", "", "PKN.WA"},
		{"XWAR", "CDR.WA", "", "CDR.WA"},
		{"XLON", "VWRL", "", "VWRL.L"},
		{"XETR", "IWDA", "", "IWDA.DE"},
		{"XNAS", "AAPL", "", "AAPL"},
		{"XNYS", "BRK-B", "", "BRK-B"},
		{"XWAR", "CUSTOM", "CUSTOM-OVERRIDE.WA", "CUSTOM-OVERRIDE.WA"},
	}
	for _, c := range yfCases {
		inst := MarketInstrument{ExchangeMIC: c.mic, Ticker: c.ticker, YfinanceSymbol: c.override}
		if got := ResolveYFinanceSymbol(inst); got != c.want {
			t.Errorf("yfinance %s/%s = %q want %q", c.mic, c.ticker, got, c.want)
		}
	}
	inst := MarketInstrument{ExchangeMIC: "XWAR", Ticker: "VUAA", ISIN: "IE00BFMXXD54", AssetClass: "ETF"}
	cands := CandidateYFinanceSymbols(inst)
	if len(cands) < 2 || cands[0] != "VUAA.WA" || cands[1] != "VUAA.L" {
		t.Errorf("candidates = %v", cands)
	}
}

func TestYFinanceProviderScalesPence(t *testing.T) {
	t.Parallel()
	inst := MarketInstrument{ID: 1, ExchangeMIC: "XLON", Ticker: "AZN", Name: "AstraZeneca", Currency: "GBP", AssetClass: "EQUITY", PreferredProvider: PreferredAuto}
	fake := &fakeYFFetcher{responses: map[string]any{
		"AZN.L": RawYFinanceHistory{
			Currency: "GBp",
			Prices: []RawPriceRow{
				{Date: "2026-11-30", Open: 10000.0, High: 10250.5, Low: 9950.0, Close: 10125.25, Volume: 500000},
				{Date: "2026-12-01", Open: math.NaN(), High: 10300.0, Low: 10100.0, Close: 10200.0, Volume: 410000},
				{Date: "2026-12-02", Open: 0, High: 0, Low: 0, Close: math.NaN(), Volume: 0},
			},
			Dividends: []RawDividendRow{{Date: "2026-12-01", Amount: 150.0}, {Date: "2026-11-30", Amount: 0.0}},
			Splits:    []RawSplitRow{{Date: "2026-12-01", Ratio: 2.5}},
		},
	}}
	provider := &YFinanceProvider{Fetcher: fake}
	result, err := provider.Fetch(context.Background(), inst, "2026-11-30", "2026-12-05")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Prices) != 2 {
		t.Fatalf("prices = %+v", result.Prices)
	}
	p0 := result.Prices[0]
	if p0.PriceDate != "2026-11-30" || p0.Currency != "GBP" || deref(p0.OpenMicros) != 100_000_000 ||
		deref(p0.HighMicros) != 102_505_000 || p0.CloseMicros != 101_252_500 || deref(p0.Volume) != 500000 ||
		p0.Source != SourceYFinance {
		t.Errorf("p0 = %+v", p0)
	}
	p1 := result.Prices[1]
	if p1.OpenMicros != nil || p1.CloseMicros != 102_000_000 {
		t.Errorf("p1 = %+v", p1)
	}
	if len(result.Dividends) != 1 || result.Dividends[0].AmountMicros != 1_500_000 || result.Dividends[0].Currency != "GBP" {
		t.Errorf("dividends = %+v", result.Dividends)
	}
	if len(result.Splits) != 1 || result.Splits[0].RatioE6 != 2_500_000 {
		t.Errorf("splits = %+v", result.Splits)
	}
	if result.ResolvedSymbol == nil || *result.ResolvedSymbol != "AZN.L" {
		t.Errorf("resolved = %v", result.ResolvedSymbol)
	}
}

func TestYFinanceProviderConvertsQuantityUnits(t *testing.T) {
	t.Parallel()
	fake := &fakeYFFetcher{responses: map[string]any{
		"GC=F": RawYFinanceHistory{
			Currency: "USD",
			Prices:   []RawPriceRow{{Date: "2026-12-01", Open: 1555.17384, Close: 3110.34768}},
		},
		"XAU.L": RawYFinanceHistory{
			Currency: "GBp",
			Prices:   []RawPriceRow{{Date: "2026-12-01", Open: 155517.384, Close: 311034.768}},
		},
		"XAUOZ": RawYFinanceHistory{
			Currency: "USD",
			Prices:   []RawPriceRow{{Date: "2026-12-01", Open: 2500.0, Close: 2500.0}},
		},
	}}
	provider := &YFinanceProvider{Fetcher: fake}
	cases := []struct {
		name         string
		inst         MarketInstrument
		start, end   string
		wantCurrency string
		wantOpen     int64
		wantClose    int64
	}{
		{
			name: "gram usd",
			inst: MarketInstrument{ID: 1, ExchangeMIC: "XXXX", Ticker: "XAU", Name: "Physical Gold (g)", Currency: "USD",
				QuantityUnit: "GRAM", AssetClass: "GOLD", YfinanceSymbol: "GC=F", PreferredProvider: PreferredAuto},
			start: "2026-12-01", end: "2026-12-02", wantCurrency: "USD", wantOpen: 50_000_000, wantClose: 100_000_000,
		},
		{
			name: "gram gbp pence",
			inst: MarketInstrument{ID: 2, ExchangeMIC: "XLON", Ticker: "XAU", Name: "Physical Gold (g)", Currency: "GBP",
				QuantityUnit: "GRAM", AssetClass: "GOLD", YfinanceSymbol: "XAU.L", PreferredProvider: PreferredAuto},
			start: "2026-12-01", end: "2026-12-02", wantCurrency: "GBP", wantOpen: 50_000_000, wantClose: 100_000_000,
		},
		{
			name: "troy ounce unaffected",
			inst: MarketInstrument{ID: 3, ExchangeMIC: "XNYS", Ticker: "XAUOZ", Name: "Physical Gold (oz)", Currency: "USD",
				QuantityUnit: "TROY_OZ", AssetClass: "GOLD", YfinanceSymbol: "XAUOZ", PreferredProvider: PreferredAuto},
			start: "2026-12-01", end: "2026-12-02", wantCurrency: "USD", wantOpen: 2_500_000_000, wantClose: 2_500_000_000,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := provider.Fetch(context.Background(), tc.inst, tc.start, tc.end)
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Prices) != 1 {
				t.Fatalf("prices = %+v", result.Prices)
			}
			p := result.Prices[0]
			if p.Currency != tc.wantCurrency || deref(p.OpenMicros) != tc.wantOpen || p.CloseMicros != tc.wantClose {
				t.Fatalf("price = %+v", p)
			}
		})
	}
}

func TestMarketInstrumentFromRowQuantityUnitDefault(t *testing.T) {
	t.Parallel()
	if got := MarketInstrumentFromRow(sqlcdb.Instrument{AssetClass: "GOLD", PreferredProvider: "AUTO"}); got.QuantityUnit != "UNIT" {
		t.Errorf("empty quantity_unit = %q, want UNIT", got.QuantityUnit)
	}
	if got := MarketInstrumentFromRow(sqlcdb.Instrument{AssetClass: "GOLD", QuantityUnit: " gram ", PreferredProvider: "AUTO"}); got.QuantityUnit != "GRAM" {
		t.Errorf("normalized quantity_unit = %q, want GRAM", got.QuantityUnit)
	}
}

func deref(p *int64) int64 {
	if p == nil {
		return -1
	}
	return *p
}

func writeFakeYFinanceScript(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake_yfinance.sh")
	script := "#!/bin/sh\n" +
		"for a in \"$@\"; do if [ \"$a\" = \"FAIL\" ]; then echo boom >&2; exit 3; fi; done\n" +
		"echo '{\"prices\":[{\"date\":\"2026-12-01\",\"open\":10,\"high\":11,\"low\":9,\"close\":10.5,\"volume\":100}],\"dividends\":[{\"date\":\"2026-12-01\",\"amount\":0.25}],\"splits\":[],\"currency\":\"USD\"}'\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestYFinanceSubprocessFetcher(t *testing.T) {
	t.Parallel()
	script := writeFakeYFinanceScript(t)
	fetcher := &SubprocessYFinanceFetcher{Command: script, Timeout: 5 * time.Second}
	if !fetcher.Available() {
		t.Fatalf("script should be available")
	}
	raw, err := fetcher.FetchHistory(context.Background(), "AAPL", "2026-12-01", "2026-12-31")
	if err != nil {
		t.Fatal(err)
	}
	if len(raw.Prices) != 1 || raw.Currency != "USD" {
		t.Errorf("raw = %+v", raw)
	}
	inst := MarketInstrument{ExchangeMIC: "XNAS", Ticker: "AAPL", Currency: "USD", AssetClass: "EQUITY"}
	provider := &YFinanceProvider{Fetcher: fetcher}
	result, err := provider.Fetch(context.Background(), inst, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Prices) != 1 || result.Prices[0].CloseMicros != 10_500_000 || len(result.Dividends) != 1 {
		t.Errorf("result = %+v", result)
	}
	if _, err := fetcher.FetchHistory(context.Background(), "FAIL", "", ""); err == nil ||
		!strings.Contains(err.Error(), "boom") {
		t.Errorf("fail err = %v", err)
	}
	empty := &SubprocessYFinanceFetcher{}
	if empty.Available() {
		t.Errorf("empty cmd should be unavailable")
	}
	if _, err := empty.FetchHistory(context.Background(), "AAPL", "", ""); err == nil ||
		!strings.Contains(err.Error(), "PINGFIN_YFINANCE_CMD") {
		t.Errorf("empty err = %v", err)
	}
}

func TestIncrementalSyncUpsertsAndCursor(t *testing.T) {
	mgr, _ := newTestManager(t)
	aaplID := insertInstrument(t, mgr, "XNAS", "AAPL", "Apple Inc.", "USD")
	seedOpenPositions(t, mgr, aaplID)

	first := &fakeYFFetcher{responses: map[string]any{
		"AAPL": RawYFinanceHistory{
			Currency: "USD",
			Prices: []RawPriceRow{
				{Date: "2026-12-01", Open: 230.0, High: 232.0, Low: 229.5, Close: 231.25, Volume: 1000000},
				{Date: "2026-12-02", Open: 231.5, High: 233.0, Low: 231.0, Close: 232.50, Volume: 1100000},
			},
			Dividends: []RawDividendRow{{Date: "2026-12-02", Amount: 0.25}},
			Splits:    []RawSplitRow{{Date: "2026-12-02", Ratio: 4.0}},
		},
	}}
	summary1, err := SyncMarketData(context.Background(), mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate: "2026-12-04", YFinanceFetcher: first, Log: func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary1.InstrumentsSynced != 1 || summary1.PricesWritten != 2 || summary1.DividendsWritten != 1 ||
		summary1.SplitsWritten != 1 || summary1.RowsWritten != 4 {
		t.Fatalf("summary1 = %+v", summary1)
	}
	if len(first.calls) == 0 || first.calls[0] != [3]string{"AAPL", "", "2026-12-04"} {
		t.Fatalf("calls1 = %v", first.calls)
	}
	second := &fakeYFFetcher{responses: map[string]any{
		"AAPL": RawYFinanceHistory{
			Currency: "USD",
			Prices:   []RawPriceRow{{Date: "2026-12-03", Open: 232.5, High: 235.0, Low: 232.0, Close: 234.00, Volume: 950000}},
		},
	}}
	summary2, err := SyncMarketData(context.Background(), mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate: "2026-12-04", YFinanceFetcher: second, Log: func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary2.InstrumentsSynced != 1 || summary2.PricesWritten != 1 {
		t.Fatalf("summary2 = %+v", summary2)
	}
	if len(second.calls) == 0 || second.calls[0] != [3]string{"AAPL", "2026-12-03", "2026-12-04"} {
		t.Fatalf("calls2 = %v", second.calls)
	}
	var closes []int64
	rows, err := mgr.DB().QueryContext(context.Background(), "SELECT close_micros FROM market_prices WHERE instrument_id = ? ORDER BY price_date", aaplID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var c int64
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		closes = append(closes, c)
	}
	want := []int64{231_250_000, 232_500_000, 234_000_000}
	if fmt.Sprint(closes) != fmt.Sprint(want) {
		t.Errorf("closes = %v want %v", closes, want)
	}
	var divMicros, splitE6 int64
	if err := mgr.DB().QueryRowContext(context.Background(), "SELECT amount_micros FROM market_dividends WHERE instrument_id = ?", aaplID).Scan(&divMicros); err != nil {
		t.Fatal(err)
	}
	if err := mgr.DB().QueryRowContext(context.Background(), "SELECT ratio_e6 FROM market_splits WHERE instrument_id = ?", aaplID).Scan(&splitE6); err != nil {
		t.Fatal(err)
	}
	if divMicros != 250_000 || splitE6 != 4_000_000 {
		t.Errorf("div=%d split=%d", divMicros, splitE6)
	}
}

func TestSyncMarketDataFetchesBenchmarksWithoutInstruments(t *testing.T) {
	mgr, _ := newTestManager(t)
	defs := benchmarks.FilterByKeys(benchmarks.DefaultKeys())
	responses := make(map[string]any, len(defs))
	for _, def := range defs {
		responses[def.YFinanceSymbol] = RawYFinanceHistory{
			Currency: def.Currency,
			Prices:   []RawPriceRow{{Date: "2026-12-03", Close: 100}},
		}
	}
	first := &fakeYFFetcher{responses: responses}
	summary, err := SyncMarketData(context.Background(), mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate: "2026-12-04", YFinanceFetcher: first, Log: func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary.InstrumentsTotal != 0 || summary.BenchmarksTotal != len(defs) ||
		summary.BenchmarksSynced != len(defs) || summary.BenchmarksFailed != 0 ||
		summary.BenchmarkPricesWritten != int64(len(defs)) || summary.RowsWritten != int64(len(defs)) {
		t.Fatalf("summary = %+v", summary)
	}
	if len(summary.BenchmarkOutcomes) != len(defs) {
		t.Fatalf("benchmark outcomes = %d want %d", len(summary.BenchmarkOutcomes), len(defs))
	}
	var closeMicros int64
	var symbol, currency, source string
	if err := mgr.DB().QueryRowContext(context.Background(),
		"SELECT close_micros, symbol, currency, source FROM benchmark_prices WHERE benchmark_key = 'wig20' AND price_date = '2026-12-03'",
	).Scan(&closeMicros, &symbol, &currency, &source); err != nil {
		t.Fatalf("read benchmark price: %v", err)
	}
	if closeMicros != 100_000_000 || symbol != "ETFBW20TR.WA" || currency != "PLN" || source != "YFINANCE" {
		t.Fatalf("benchmark row = %d %s %s %s", closeMicros, symbol, currency, source)
	}
	second := &fakeYFFetcher{responses: responses}
	summary2, err := SyncMarketData(context.Background(), mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate: "2026-12-04", YFinanceFetcher: second, Log: func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary2.BenchmarksUpToDate != len(defs) || summary2.RowsWritten != 0 {
		t.Fatalf("summary2 = %+v", summary2)
	}
	foundCursor := false
	for _, call := range second.calls {
		if call == [3]string{"ETFBW20TR.WA", "2026-12-04", "2026-12-04"} {
			foundCursor = true
			break
		}
	}
	if !foundCursor {
		t.Fatalf("benchmark incremental cursor missing: %v", second.calls)
	}
}

func TestSyncBenchmarkResetsHistoryOnProviderSymbolChange(t *testing.T) {
	cases := []struct {
		name      string
		oldSymbol string
	}{
		{name: "legacy empty symbol", oldSymbol: ""},
		{name: "previous provider symbol", oldSymbol: "MWIG40.WA"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mgr, _ := newTestManager(t)
			ctx := context.Background()
			if _, err := db.SaveMarketDataSettings(ctx, mgr.Queries(), db.MarketDataSettingsUpdate{
				MarketDataProvider: db.ProviderYfinance,
				ReportingCurrency:  db.CurrencyPLN,
				EnabledBenchmarks:  []db.BenchmarkConfig{{Key: "mwig40", Symbol: "ETFBM40TR.WA", Label: "mWIG40 (Warsaw)", Currency: "PLN"}},
			}); err != nil {
				t.Fatal(err)
			}
			exec(t, mgr, `
				INSERT INTO benchmark_prices (benchmark_key, symbol, price_date, close_micros, currency, source)
				VALUES ('mwig40', ?, '2024-01-02', 11114790000, 'PLN', 'YFINANCE'),
				       ('mwig40', ?, '2024-12-31', 185500000, 'PLN', 'YFINANCE')`, tc.oldSymbol, tc.oldSymbol)

			var calls [][3]string
			fetcher := YFinanceFetcherFunc(func(_ context.Context, symbol, start, end string) (RawYFinanceHistory, error) {
				calls = append(calls, [3]string{symbol, start, end})
				if symbol != "ETFBM40TR.WA" {
					return RawYFinanceHistory{}, nil
				}
				return RawYFinanceHistory{
					Currency: "PLN",
					Prices: []RawPriceRow{
						{Date: "2024-01-02", Close: 150.0},
						{Date: "2024-12-31", Close: 185.5},
						{Date: "2025-06-30", Close: 200.0},
					},
				}, nil
			})
			summary, err := SyncMarketData(ctx, mgr.DB(), mgr.Queries(), MarketSyncOptions{
				AsOfDate: "2026-12-04", YFinanceFetcher: fetcher, Log: func(string, ...any) {},
			})
			if err != nil {
				t.Fatal(err)
			}
			if summary.BenchmarksSynced != 1 || summary.BenchmarkPricesWritten != 3 || summary.RowsWritten != 3 {
				t.Fatalf("summary = %+v", summary)
			}
			if len(calls) != 1 || calls[0] != [3]string{"ETFBM40TR.WA", "", "2026-12-04"} {
				t.Fatalf("full backfill calls = %v", calls)
			}
			var count int
			if err := mgr.DB().QueryRowContext(ctx,
				"SELECT COUNT(*) FROM benchmark_prices WHERE benchmark_key = 'mwig40' AND symbol = 'ETFBM40TR.WA'").Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != 3 {
				t.Fatalf("mwig40 rows with new symbol = %d want 3", count)
			}
			var oldCount int
			if err := mgr.DB().QueryRowContext(ctx,
				"SELECT COUNT(*) FROM benchmark_prices WHERE benchmark_key = 'mwig40' AND close_micros = 11114790000").Scan(&oldCount); err != nil {
				t.Fatal(err)
			}
			if oldCount != 0 {
				t.Fatalf("stale mwig40 rows remaining = %d want 0", oldCount)
			}
			var firstClose int64
			if err := mgr.DB().QueryRowContext(ctx,
				"SELECT close_micros FROM benchmark_prices WHERE benchmark_key = 'mwig40' AND price_date = '2024-01-02'").Scan(&firstClose); err != nil {
				t.Fatal(err)
			}
			if firstClose != 150_000_000 {
				t.Fatalf("backfilled 2024-01-02 close = %d want 150000000", firstClose)
			}

			calls = nil
			summary2, err := SyncMarketData(ctx, mgr.DB(), mgr.Queries(), MarketSyncOptions{
				AsOfDate: "2026-12-04", YFinanceFetcher: fetcher, Log: func(string, ...any) {},
			})
			if err != nil {
				t.Fatal(err)
			}
			if summary2.BenchmarksUpToDate != 1 || summary2.BenchmarkPricesWritten != 0 {
				t.Fatalf("summary2 = %+v", summary2)
			}
			if len(calls) != 1 || calls[0] != [3]string{"ETFBM40TR.WA", "2025-07-01", "2026-12-04"} {
				t.Fatalf("incremental calls after reset = %v", calls)
			}
		})
	}
}

func TestSyncBenchmarkRespectsEnabledSettingsAndKeepsDeselectedHistory(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	allDefs := benchmarks.All()
	responses := make(map[string]any, len(allDefs))
	for _, def := range allDefs {
		responses[def.YFinanceSymbol] = RawYFinanceHistory{
			Currency: def.Currency,
			Prices:   []RawPriceRow{{Date: "2026-12-03", Close: 100}},
		}
	}

	first := &fakeYFFetcher{responses: responses}
	summary, err := SyncMarketData(ctx, mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate: "2026-12-04", YFinanceFetcher: first, Log: func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary.BenchmarksTotal != 4 || summary.BenchmarksSynced != 4 {
		t.Fatalf("default sync summary = %+v", summary)
	}
	for _, call := range first.calls {
		if call[0] == "^N225" || call[0] == "ETFBM40TR.WA" {
			t.Fatalf("default sync fetched non-default benchmark: %v", call)
		}
	}

	if _, err := db.SaveMarketDataSettings(ctx, mgr.Queries(), db.MarketDataSettingsUpdate{
		MarketDataProvider: db.ProviderYfinance,
		ReportingCurrency:  db.CurrencyPLN,
		EnabledBenchmarks:  []db.BenchmarkConfig{{Key: "nikkei225", Symbol: "^N225", Label: "Nikkei 225 (Japan)", Currency: "JPY"}},
	}); err != nil {
		t.Fatal(err)
	}

	second := &fakeYFFetcher{responses: responses}
	summary2, err := SyncMarketData(ctx, mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate: "2026-12-04", YFinanceFetcher: second, Log: func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary2.BenchmarksTotal != 1 || summary2.BenchmarksSynced != 1 || len(second.calls) != 1 || second.calls[0][0] != "^N225" {
		t.Fatalf("configured sync summary=%+v calls=%v", summary2, second.calls)
	}

	var keptWig int
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM benchmark_prices WHERE benchmark_key = 'wig20'").Scan(&keptWig); err != nil {
		t.Fatal(err)
	}
	if keptWig != 1 {
		t.Fatalf("deselected wig20 history count = %d want 1", keptWig)
	}
	var nikkeiRows int
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM benchmark_prices WHERE benchmark_key = 'nikkei225'").Scan(&nikkeiRows); err != nil {
		t.Fatal(err)
	}
	if nikkeiRows != 1 {
		t.Fatalf("nikkei225 rows = %d want 1", nikkeiRows)
	}
}

func TestSyncBenchmarkPanicIsolationContinuesRemaining(t *testing.T) {
	mgr, _ := newTestManager(t)
	defs := benchmarks.FilterByKeys(benchmarks.DefaultKeys())
	var logs []string
	fetcher := YFinanceFetcherFunc(func(_ context.Context, symbol, _, _ string) (RawYFinanceHistory, error) {
		if symbol == "ETFBW20TR.WA" {
			panic("benchmark provider exploded")
		}
		for _, def := range defs {
			if def.YFinanceSymbol == symbol {
				return RawYFinanceHistory{
					Currency: def.Currency,
					Prices:   []RawPriceRow{{Date: "2026-12-03", Close: 100}},
				}, nil
			}
		}
		return RawYFinanceHistory{}, nil
	})
	summary, err := SyncMarketData(context.Background(), mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate: "2026-12-04", YFinanceFetcher: fetcher,
		Log: func(msg string, args ...any) { logs = append(logs, fmt.Sprintf(msg, args...)) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary.BenchmarksTotal != len(defs) || summary.BenchmarksFailed != 1 ||
		summary.BenchmarksSynced != len(defs)-1 || summary.BenchmarkPricesWritten != int64(len(defs)-1) {
		t.Fatalf("summary = %+v", summary)
	}
	var failed *BenchmarkSyncOutcome
	for i := range summary.BenchmarkOutcomes {
		if summary.BenchmarkOutcomes[i].BenchmarkKey == "wig20" {
			failed = &summary.BenchmarkOutcomes[i]
			break
		}
	}
	if failed == nil || failed.Status != "failed" || failed.Error == nil ||
		!strings.Contains(*failed.Error, "benchmark provider exploded") {
		t.Fatalf("wig20 outcome = %+v", failed)
	}
	var count int
	if err := mgr.DB().QueryRowContext(context.Background(),
		"SELECT COUNT(*) FROM benchmark_prices WHERE benchmark_key = 'sp500'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("sp500 rows = %d want 1", count)
	}
	foundLog := false
	for _, entry := range logs {
		if strings.Contains(entry, "unexpected error syncing benchmark") &&
			strings.Contains(entry, "wig20") && strings.Contains(entry, "benchmark provider exploded") {
			foundLog = true
			break
		}
	}
	if !foundLog {
		t.Fatalf("warn logs = %v", logs)
	}
}

func TestSyncThrottlesAcrossInstrumentBenchmarkBoundary(t *testing.T) {
	mgr, _ := newTestManager(t)
	pknID := insertInstrument(t, mgr, "XWAR", "PKN", "Orlen", "PLN")
	seedOpenPositions(t, mgr, pknID)
	defs := benchmarks.FilterByKeys(benchmarks.DefaultKeys())
	var events []string
	fetcher := YFinanceFetcherFunc(func(_ context.Context, symbol, _, _ string) (RawYFinanceHistory, error) {
		events = append(events, "fetch:"+symbol)
		if symbol == "PKN.WA" {
			return RawYFinanceHistory{Currency: "PLN", Prices: []RawPriceRow{{Date: "2026-12-03", Close: 60}}}, nil
		}
		for _, def := range defs {
			if def.YFinanceSymbol == symbol {
				return RawYFinanceHistory{
					Currency: def.Currency,
					Prices:   []RawPriceRow{{Date: "2026-12-03", Close: 100}},
				}, nil
			}
		}
		return RawYFinanceHistory{}, nil
	})
	var sleeps int
	summary, err := SyncMarketData(context.Background(), mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate:           "2026-12-04",
		YFinanceFetcher:    fetcher,
		MinRequestInterval: time.Second,
		Sleep: func(context.Context, time.Duration) error {
			sleeps++
			events = append(events, "sleep")
			return nil
		},
		Log: func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary.InstrumentsSynced != 1 || summary.BenchmarksSynced != len(defs) {
		t.Fatalf("summary = %+v", summary)
	}
	if len(events) < 3 || events[0] != "fetch:PKN.WA" || events[1] != "sleep" || events[2] != "fetch:ETFBW20TR.WA" {
		t.Fatalf("events = %v", events)
	}
	if sleeps != len(defs) {
		t.Fatalf("sleeps = %d want %d (events=%v)", sleeps, len(defs), events)
	}
}

func TestSyncFailureIsolationAndManual(t *testing.T) {
	mgr, path := newTestManager(t)
	badID := insertInstrument(t, mgr, "XNAS", "BROKEN", "Broken Corp", "USD")
	manualID := insertInstrument(t, mgr, "XWAR", "DELISTED", "Delisted Co", "PLN", withPref("MANUAL"))
	okID := insertInstrument(t, mgr, "XETR", "IWDA", "iShares Core MSCI World", "EUR")
	seedOpenPositions(t, mgr, badID, manualID, okID)

	exec(t, mgr, `INSERT INTO manual_prices (instrument_id, price_date, price_micros, currency, notes) VALUES (?, '2026-12-01', 42000000, 'PLN', 'Manual override')`, manualID)

	yf := &fakeYFFetcher{responses: map[string]any{
		"BROKEN":  &YFinanceFetchError{Msg: "404 symbol not found"},
		"IWDA.DE": RawYFinanceHistory{Currency: "EUR", Prices: []RawPriceRow{{Date: "2026-12-03", Open: 95.0, High: 96.0, Low: 94.5, Close: 95.80, Volume: 200000}}},
	}}

	coord := NewCoordinator(path, mgr.Queries())
	active, err := coord.StartRun(context.Background(), JobPrices, TriggerCLI)
	if err != nil {
		t.Fatal(err)
	}
	defer active.Release()
	summary, err := SyncMarketData(context.Background(), mgr.DB(), mgr.Queries(), MarketSyncOptions{
		ActiveRun: active, AsOfDate: "2026-12-04",
		YFinanceFetcher: yf, Log: func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := active.Finish(context.Background(), RunSucceeded, FinishOptions{
		RowsWritten: &summary.RowsWritten, Summary: summaryToMap(summary),
	}); err != nil {
		t.Fatal(err)
	}

	if summary.InstrumentsTotal != 3 || summary.InstrumentsSynced != 1 || summary.InstrumentsSkipped != 1 ||
		summary.InstrumentsFailed != 1 || summary.RowsWritten != 1 {
		t.Fatalf("summary = %+v", summary)
	}
	byID := map[int64]InstrumentSyncOutcome{}
	for _, o := range summary.Outcomes {
		byID[o.InstrumentID] = o
	}
	if byID[badID].Status != "failed" || byID[badID].Error == nil ||
		!strings.Contains(*byID[badID].Error, "YFINANCE") {
		t.Errorf("bad outcome = %+v", byID[badID])
	}
	if byID[manualID].Status != "skipped_manual" {
		t.Errorf("manual outcome = %+v", byID[manualID])
	}
	if byID[okID].Status != "synced" || byID[okID].ProviderUsed == nil || *byID[okID].ProviderUsed != "YFINANCE" {
		t.Errorf("ok outcome = %+v", byID[okID])
	}
	var manualMicros int64
	if err := mgr.DB().QueryRowContext(context.Background(), "SELECT price_micros FROM manual_prices WHERE instrument_id = ?", manualID).Scan(&manualMicros); err != nil {
		t.Fatal(err)
	}
	if manualMicros != 42_000_000 {
		t.Errorf("manual micros = %d", manualMicros)
	}
	status, err := coord.GetLatestStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status.LatestRun == nil || status.LatestRun.Status != RunSucceeded || status.LatestRun.RowsWritten != 1 {
		t.Errorf("status = %+v", status.LatestRun)
	}
}

func TestSyncUCITSETFFallbackPersistsAndNoData(t *testing.T) {
	mgr, _ := newTestManager(t)
	vuaaID := insertInstrument(t, mgr, "XWAR", "VUAA", "Vanguard S&P 500 UCITS ETF", "PLN", withISIN("IE00BFMXXD54"), withAsset("ETF"))
	deadID := insertInstrument(t, mgr, "XNAS", "DEAD", "Delisted Corp", "USD")
	seedOpenPositions(t, mgr, vuaaID, deadID)

	fetcher := &fakeYFFetcher{responses: map[string]any{
		"VUAA.WA": RawYFinanceHistory{Prices: []RawPriceRow{}, Currency: "PLN"},
		"VUAA.L":  RawYFinanceHistory{Prices: []RawPriceRow{{Date: "2026-06-15", Close: "141.92"}}, Currency: "USD"},
		"DEAD":    RawYFinanceHistory{Prices: []RawPriceRow{}, Currency: "USD"},
	}}
	summary, err := SyncMarketData(context.Background(), mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate: "2026-06-15", YFinanceFetcher: fetcher, Log: func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[int64]InstrumentSyncOutcome{}
	for _, o := range summary.Outcomes {
		byID[o.InstrumentID] = o
	}
	if byID[vuaaID].Status != "synced" || byID[vuaaID].ResolvedSymbol == nil || *byID[vuaaID].ResolvedSymbol != "VUAA.L" ||
		byID[vuaaID].PricesWritten != 1 {
		t.Errorf("vuaa = %+v", byID[vuaaID])
	}
	if byID[deadID].Status != "no_data" || summary.InstrumentsNoData != 1 {
		t.Errorf("dead = %+v summary=%+v", byID[deadID], summary)
	}
	var sym sql.NullString
	if err := mgr.DB().QueryRowContext(context.Background(), "SELECT yfinance_symbol FROM instruments WHERE id = ?", vuaaID).Scan(&sym); err != nil {
		t.Fatal(err)
	}
	if !sym.Valid || sym.String != "VUAA.L" {
		t.Errorf("persisted symbol = %v", sym)
	}
}

func TestResolveProviderChainModes(t *testing.T) {
	t.Parallel()
	autoInst := MarketInstrument{PreferredProvider: PreferredAuto}
	if chain := ResolveProviderChain(autoInst, db.DefaultMarketDataSettings(), true); len(chain) != 1 || chain[0] != SourceYFinance {
		t.Errorf("auto avail=true -> %v", chain)
	}
	if chain := ResolveProviderChain(autoInst, db.DefaultMarketDataSettings(), false); len(chain) != 0 {
		t.Errorf("auto avail=false -> %v", chain)
	}
	manual := MarketInstrument{PreferredProvider: PreferredManual}
	if chain := ResolveProviderChain(manual, db.DefaultMarketDataSettings(), true); len(chain) != 0 {
		t.Errorf("manual chain = %v", chain)
	}
	yfOverride := MarketInstrument{PreferredProvider: PreferredYFinance}
	if chain := ResolveProviderChain(yfOverride, db.DefaultMarketDataSettings(), false); len(chain) != 0 {
		t.Errorf("yfinance override without yfinance = %v", chain)
	}
	if chain := ResolveProviderChain(yfOverride, db.DefaultMarketDataSettings(), true); len(chain) != 1 || chain[0] != SourceYFinance {
		t.Errorf("yfinance override chain = %v", chain)
	}
}

func TestCLIPricesYFinance(t *testing.T) {
	t.Setenv("PINGFIN_YFINANCE_CMD", "")
	mgr, path := newTestManager(t)
	pknID := insertInstrument(t, mgr, "XWAR", "PKN", "Orlen", "PLN")
	seedOpenPositions(t, mgr, pknID)
	yf := &fakeYFFetcher{responses: map[string]any{
		"PKN.WA": RawYFinanceHistory{
			Currency: "PLN",
			Prices:   []RawPriceRow{{Date: "2026-12-03", Open: 60.0, High: 61.5, Low: 59.8, Close: 61.25, Volume: 750000}},
		},
	}}
	code, stdout, stderr := runCLI(t, []string{"prices", "--db", path}, CLIOptions{YFinanceFetcher: yf})
	if code != 0 {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "status=succeeded") || !strings.Contains(stdout, "rows_written=1") {
		t.Fatalf("stdout = %q", stdout)
	}
	status, err := GetLatestStatusForPath(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if status.LatestRun == nil || status.LatestRun.JobType != JobPrices || status.LatestRun.RowsWritten != 1 {
		t.Errorf("latest = %+v", status.LatestRun)
	}
	summary := ParseSummary(*status.LatestRun)
	prices, _ := summary["PRICES"].(map[string]any)
	if prices == nil || prices["rows_written"] != float64(1) || prices["instruments_synced"] != float64(1) {
		t.Errorf("summary PRICES = %v", summary)
	}
}

func TestEnsureETLSchemaAddsBenchmarkPricesOnUpgrade(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	if _, err := mgr.DB().ExecContext(ctx, "DROP TABLE benchmark_prices"); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.DB().ExecContext(ctx, "PRAGMA user_version = 6"); err != nil {
		t.Fatal(err)
	}
	if err := ensureETLSchema(ctx, mgr); err != nil {
		t.Fatalf("ensureETLSchema: %v", err)
	}
	for _, name := range []string{"benchmark_prices", "idx_benchmark_prices_date"} {
		var n int
		if err := mgr.DB().QueryRowContext(ctx,
			"SELECT COUNT(*) FROM sqlite_master WHERE name = ?", name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("schema object %q missing after ensureETLSchema (n=%d)", name, n)
		}
	}
	var version int
	if err := mgr.DB().QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != db.SchemaUserVersion {
		t.Fatalf("user_version = %d want %d", version, db.SchemaUserVersion)
	}
}

func TestEnsureETLSchemaRepairsMissingBenchmarkIndex(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	if _, err := mgr.DB().ExecContext(ctx, "DROP INDEX idx_benchmark_prices_date"); err != nil {
		t.Fatal(err)
	}
	if err := ensureETLSchema(ctx, mgr); err != nil {
		t.Fatalf("ensureETLSchema: %v", err)
	}
	var n int
	if err := mgr.DB().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_benchmark_prices_date'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("idx_benchmark_prices_date count = %d want 1", n)
	}
}

func TestEnsureETLSchemaRepairsStaleUserVersion(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	if _, err := mgr.DB().ExecContext(ctx, "PRAGMA user_version = 6"); err != nil {
		t.Fatal(err)
	}
	if err := ensureETLSchema(ctx, mgr); err != nil {
		t.Fatalf("ensureETLSchema: %v", err)
	}
	var version int
	if err := mgr.DB().QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != db.SchemaUserVersion {
		t.Fatalf("user_version = %d want %d", version, db.SchemaUserVersion)
	}
}

func TestSyncBenchmarkFailsOnMissingCurrency(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	if _, err := db.SaveMarketDataSettings(ctx, mgr.Queries(), db.MarketDataSettingsUpdate{
		MarketDataProvider: db.ProviderYfinance,
		ReportingCurrency:  db.CurrencyPLN,
		EnabledBenchmarks:  []db.BenchmarkConfig{{Key: "custom.xx", Symbol: "CUSTOM.XX", Label: "Custom", Currency: ""}},
	}); err != nil {
		t.Fatal(err)
	}
	fetcher := &fakeYFFetcher{responses: map[string]any{
		"CUSTOM.XX": RawYFinanceHistory{
			Currency: "",
			Prices:   []RawPriceRow{{Date: "2026-12-03", Close: 123.45}},
		},
	}}
	summary, err := SyncMarketData(ctx, mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate: "2026-12-04", YFinanceFetcher: fetcher, Log: func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary.BenchmarksTotal != 1 || summary.BenchmarksFailed != 1 || summary.BenchmarksSynced != 0 || summary.BenchmarkPricesWritten != 0 {
		t.Fatalf("summary = %+v", summary)
	}
	if len(summary.BenchmarkOutcomes) != 1 || summary.BenchmarkOutcomes[0].Status != "failed" ||
		summary.BenchmarkOutcomes[0].Error == nil || *summary.BenchmarkOutcomes[0].Error != "missing currency for benchmark prices" {
		t.Fatalf("outcomes = %+v", summary.BenchmarkOutcomes)
	}
	var count int
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM benchmark_prices WHERE benchmark_key = 'custom.xx'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("benchmark_prices count = %d want 0", count)
	}
}

func TestSyncBenchmarkFXTopUpOnlyFetchesNewCurrencies(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	exec(t, mgr, `
		INSERT INTO fx_rates (rate_date, currency, rate_e6, table_no, source)
		VALUES ('2026-12-03', 'USD', 4000000, '001/A/NBP', 'NBP'),
		       ('2026-12-03', 'EUR', 4300000, '001/A/NBP', 'NBP')`)
	if _, err := db.SaveMarketDataSettings(ctx, mgr.Queries(), db.MarketDataSettingsUpdate{
		MarketDataProvider: db.ProviderYfinance,
		ReportingCurrency:  db.CurrencyPLN,
		EnabledBenchmarks: []db.BenchmarkConfig{
			{Key: "sp500", Symbol: "^GSPC", Label: "S&P 500 (US)", Currency: "USD"},
			{Key: "nesn.sw", Symbol: "NESN.SW", Label: "Nestle", Currency: ""},
		},
	}); err != nil {
		t.Fatal(err)
	}
	yf := &fakeYFFetcher{responses: map[string]any{
		"^GSPC":   RawYFinanceHistory{Currency: "USD", Prices: []RawPriceRow{{Date: "2026-12-03", Close: 6000}}},
		"NESN.SW": RawYFinanceHistory{Currency: "CHF", Prices: []RawPriceRow{{Date: "2026-12-03", Close: 80}}},
	}}
	var requestedURLs []string
	nbpFetcher := FetcherFunc(func(_ context.Context, url string) ([]byte, error) {
		requestedURLs = append(requestedURLs, url)
		return []byte(`{"rates":[{"no":"234/A/NBP/2026","effectiveDate":"2026-12-03","mid":4.55}]}`), nil
	})
	summary, err := SyncMarketData(ctx, mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate:        "2026-12-04",
		YFinanceFetcher: yf,
		NBPFetcher:      nbpFetcher,
		SyncBenchmarkFX: true,
		Now:             func() time.Time { return time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC) },
		Log:             func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary.BenchmarksSynced != 2 {
		t.Fatalf("summary = %+v", summary)
	}
	if len(requestedURLs) == 0 {
		t.Fatalf("expected NBP FX top-up for CHF, got no requests")
	}
	for _, u := range requestedURLs {
		if !strings.Contains(u, "/CHF/") {
			t.Errorf("unexpected NBP FX top-up URL %q (expected only CHF)", u)
		}
	}
	var chfCount int
	if err := mgr.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM fx_rates WHERE currency = 'CHF'").Scan(&chfCount); err != nil {
		t.Fatal(err)
	}
	if chfCount == 0 {
		t.Fatalf("expected CHF rate persisted in fx_rates")
	}
}
