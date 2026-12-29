package etl

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db"
)

func makeNBPPayload(currency string, rates [][3]string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, `{"table":"A","currency":%q,"code":%q,"rates":[`, strings.ToLower(currency), strings.ToUpper(currency))
	for i, r := range rates {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"no":%q,"effectiveDate":%q,"mid":%s}`, r[1], r[0], r[2])
	}
	b.WriteString(`]}`)
	return []byte(b.String())
}

func TestChunkDateRangeBoundaries(t *testing.T) {
	chunks, err := ChunkDateRange("2025-01-10", "2025-01-01", 93)
	if err != nil || len(chunks) != 0 {
		t.Fatalf("inverted = %v %v", chunks, err)
	}
	chunks, _ = ChunkDateRange("2025-01-15", "2025-01-15", 93)
	if len(chunks) != 1 || chunks[0] != [2]string{"2025-01-15", "2025-01-15"} {
		t.Fatalf("single = %v", chunks)
	}
	chunks, _ = ChunkDateRange("2025-01-01", "2025-04-03", 93)
	if len(chunks) != 1 {
		t.Fatalf("exact 93 = %v", chunks)
	}
	chunks, _ = ChunkDateRange("2025-01-01", "2025-04-04", 93)
	if len(chunks) != 2 || chunks[1] != [2]string{"2025-04-04", "2025-04-04"} {
		t.Fatalf("94 days = %v", chunks)
	}
	chunks, _ = ChunkDateRange("2020-01-01", "2025-12-31", 93)
	if len(chunks) != 24 || chunks[0][0] != "2020-01-01" || chunks[len(chunks)-1][1] != "2025-12-31" {
		t.Fatalf("multi-year chunks = %d first=%v last=%v", len(chunks), chunks[0], chunks[len(chunks)-1])
	}
	if _, err := ChunkDateRange("2025-01-01", "2025-01-02", 0); err == nil {
		t.Fatal("max_days=0 must error")
	}
}

func TestScaleFXRatePrecision(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{"4.1234", 4123400}, {"4.123456", 4123456}, {"4.1234565", 4123457},
		{"4.1234564", 4123456}, {"3.9999995", 4000000}, {"1", 1000000}, {"0.025814", 25814},
	}
	for _, c := range cases {
		d, err := decimal.NewFromString(c.in)
		if err != nil {
			t.Fatalf("parse %q: %v", c.in, err)
		}
		got, err := ScaleFXRate(d)
		if err != nil || got != c.want {
			t.Errorf("ScaleFXRate(%s) = %d, %v; want %d", c.in, got, err, c.want)
		}
	}
	for _, bad := range []string{"0", "-1.5", "0.0000001"} {
		d, _ := decimal.NewFromString(bad)
		if _, err := ScaleFXRate(d); err == nil {
			t.Errorf("ScaleFXRate(%s) must error", bad)
		}
	}
}

func TestBuildNBPURL(t *testing.T) {
	u, err := BuildNBPTableAURL("", "usd", "2025-01-02", "2025-01-03")
	if err != nil {
		t.Fatal(err)
	}
	want := "https://api.nbp.pl/api/exchangerates/rates/a/USD/2025-01-02/2025-01-03/?format=json"
	if u != want {
		t.Fatalf("url = %q want %q", u, want)
	}
}

func TestNBPHTTPFetcherViaHTTPTestServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/USD/") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if strings.Contains(r.URL.Path, "2025-01-09") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(makeNBPPayload("USD", [][3]string{{"2025-01-02", "001/A/NBP/2025", "4.1234"}}))
	}))
	defer srv.Close()

	fetcher := NewNBPHTTPFetcher()
	body, err := fetcher.Fetch(context.Background(), srv.URL+"/api/exchangerates/rates/a/USD/2025-01-02/2025-01-03/?format=json")
	if err != nil || body == nil {
		t.Fatalf("200 fetch = %v %v", body, err)
	}
	body, err = fetcher.Fetch(context.Background(), srv.URL+"/api/exchangerates/rates/a/EUR/2025-01-02/2025-01-03/?format=json")
	if err != nil || body != nil {
		t.Fatalf("404 fetch = %v %v, want nil,nil", body, err)
	}
	_, err = fetcher.Fetch(context.Background(), srv.URL+"/api/exchangerates/rates/a/USD/2025-01-09/2025-01-10/?format=json")
	if StatusCodeOf(err) != 500 {
		t.Fatalf("500 fetch err = %v, want status 500", err)
	}
}

func TestFetchNBPChunkTreats404AsEmptyAndValidates(t *testing.T) {
	ctx := context.Background()
	none := FetcherFunc(func(_ context.Context, _ string) ([]byte, error) { return nil, nil })
	recs, err := FetchNBPTableAChunk(ctx, none, "", "EUR", "2025-01-04", "2025-01-05")
	if err != nil || len(recs) != 0 {
		t.Fatalf("404 chunk = %v %v", recs, err)
	}
	notFound := FetcherFunc(func(_ context.Context, u string) ([]byte, error) {
		return nil, &FetchError{Source: "NBP", URL: u, StatusCode: 404, Err: fmt.Errorf("not found")}
	})
	recs, err = FetchNBPTableAChunk(ctx, notFound, "", "EUR", "2025-01-04", "2025-01-05")
	if err != nil || len(recs) != 0 {
		t.Fatalf("FetchError 404 chunk = %v %v", recs, err)
	}
	badJSON := FetcherFunc(func(_ context.Context, _ string) ([]byte, error) { return []byte("{not-json"), nil })
	if _, err := FetchNBPTableAChunk(ctx, badJSON, "", "EUR", "2025-01-02", "2025-01-03"); err == nil {
		t.Fatal("invalid JSON must error")
	}
	mismatch := FetcherFunc(func(_ context.Context, _ string) ([]byte, error) {
		return makeNBPPayload("USD", [][3]string{{"2025-01-02", "001/A/NBP/2025", "4.1"}}), nil
	})
	if _, err := FetchNBPTableAChunk(ctx, mismatch, "", "EUR", "2025-01-02", "2025-01-03"); err == nil ||
		!strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("mismatch err = %v", err)
	}
	if _, err := FetchNBPTableAChunk(ctx, none, "", "EUR", "2025-01-01", "2025-04-04"); err == nil {
		t.Fatal(">93 day chunk must error")
	}
}

func TestNBPIncrementalBackfillAndIdempotentUpsert(t *testing.T) {
	mgr, _ := newTestManager(t)
	q := mgr.Queries()
	ctx := context.Background()
	var requested []string
	fetcher := FetcherFunc(func(_ context.Context, u string) ([]byte, error) {
		requested = append(requested, u)
		switch {
		case strings.Contains(u, "2025-01-01/2025-01-10"):
			return makeNBPPayload("USD", [][3]string{
				{"2025-01-02", "001/A/NBP/2025", "4.1234"},
				{"2025-01-03", "002/A/NBP/2025", "4.1355"},
				{"2025-01-10", "006/A/NBP/2025", "4.1501"},
			}), nil
		case strings.Contains(u, "2025-01-11/2025-01-12"):
			return nil, nil
		case strings.Contains(u, "2025-01-11/2025-01-15"):
			return makeNBPPayload("USD", [][3]string{
				{"2025-01-13", "007/A/NBP/2025", "4.1620"},
				{"2025-01-15", "009/A/NBP/2025", "4.1700"},
			}), nil
		default:
			return nil, fmt.Errorf("unexpected URL %s", u)
		}
	})

	start, err := ResolveDefaultStartDate(ctx, q)
	if err != nil || start != DefaultNBPStartDate {
		t.Fatalf("default start = %q %v", start, err)
	}
	s1, err := SyncNBPFXRates(ctx, q, []string{"usd", "PLN"}, NBPSyncOptions{
		StartDate: "2025-01-01", EndDate: "2025-01-10", Fetcher: fetcher})
	if err != nil {
		t.Fatal(err)
	}
	if s1.Status != "succeeded" || s1.RowsWritten != 3 || s1.PerCurrency["USD"] != 3 || len(requested) != 1 {
		t.Fatalf("s1 = %+v urls=%v", s1, requested)
	}
	sWeekend, err := SyncNBPFXRates(ctx, q, []string{"USD"}, NBPSyncOptions{
		EndDate: "2025-01-12", Fetcher: fetcher})
	if err != nil || sWeekend.RowsWritten != 0 || sWeekend.Status != "succeeded" {
		t.Fatalf("weekend = %+v %v", sWeekend, err)
	}
	if !strings.Contains(requested[len(requested)-1], "2025-01-11/2025-01-12") {
		t.Fatalf("weekend url = %v", requested)
	}
	s2, err := SyncNBPFXRates(ctx, q, []string{"USD"}, NBPSyncOptions{
		EndDate: "2025-01-15", Fetcher: fetcher})
	if err != nil || s2.RowsWritten != 2 {
		t.Fatalf("s2 = %+v %v", s2, err)
	}
	if !strings.Contains(requested[len(requested)-1], "2025-01-11/2025-01-15") {
		t.Fatalf("incremental url = %v", requested)
	}
	before := len(requested)
	s3, err := SyncNBPFXRates(ctx, q, []string{"USD"}, NBPSyncOptions{
		EndDate: "2025-01-15", Fetcher: fetcher})
	if err != nil || s3.RowsWritten != 0 || len(requested) != before {
		t.Fatalf("rerun = %+v calls %d->%d", s3, before, len(requested))
	}
	updated, err := UpsertFXRates(ctx, q, []RateRecord{{
		RateDate: "2025-01-15", Currency: "USD", RateE6: 4175000,
		TableNo: "009/A/NBP/2025-CORR", Source: "NBP",
	}}, "")
	if err != nil || updated != 1 {
		t.Fatalf("upsert updated = %d %v", updated, err)
	}
	var got [][4]any
	r2, err := mgr.DB().QueryContext(ctx, "SELECT rate_date, currency, rate_e6, table_no FROM fx_rates ORDER BY rate_date ASC")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r2.Close() }()
	for r2.Next() {
		var d, c, tn string
		var e6 int64
		if err := r2.Scan(&d, &c, &e6, &tn); err != nil {
			t.Fatal(err)
		}
		got = append(got, [4]any{d, c, e6, tn})
	}
	want := [][4]any{
		{"2025-01-02", "USD", int64(4123400), "001/A/NBP/2025"},
		{"2025-01-03", "USD", int64(4135500), "002/A/NBP/2025"},
		{"2025-01-10", "USD", int64(4150100), "006/A/NBP/2025"},
		{"2025-01-13", "USD", int64(4162000), "007/A/NBP/2025"},
		{"2025-01-15", "USD", int64(4175000), "009/A/NBP/2025-CORR"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("rows = %v want %v", got, want)
	}
}

func TestNBPDefaultStartAndCurrencyDiscovery(t *testing.T) {
	mgr, _ := newTestManager(t)
	q := mgr.Queries()
	ctx := context.Background()
	exec(t, mgr, "INSERT INTO accounts (name, broker, account_type, currency) VALUES ('IKE','BOSSA','BROKERAGE','PLN')")
	exec(t, mgr, "INSERT INTO instruments (exchange_mic, ticker, name, asset_class, currency) VALUES ('XETR','VWCE','Vanguard','ETF','EUR'),('XTSE','SHOP','Shopify','EQUITY','CAD')")
	exec(t, mgr, "INSERT INTO transactions (account_id, tx_type, trade_date, currency) VALUES (1,'DEPOSIT','2023-05-12','PLN'),(1,'BUY','2024-02-01','JPY')")

	start, err := ResolveDefaultStartDate(ctx, q)
	if err != nil || start != "2023-05-12" {
		t.Fatalf("start = %q %v", start, err)
	}
	currencies, err := DiscoverNBPCurrencies(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	want := "USD,EUR,GBP,CHF,CAD,JPY"
	if strings.Join(currencies, ",") != want {
		t.Fatalf("currencies = %v want %s", currencies, want)
	}
}

func TestNBPMultiCurrencyFailureIsolation(t *testing.T) {
	mgr, _ := newTestManager(t)
	q := mgr.Queries()
	ctx := context.Background()
	fetcher := FetcherFunc(func(_ context.Context, u string) ([]byte, error) {
		switch {
		case strings.Contains(u, "/USD/"):
			return makeNBPPayload("USD", [][3]string{{"2025-02-03", "022/A/NBP/2025", "4.0512"}}), nil
		case strings.Contains(u, "/EUR/"):
			return nil, &FetchError{Source: "NBP", URL: u, StatusCode: 503, Err: fmt.Errorf("NBP HTTP error 503 for %s: Service Unavailable", u)}
		case strings.Contains(u, "/GBP/"):
			return makeNBPPayload("GBP", [][3]string{{"2025-02-03", "022/A/NBP/2025", "5.0123"}}), nil
		default:
			return nil, nil
		}
	})
	summary, err := SyncNBPFXRates(ctx, q, []string{"USD", "EUR", "GBP"}, NBPSyncOptions{
		StartDate: "2025-02-01", EndDate: "2025-02-05", Fetcher: fetcher,
		Now: time.Date(2025, 2, 5, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	if summary.Status != "partial" || summary.RowsWritten != 2 ||
		summary.PerCurrency["USD"] != 1 || summary.PerCurrency["EUR"] != 0 || summary.PerCurrency["GBP"] != 1 {
		t.Fatalf("summary = %+v", summary)
	}
	if !strings.Contains(summary.Errors["EUR"], "503") {
		t.Fatalf("EUR error = %v", summary.Errors)
	}
}

func TestNBPCurrencyDiscoveryIncludesConfiguredBenchmarks(t *testing.T) {
	mgr, _ := newTestManager(t)
	q := mgr.Queries()
	ctx := context.Background()

	defaultCurrencies, err := DiscoverNBPCurrencies(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(defaultCurrencies, ",") != "USD,EUR,GBP,CHF" {
		t.Fatalf("default currencies = %v want [USD EUR GBP CHF]", defaultCurrencies)
	}

	if _, err := db.SaveMarketDataSettings(ctx, q, db.MarketDataSettingsUpdate{
		MarketDataProvider: db.ProviderYfinance,
		ReportingCurrency:  db.CurrencyPLN,
		EnabledBenchmarks:  []db.BenchmarkConfig{{Key: "wig20", Symbol: "ETFBW20TR.WA", Label: "WIG20 (Warsaw)", Currency: "PLN"}, {Key: "nikkei225", Symbol: "^N225", Label: "Nikkei 225 (Japan)", Currency: "JPY"}},
	}); err != nil {
		t.Fatal(err)
	}

	withNikkei, err := DiscoverNBPCurrencies(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(withNikkei, ",") != "USD,EUR,GBP,CHF,JPY" {
		t.Fatalf("currencies with nikkei225 = %v want [USD EUR GBP CHF JPY]", withNikkei)
	}

	if _, err := db.SaveMarketDataSettings(ctx, q, db.MarketDataSettingsUpdate{
		MarketDataProvider: db.ProviderYfinance,
		ReportingCurrency:  db.CurrencyPLN,
		EnabledBenchmarks:  []db.BenchmarkConfig{{Key: "wig20", Symbol: "ETFBW20TR.WA", Label: "WIG20 (Warsaw)", Currency: "PLN"}},
	}); err != nil {
		t.Fatal(err)
	}

	withoutNikkei, err := DiscoverNBPCurrencies(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(withoutNikkei, ",") != "USD,EUR,GBP,CHF" {
		t.Fatalf("currencies without nikkei225 = %v want [USD EUR GBP CHF]", withoutNikkei)
	}
}
