package etl

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pingfin/internal/benchmarks"
	"pingfin/internal/db"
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

type fakeStooqFetcher struct {
	responses map[string]any
	urls      []string
}

func (f *fakeStooqFetcher) FetchText(_ context.Context, url string) (string, error) {
	f.urls = append(f.urls, url)
	keys := make([]string, 0, len(f.responses))
	for k := range f.responses {
		keys = append(keys, k)
	}
	for _, token := range keys {
		if strings.Contains(url, token) {
			switch v := f.responses[token].(type) {
			case error:
				return "", v
			case string:
				return v, nil
			}
		}
	}
	return "No data", nil
}

func insertInstrument(t *testing.T, mgr *db.DBManager, mic, ticker, name, currency string, opts ...func(*insertOpts)) int64 {
	t.Helper()
	o := insertOpts{assetClass: "EQUITY", pref: "AUTO"}
	for _, fn := range opts {
		fn(&o)
	}
	var isin, yf, sq any
	if o.isin != "" {
		isin = o.isin
	}
	if o.yfSymbol != "" {
		yf = o.yfSymbol
	}
	if o.stooqSymbol != "" {
		sq = o.stooqSymbol
	}
	res, err := mgr.DB().ExecContext(context.Background(),
		`INSERT INTO instruments (isin, exchange_mic, ticker, name, asset_class, currency, yfinance_symbol, stooq_symbol, preferred_provider)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		isin, mic, ticker, name, o.assetClass, currency, yf, sq, o.pref)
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
	isin, yfSymbol, stooqSymbol, pref, assetClass string
}

func withPref(p string) func(*insertOpts)  { return func(o *insertOpts) { o.pref = p } }
func withISIN(v string) func(*insertOpts)  { return func(o *insertOpts) { o.isin = v } }
func withAsset(v string) func(*insertOpts) { return func(o *insertOpts) { o.assetClass = v } }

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
	sqCases := []struct{ mic, ticker, override, want string }{
		{"XWAR", "PKN", "", "pkn"},
		{"XNAS", "AAPL", "", "aapl.us"},
		{"XNYS", "KO", "", "ko.us"},
		{"XLON", "VWRL", "", "vwrl.uk"},
		{"XETR", "IWDA", "", "iwda.de"},
		{"XWAR", "PKN", "pkn.pl", "pkn.pl"},
	}
	for _, c := range sqCases {
		inst := MarketInstrument{ExchangeMIC: c.mic, Ticker: c.ticker, StooqSymbol: c.override}
		if got := ResolveStooqSymbol(inst); got != c.want {
			t.Errorf("stooq %s/%s = %q want %q", c.mic, c.ticker, got, c.want)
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

func deref(p *int64) int64 {
	if p == nil {
		return -1
	}
	return *p
}

func TestStooqURLAndCSVParser(t *testing.T) {
	t.Parallel()
	config := StooqConfig{Enabled: true, BaseURL: "https://stooq.example/q/d/l/?s={symbol}&i=d", APIKey: "secret-token-123"}
	urlStr, err := BuildStooqURL(config, "pkn", "2026-12-01", "2026-12-04")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"s=pkn", "d1=20261201", "d2=20261204", "apikey=secret-token-123"} {
		if !strings.Contains(urlStr, want) {
			t.Errorf("url %q missing %q", urlStr, want)
		}
	}
	csvPayload := "Date,Open,High,Low,Close,Volume\n2026-12-01,62.10,63.50,61.80,63.20,1234567\n2026-12-02,63.20,64.00,62.90,63.75,987654\n"
	bars, err := ParseStooqCSV(csvPayload, "pln", "2026-12-02", "2026-12-04")
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 1 || bars[0].PriceDate != "2026-12-02" || bars[0].CloseMicros != 63_750_000 ||
		deref(bars[0].Volume) != 987654 || bars[0].Currency != "PLN" || bars[0].Source != SourceStooq {
		t.Errorf("bars = %+v", bars)
	}
	for _, empty := range []string{"No data\n", "Brak danych", ""} {
		b, err := ParseStooqCSV(empty, "PLN", "", "")
		if err != nil || len(b) != 0 {
			t.Errorf("empty %q -> %v %v", empty, b, err)
		}
	}
	if _, err := ParseStooqCSV("Exceeded the daily hits limit", "PLN", "", ""); err == nil ||
		!strings.Contains(err.Error(), "rate limit") {
		t.Errorf("rate limit err = %v", err)
	}
	bars2, err := ParseStooqCSV("Data,Otwarcie,Najwyzszy,Najnizszy,Zamkniecie,Wolumen\n2026-12-01,1,2,0.5,1.5,10\n", "PLN", "", "")
	if err != nil || len(bars2) != 1 || bars2[0].CloseMicros != 1_500_000 {
		t.Errorf("polish bars = %+v err=%v", bars2, err)
	}
}

func TestStooqProviderHTTPServer(t *testing.T) {
	t.Parallel()
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		_, _ = w.Write([]byte("Date,Open,High,Low,Close,Volume\n2026-12-03,180.00,185.50,179.25,184.75,450000\n"))
	}))
	defer srv.Close()
	inst := MarketInstrument{ID: 1, ExchangeMIC: "XWAR", Ticker: "CDR", Currency: "PLN", AssetClass: "EQUITY"}
	config := StooqConfig{Enabled: true, BaseURL: srv.URL + "/csv?s={symbol}&key={api_key}", APIKey: "my-custom-key", Timeout: 5 * time.Second}
	provider := NewStooqProvider(config, nil)
	result, err := provider.Fetch(context.Background(), inst, "2026-12-01", "2026-12-05")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotQuery, "s=cdr") || !strings.Contains(gotQuery, "key=my-custom-key") {
		t.Errorf("query = %q", gotQuery)
	}
	if len(result.Prices) != 1 || result.Prices[0].CloseMicros != 184_750_000 {
		t.Errorf("result = %+v", result.Prices)
	}
	disabled := NewStooqProvider(StooqConfig{Enabled: false}, nil)
	if _, err := disabled.Fetch(context.Background(), inst, "", ""); err == nil {
		t.Errorf("disabled provider should error")
	}
}

func TestStooqProvider429BoundedRetry(t *testing.T) {
	t.Parallel()
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) <= 2 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte("Date,Open,High,Low,Close,Volume\n2026-12-03,1,1,1,2,10\n"))
	}))
	defer srv.Close()
	config := StooqConfig{Enabled: true, BaseURL: srv.URL + "/csv?s={symbol}", Timeout: 5 * time.Second}
	provider := NewStooqProvider(config, nil)
	provider.Backoff = time.Millisecond
	provider.Sleep = func(_ context.Context, _ time.Duration) error { return nil }
	inst := MarketInstrument{ExchangeMIC: "XWAR", Ticker: "PKN", Currency: "PLN"}
	result, err := provider.Fetch(context.Background(), inst, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 3 || len(result.Prices) != 1 {
		t.Errorf("hits=%d prices=%+v", hits.Load(), result.Prices)
	}
}

func writeFakeYFinanceScript(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake_yfinance.sh")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"FAIL\" ]; then echo boom >&2; exit 3; fi\n" +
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
	defs := benchmarks.All()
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
	var currency, source string
	if err := mgr.DB().QueryRowContext(context.Background(),
		"SELECT close_micros, currency, source FROM benchmark_prices WHERE benchmark_key = 'wig20' AND price_date = '2026-12-03'",
	).Scan(&closeMicros, &currency, &source); err != nil {
		t.Fatalf("read benchmark price: %v", err)
	}
	if closeMicros != 100_000_000 || currency != "PLN" || source != "YFINANCE" {
		t.Fatalf("benchmark row = %d %s %s", closeMicros, currency, source)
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

func TestSyncBenchmarkPanicIsolationContinuesRemaining(t *testing.T) {
	mgr, _ := newTestManager(t)
	defs := benchmarks.All()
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
		"SELECT COUNT(*) FROM benchmark_prices WHERE benchmark_key = 'mwig40'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("mwig40 rows = %d want 1", count)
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
	insertInstrument(t, mgr, "XWAR", "PKN", "Orlen", "PLN")
	defs := benchmarks.All()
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

func TestSyncFailureIsolationFallbackManual(t *testing.T) {
	mgr, path := newTestManager(t)
	badID := insertInstrument(t, mgr, "XNAS", "BROKEN", "Broken Corp", "USD")
	fallbackID := insertInstrument(t, mgr, "XWAR", "PKN", "Orlen", "PLN")
	manualID := insertInstrument(t, mgr, "XWAR", "DELISTED", "Delisted Co", "PLN", withPref("MANUAL"))
	okID := insertInstrument(t, mgr, "XETR", "IWDA", "iShares Core MSCI World", "EUR")

	exec(t, mgr, `INSERT INTO manual_prices (instrument_id, price_date, price_micros, currency, notes) VALUES (?, '2026-12-01', 42000000, 'PLN', 'Manual override')`, manualID)
	for _, kv := range [][2]string{
		{"market_data_provider", "yfinance_with_stooq_fallback"},
		{"stooq_enabled", "1"},
		{"stooq_base_url", "https://stooq.test/q/d/l/?s={symbol}&i=d"},
		{"stooq_api_key", "api-key-from-settings"},
		{"reporting_currency", "PLN"},
	} {
		exec(t, mgr, `INSERT INTO app_settings ("key","value",is_secret,updated_at) VALUES (?, ?, 0, '2026-12-01T00:00:00Z')`, kv[0], kv[1])
	}

	yf := &fakeYFFetcher{responses: map[string]any{
		"BROKEN":  &YFinanceFetchError{Msg: "404 symbol not found"},
		"PKN.WA":  &YFinanceFetchError{Msg: "temporary timeout"},
		"IWDA.DE": RawYFinanceHistory{Currency: "EUR", Prices: []RawPriceRow{{Date: "2026-12-03", Open: 95.0, High: 96.0, Low: 94.5, Close: 95.80, Volume: 200000}}},
	}}
	sq := &fakeStooqFetcher{responses: map[string]any{
		"s=broken.us": &StooqFetchError{Msg: "upstream 503"},
		"s=pkn":       "Date,Open,High,Low,Close,Volume\n2026-12-03,60.00,61.50,59.80,61.25,750000\n",
	}}

	coord := NewCoordinator(path, mgr.Queries())
	active, err := coord.StartRun(context.Background(), JobPrices, TriggerCLI)
	if err != nil {
		t.Fatal(err)
	}
	defer active.Release()
	summary, err := SyncMarketData(context.Background(), mgr.DB(), mgr.Queries(), MarketSyncOptions{
		ActiveRun: active, AsOfDate: "2026-12-04",
		YFinanceFetcher: yf, StooqFetcher: sq, Log: func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := active.Finish(context.Background(), RunSucceeded, FinishOptions{
		RowsWritten: &summary.RowsWritten, Summary: summaryToMap(summary),
	}); err != nil {
		t.Fatal(err)
	}

	if summary.InstrumentsTotal != 4 || summary.InstrumentsSynced != 2 || summary.InstrumentsSkipped != 1 ||
		summary.InstrumentsFailed != 1 || summary.RowsWritten != 2 {
		t.Fatalf("summary = %+v", summary)
	}
	byID := map[int64]InstrumentSyncOutcome{}
	for _, o := range summary.Outcomes {
		byID[o.InstrumentID] = o
	}
	if byID[badID].Status != "failed" || byID[badID].Error == nil ||
		!strings.Contains(*byID[badID].Error, "YFINANCE") || !strings.Contains(*byID[badID].Error, "STOOQ") {
		t.Errorf("bad outcome = %+v", byID[badID])
	}
	if byID[fallbackID].Status != "synced" || byID[fallbackID].ProviderUsed == nil || *byID[fallbackID].ProviderUsed != "STOOQ" {
		t.Errorf("fallback outcome = %+v", byID[fallbackID])
	}
	if byID[manualID].Status != "skipped_manual" {
		t.Errorf("manual outcome = %+v", byID[manualID])
	}
	if byID[okID].Status != "synced" || byID[okID].ProviderUsed == nil || *byID[okID].ProviderUsed != "YFINANCE" {
		t.Errorf("ok outcome = %+v", byID[okID])
	}
	foundKey := false
	for _, u := range sq.urls {
		if strings.Contains(u, "apikey=api-key-from-settings") {
			foundKey = true
		}
	}
	if !foundKey {
		t.Errorf("stooq urls missing api key: %v", sq.urls)
	}
	var manualMicros int64
	if err := mgr.DB().QueryRowContext(context.Background(), "SELECT price_micros FROM manual_prices WHERE instrument_id = ?", manualID).Scan(&manualMicros); err != nil {
		t.Fatal(err)
	}
	if manualMicros != 42_000_000 {
		t.Errorf("manual micros = %d", manualMicros)
	}
	var pknClose int64
	var pknSource string
	if err := mgr.DB().QueryRowContext(context.Background(), "SELECT close_micros, source FROM market_prices WHERE instrument_id = ?", fallbackID).Scan(&pknClose, &pknSource); err != nil {
		t.Fatal(err)
	}
	if pknClose != 61_250_000 || pknSource != "STOOQ" {
		t.Errorf("pkn = %d %s", pknClose, pknSource)
	}
	status, err := coord.GetLatestStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status.LatestRun == nil || status.LatestRun.Status != RunSucceeded || status.LatestRun.RowsWritten != 2 {
		t.Errorf("status = %+v", status.LatestRun)
	}
}

func TestSyncUCITSETFFallbackPersistsAndNoData(t *testing.T) {
	mgr, _ := newTestManager(t)
	vuaaID := insertInstrument(t, mgr, "XWAR", "VUAA", "Vanguard S&P 500 UCITS ETF", "PLN", withISIN("IE00BFMXXD54"), withAsset("ETF"))
	deadID := insertInstrument(t, mgr, "XNAS", "DEAD", "Delisted Corp", "USD")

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

func TestSyncStooqOnlyModeWhenYFinanceUnset(t *testing.T) {
	t.Setenv("PINGFIN_YFINANCE_CMD", "")
	mgr, _ := newTestManager(t)
	id := insertInstrument(t, mgr, "XWAR", "PKN", "Orlen", "PLN")
	inst := MarketInstrument{ID: id, ExchangeMIC: "XWAR", Ticker: "PKN", Currency: "PLN", PreferredProvider: PreferredAuto}
	if chain := ResolveProviderChain(inst, db.DefaultMarketDataSettings(), false); len(chain) != 0 {
		t.Fatalf("default chain without yfinance = %v, want empty", chain)
	}
	fallbackSettings := db.MarketDataSettings{MarketDataProvider: db.ProviderYfinanceWithStooqFallback}
	chain := ResolveProviderChain(inst, fallbackSettings, false)
	if len(chain) != 1 || chain[0] != SourceStooq {
		t.Fatalf("chain = %v", chain)
	}
	exec(t, mgr, `INSERT INTO app_settings ("key","value",is_secret,updated_at) VALUES (?, ?, 0, '2026-12-01T00:00:00Z')`,
		db.KeyMarketDataProvider, db.ProviderYfinanceWithStooqFallback)
	sq := &fakeStooqFetcher{responses: map[string]any{
		"s=pkn": "Date,Open,High,Low,Close,Volume\n2026-12-03,60.00,61.50,59.80,61.25,750000\n",
	}}
	summary, err := SyncMarketData(context.Background(), mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate: "2026-12-04", StooqFetcher: sq, YfinanceCmd: "", Log: func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary.InstrumentsSynced != 1 || summary.RowsWritten != 1 {
		t.Fatalf("summary = %+v", summary)
	}
}

func TestResolveProviderChainModes(t *testing.T) {
	t.Parallel()
	inst := MarketInstrument{PreferredProvider: PreferredAuto}
	cases := []struct {
		mode  string
		avail bool
		want  string
	}{
		{"yfinance_with_stooq_fallback", true, "YFINANCE,STOOQ"},
		{"yfinance_with_stooq_fallback", false, "STOOQ"},
		{"yfinance", true, "YFINANCE"},
		{"yfinance", false, ""},
		{"stooq_with_yfinance_fallback", true, "STOOQ,YFINANCE"},
		{"stooq_with_yfinance_fallback", false, "STOOQ"},
		{"stooq", true, "STOOQ"},
		{"stooq", false, "STOOQ"},
	}
	for _, c := range cases {
		settings := db.MarketDataSettings{MarketDataProvider: c.mode}
		chain := ResolveProviderChain(inst, settings, c.avail)
		parts := make([]string, 0, len(chain))
		for _, s := range chain {
			parts = append(parts, string(s))
		}
		if strings.Join(parts, ",") != c.want {
			t.Errorf("%s avail=%v -> %v want %q", c.mode, c.avail, parts, c.want)
		}
	}
	manual := MarketInstrument{PreferredProvider: PreferredManual}
	if chain := ResolveProviderChain(manual, db.MarketDataSettings{}, true); len(chain) != 0 {
		t.Errorf("manual chain = %v", chain)
	}
	stooqOverride := MarketInstrument{PreferredProvider: PreferredStooq}
	if chain := ResolveProviderChain(stooqOverride, db.MarketDataSettings{MarketDataProvider: db.ProviderYfinance}, false); len(chain) != 1 || chain[0] != SourceStooq {
		t.Errorf("stooq override chain = %v", chain)
	}
	yfOverride := MarketInstrument{PreferredProvider: PreferredYFinance}
	if chain := ResolveProviderChain(yfOverride, db.MarketDataSettings{MarketDataProvider: db.ProviderStooq}, false); len(chain) != 0 {
		t.Errorf("yfinance override without yfinance = %v", chain)
	}
	if chain := ResolveProviderChain(yfOverride, db.MarketDataSettings{MarketDataProvider: db.ProviderStooq}, true); len(chain) != 1 || chain[0] != SourceYFinance {
		t.Errorf("yfinance override chain = %v", chain)
	}
}

func TestSyncPreferredStooqOverrideWithYfinanceMode(t *testing.T) {
	t.Setenv("PINGFIN_YFINANCE_CMD", "")
	mgr, _ := newTestManager(t)
	overrideID := insertInstrument(t, mgr, "XWAR", "PKN", "Orlen", "PLN", withPref("STOOQ"))
	autoID := insertInstrument(t, mgr, "XNAS", "AAPL", "Apple Inc.", "USD")
	for _, kv := range [][2]string{
		{"market_data_provider", db.ProviderYfinance},
		{"stooq_enabled", "0"},
		{"stooq_base_url", "https://stooq.test/q/d/l/?s={symbol}&i=d"},
		{"reporting_currency", "PLN"},
	} {
		exec(t, mgr, `INSERT INTO app_settings ("key","value",is_secret,updated_at) VALUES (?, ?, 0, '2026-12-01T00:00:00Z')`, kv[0], kv[1])
	}
	sq := &fakeStooqFetcher{responses: map[string]any{
		"s=pkn": "Date,Open,High,Low,Close,Volume\n2026-12-03,60.00,61.50,59.80,61.25,750000\n",
	}}
	summary, err := SyncMarketData(context.Background(), mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate: "2026-12-04", StooqFetcher: sq, YfinanceCmd: "", Log: func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[int64]InstrumentSyncOutcome{}
	for _, o := range summary.Outcomes {
		byID[o.InstrumentID] = o
	}
	if byID[overrideID].Status != "synced" || byID[overrideID].ProviderUsed == nil || *byID[overrideID].ProviderUsed != "STOOQ" {
		t.Errorf("preferred STOOQ outcome = %+v", byID[overrideID])
	}
	if byID[autoID].Status != "failed" || byID[autoID].Error == nil || !strings.Contains(*byID[autoID].Error, "PINGFIN_YFINANCE_CMD") {
		t.Errorf("yfinance-only AUTO outcome = %+v", byID[autoID])
	}
}

func TestCLIPricesStooqOnly(t *testing.T) {
	t.Setenv("PINGFIN_YFINANCE_CMD", "")
	mgr, path := newTestManager(t)
	insertInstrument(t, mgr, "XWAR", "PKN", "Orlen", "PLN", withPref("STOOQ"))
	sq := &fakeStooqFetcher{responses: map[string]any{
		"s=pkn": "Date,Open,High,Low,Close,Volume\n2026-12-03,60.00,61.50,59.80,61.25,750000\n",
	}}
	code, stdout, stderr := runCLI(t, []string{"prices", "--db", path}, CLIOptions{StooqFetcher: sq})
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
