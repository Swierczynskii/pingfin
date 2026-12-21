package etl

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pingfin/internal/db"
)

func insertAccount(t *testing.T, mgr *db.DBManager, name string) int64 {
	t.Helper()
	res, err := mgr.DB().ExecContext(context.Background(),
		`INSERT INTO accounts (name, broker, account_type, currency) VALUES (?, 'BROKER', 'BROKERAGE', 'PLN')`, name)
	if err != nil {
		t.Fatalf("insert account %s: %v", name, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func insertTransaction(t *testing.T, mgr *db.DBManager, accountID, instrumentID int64, txType string, quantityE8 int64, tradeDate string) {
	t.Helper()
	_, err := mgr.DB().ExecContext(context.Background(),
		`INSERT INTO transactions (account_id, instrument_id, tx_type, trade_date, quantity_e8, currency) VALUES (?, ?, ?, ?, ?, 'PLN')`,
		accountID, instrumentID, txType, tradeDate, quantityE8)
	if err != nil {
		t.Fatalf("insert transaction: %v", err)
	}
}

func upsertSetting(t *testing.T, mgr *db.DBManager, key, value string) {
	t.Helper()
	_, err := mgr.DB().ExecContext(context.Background(),
		`INSERT INTO app_settings ("key", value, is_secret, updated_at) VALUES (?, ?, 0, '2026-01-01T00:00:00Z')
		 ON CONFLICT("key") DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, key, value)
	if err != nil {
		t.Fatalf("upsert setting %s: %v", key, err)
	}
}

func TestParseStooqLiveQuoteCSV(t *testing.T) {
	t.Parallel()
	quote, err := ParseStooqLiveQuoteCSV(
		"Symbol,Date,Time,Open,High,Low,Close,Volume,PrevClose\nAAPL.US,2026-12-18,15:30:00,180.00,181.00,179.00,180.50,1000000,179.25\n",
		"usd",
		"XNYS",
	)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if quote == nil {
		t.Fatal("expected quote")
	}
	if quote.PriceMicros != 180_500_000 || quote.PrevCloseMicros == nil || *quote.PrevCloseMicros != 179_250_000 {
		t.Fatalf("quote = %+v", quote)
	}
	if quote.Currency != "USD" || quote.QuotedAt != "2026-12-18T20:30:00Z" {
		t.Fatalf("quote metadata = %+v", quote)
	}

	noPrev, err := ParseStooqLiveQuoteCSV("Symbol,Date,Time,Open,High,Low,Close,Volume\nPKN.WA,2026-12-18,10:15:00,60,61,59,60.75,100\n", "PLN", "XWAR")
	if err != nil || noPrev == nil || noPrev.PrevCloseMicros != nil || noPrev.PriceMicros != 60_750_000 {
		t.Fatalf("noPrev = %+v err=%v", noPrev, err)
	}
	if noPrev.QuotedAt != "2026-12-18T09:15:00Z" {
		t.Fatalf("quotedAt = %q", noPrev.QuotedAt)
	}

	for _, empty := range []string{"", "No data", "Brak danych\n", "Symbol,Date,Time,Open,High,Low,Close,Volume\nAAPL.US,2026-12-18,15:30:00,180,181,179,N/D,0\n"} {
		got, err := ParseStooqLiveQuoteCSV(empty, "USD", "XNYS")
		if err != nil {
			t.Fatalf("empty %q err = %v", empty, err)
		}
		if got != nil {
			t.Fatalf("empty %q gave %+v", empty, got)
		}
	}

	if _, err := ParseStooqLiveQuoteCSV("Exceeded the daily hits limit", "USD", "XNYS"); err == nil || !strings.Contains(err.Error(), "rate limit") {
		t.Fatalf("rate limit err = %v", err)
	}
	if _, err := ParseStooqLiveQuoteCSV("Foo,Bar\n1,2\n", "USD", "XNYS"); err == nil || !strings.Contains(err.Error(), "Unexpected Stooq quote CSV header") {
		t.Fatalf("header err = %v", err)
	}
	if _, err := ParseStooqLiveQuoteCSV("Symbol,Date,Time,Open,High,Low,Close,Volume\nPKN.WA,2026-12-18,25:99:00,60,61,59,60.75,100\n", "PLN", "XWAR"); err == nil || !strings.Contains(err.Error(), "invalid Stooq quote time") {
		t.Fatalf("time err = %v", err)
	}
}

func TestParseStooqLiveQuoteCSVTimezones(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		mic     string
		date    string
		clock   string
		wantUTC string
	}{
		{"warsaw winter", "XWAR", "2026-01-15", "12:00:00", "2026-01-15T11:00:00Z"},
		{"warsaw summer", "XWAR", "2026-07-15", "12:00:00", "2026-07-15T10:00:00Z"},
		{"new york winter", "XNYS", "2026-01-15", "10:00:00", "2026-01-15T15:00:00Z"},
		{"nasdaq summer", "XNAS", "2026-07-15", "10:00:00", "2026-07-15T14:00:00Z"},
		{"unknown mic utc", "XXXX", "2026-07-15", "12:00:00", "2026-07-15T12:00:00Z"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			csv := "Symbol,Date,Time,Open,High,Low,Close,Volume\nTEST, " + tc.date + ", " + tc.clock + " ,10,11,9,10.50,100\n"
			quote, err := ParseStooqLiveQuoteCSV(csv, "USD", tc.mic)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if quote == nil || quote.QuotedAt != tc.wantUTC {
				t.Fatalf("quote = %+v, want quoted_at %s", quote, tc.wantUTC)
			}
		})
	}
}

func TestParseRawYFinanceQuote(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 18, 15, 30, 5, 0, time.UTC)
	quote, err := ParseRawYFinanceQuote(RawYFinanceQuote{
		Symbol:        "VWRL.L",
		Price:         1234.5,
		PreviousClose: 1200,
		Currency:      "GBp",
		QuotedAt:      "2026-12-18T15:30:00+00:00",
	}, "EUR", now)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if quote == nil || quote.Currency != "GBP" || quote.PriceMicros != 12_345_000 {
		t.Fatalf("quote = %+v", quote)
	}
	if quote.PrevCloseMicros == nil || *quote.PrevCloseMicros != 12_000_000 {
		t.Fatalf("prev = %+v", quote.PrevCloseMicros)
	}
	if quote.QuotedAt != "2026-12-18T15:30:00Z" || quote.FetchedAt != "2026-12-18T15:30:05Z" {
		t.Fatalf("timestamps = %q / %q", quote.QuotedAt, quote.FetchedAt)
	}

	fallback, err := ParseRawYFinanceQuote(RawYFinanceQuote{Price: "42.25"}, "USD", now)
	if err != nil || fallback == nil {
		t.Fatalf("fallback = %+v err=%v", fallback, err)
	}
	if fallback.Currency != "USD" || fallback.PriceMicros != 42_250_000 || fallback.QuotedAt != "2026-12-18T15:30:05Z" {
		t.Fatalf("fallback = %+v", fallback)
	}
	missing, err := ParseRawYFinanceQuote(RawYFinanceQuote{Symbol: "X"}, "USD", now)
	if err != nil || missing != nil {
		t.Fatalf("missing price = %+v err=%v", missing, err)
	}
	malformed, err := ParseRawYFinanceQuote(RawYFinanceQuote{Price: 42.25, QuotedAt: "not-a-timestamp"}, "USD", now)
	if err == nil || malformed != nil || !strings.Contains(err.Error(), "invalid quoted_at") {
		t.Fatalf("malformed quoted_at = %+v err=%v", malformed, err)
	}
}

func TestYFinanceSubprocessFetchQuote(t *testing.T) {
	t.Parallel()
	script := filepath.Join(t.TempDir(), "quote.sh")
	content := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--mode\" ] && [ \"$2\" = \"quote\" ] && [ \"$3\" = \"AAPL\" ]; then\n" +
		"  echo '{\"symbol\":\"AAPL\",\"price\":231.5,\"previous_close\":230.0,\"currency\":\"USD\",\"quoted_at\":\"2026-12-18T15:30:00Z\"}'\n" +
		"else\n" +
		"  echo bad >&2; exit 2\n" +
		"fi\n"
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	fetcher := &SubprocessYFinanceFetcher{Command: script, Timeout: 5 * time.Second}
	raw, err := fetcher.FetchQuote(context.Background(), "AAPL")
	if err != nil {
		t.Fatalf("FetchQuote: %v", err)
	}
	quote, err := ParseRawYFinanceQuote(raw, "EUR", time.Date(2026, 12, 18, 15, 31, 0, 0, time.UTC))
	if err != nil || quote == nil {
		t.Fatalf("quote=%+v err=%v", quote, err)
	}
	if quote.Currency != "USD" || quote.PriceMicros != 231_500_000 || quote.PrevCloseMicros == nil || *quote.PrevCloseMicros != 230_000_000 {
		t.Fatalf("quote = %+v", quote)
	}
	if _, err := fetcher.FetchQuote(context.Background(), "FAIL"); err == nil {
		t.Fatal("expected error for failed symbol")
	}
}

func TestSyncLiveQuotesOpenPositionsOnlyAndSingleBatch(t *testing.T) {
	mgr, _ := newTestManager(t)
	accountID := insertAccount(t, mgr, "Main Brokerage")
	openID := insertInstrument(t, mgr, "XWAR", "PKN", "Orlen", "PLN", withPref("STOOQ"))
	closedID := insertInstrument(t, mgr, "XWAR", "CDR", "CD Projekt", "PLN", withPref("STOOQ"))
	otherOpenID := insertInstrument(t, mgr, "XWAR", "PZU", "PZU", "PLN", withPref("STOOQ"))
	insertTransaction(t, mgr, accountID, openID, "BUY", 1_000_000_000, "2026-01-02")
	insertTransaction(t, mgr, accountID, closedID, "BUY", 500_000_000, "2026-01-02")
	insertTransaction(t, mgr, accountID, closedID, "SELL", 500_000_000, "2026-01-03")
	insertTransaction(t, mgr, accountID, otherOpenID, "BUY", 200_000_000, "2026-01-02")

	archivedAccountID := insertAccount(t, mgr, "Archived")
	archivedInstrumentID := insertInstrument(t, mgr, "XWAR", "OLD", "Old Co", "PLN", withPref("STOOQ"))
	insertTransaction(t, mgr, archivedAccountID, archivedInstrumentID, "BUY", 100_000_000, "2026-01-02")
	if _, err := mgr.DB().ExecContext(context.Background(), "UPDATE accounts SET is_archived = 1 WHERE id = ?", archivedAccountID); err != nil {
		t.Fatal(err)
	}

	sq := &fakeStooqFetcher{responses: map[string]any{
		"s=pkn": "Symbol,Date,Time,Open,High,Low,Close,Volume\nPKN.WA,2026-01-15,12:00:00,60,61,59,60.50,1000\n",
		"s=pzu": "Symbol,Date,Time,Open,High,Low,Close,Volume\nPZU.WA,2026-01-15,12:00:00,40,41,39,40.25,2000\n",
	}}
	now := time.Date(2026, 1, 15, 11, 30, 0, 0, time.UTC)
	summary, err := SyncLiveQuotes(context.Background(), mgr, LiveQuotesSyncOptions{
		StooqFetcher:    sq,
		Now:             func() time.Time { return now },
		MarketHoursOnly: true,
		Max429Retries:   -1,
		Log:             func(string, ...any) {},
	})
	if err != nil {
		t.Fatalf("SyncLiveQuotes: %v", err)
	}
	if summary.InstrumentsTotal != 2 || summary.RowsWritten != 2 || summary.InstrumentsFetched != 2 || summary.QuotesStooq != 2 {
		t.Fatalf("summary = %+v", summary)
	}
	if len(sq.urls) != 2 {
		t.Fatalf("stooq urls = %v", sq.urls)
	}
	for _, u := range sq.urls {
		if strings.Contains(u, "cdr") || strings.Contains(u, "old") {
			t.Fatalf("closed/archived instrument fetched: %v", sq.urls)
		}
	}
	rows, err := mgr.ReadQueries().ListLiveQuotes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("live_quotes = %+v", rows)
	}
	byID := map[int64]int64{}
	for _, row := range rows {
		byID[row.InstrumentID] = row.PriceMicros
	}
	if byID[openID] != 60_500_000 || byID[otherOpenID] != 40_250_000 {
		t.Fatalf("prices = %+v", byID)
	}
	if _, ok := byID[closedID]; ok {
		t.Fatal("closed instrument should not have live quote")
	}
}

func TestSyncLiveQuotesMarketHoursGuardAndFlagOverride(t *testing.T) {
	mgr, _ := newTestManager(t)
	accountID := insertAccount(t, mgr, "Main")
	instrumentID := insertInstrument(t, mgr, "XNYS", "AAPL", "Apple", "USD", withPref("STOOQ"))
	insertTransaction(t, mgr, accountID, instrumentID, "BUY", 100_000_000, "2026-01-02")
	manualID := insertInstrument(t, mgr, "XNYS", "MANUAL", "Manual Only", "USD", withPref("MANUAL"))
	insertTransaction(t, mgr, accountID, manualID, "BUY", 100_000_000, "2026-01-02")
	upsertSetting(t, mgr, db.KeyMarketHoursOnly, "1")
	sq := &fakeStooqFetcher{responses: map[string]any{
		"s=aapl.us": "Symbol,Date,Time,Open,High,Low,Close,Volume\nAAPL.US,2026-01-17,12:00:00,180,181,179,180.50,100\n",
	}}
	saturday := time.Date(2026, 1, 17, 15, 0, 0, 0, time.UTC)
	summary, err := SyncLiveQuotes(context.Background(), mgr, LiveQuotesSyncOptions{
		StooqFetcher:    sq,
		Now:             func() time.Time { return saturday },
		MarketHoursOnly: true,
		Log:             func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !summary.MarketClosed || summary.SkippedMarketClosed != 1 || summary.SkippedManual != 1 || summary.RowsWritten != 0 || len(sq.urls) != 0 {
		t.Fatalf("closed summary = %+v urls=%v", summary, sq.urls)
	}
	summary, err = SyncLiveQuotes(context.Background(), mgr, LiveQuotesSyncOptions{
		StooqFetcher:    sq,
		Now:             func() time.Time { return saturday },
		MarketHoursOnly: false,
		Max429Retries:   -1,
		Log:             func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary.MarketClosed || summary.SkippedManual != 1 || summary.RowsWritten != 1 || len(sq.urls) != 1 {
		t.Fatalf("override summary = %+v urls=%v", summary, sq.urls)
	}
}

func TestSyncLiveQuotesSkipsInstrumentWithoutConfiguredProvider(t *testing.T) {
	t.Setenv("PINGFIN_YFINANCE_CMD", "")
	mgr, _ := newTestManager(t)
	accountID := insertAccount(t, mgr, "Main")
	instrumentID := insertInstrument(t, mgr, "XNAS", "AAPL", "Apple", "USD", withPref("YFINANCE"))
	insertTransaction(t, mgr, accountID, instrumentID, "BUY", 100_000_000, "2026-01-02")
	now := time.Date(2026, 1, 15, 15, 30, 0, 0, time.UTC)
	summary, err := SyncLiveQuotes(context.Background(), mgr, LiveQuotesSyncOptions{
		Now:             func() time.Time { return now },
		MarketHoursOnly: true,
		Log:             func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary.RowsWritten != 0 || len(summary.Errors) != 1 || !strings.Contains(summary.Errors["AAPL"], "no enabled market data provider") {
		t.Fatalf("summary = %+v", summary)
	}
}

func TestSyncLiveQuotes429RetryAndBoundedFailure(t *testing.T) {
	mgr, _ := newTestManager(t)
	accountID := insertAccount(t, mgr, "Main")
	instrumentID := insertInstrument(t, mgr, "XWAR", "PKN", "Orlen", "PLN", withPref("STOOQ"))
	insertTransaction(t, mgr, accountID, instrumentID, "BUY", 100_000_000, "2026-01-02")

	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) <= 2 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte("Symbol,Date,Time,Open,High,Low,Close,Volume\nPKN.WA,2026-01-15,12:00:00,60,61,59,60.50,100\n"))
	}))
	defer srv.Close()

	var sleeps []time.Duration
	now := time.Date(2026, 1, 15, 11, 30, 0, 0, time.UTC)
	summary, err := SyncLiveQuotes(context.Background(), mgr, LiveQuotesSyncOptions{
		StooqFetcher:    &HTTPTextFetcher{Client: srv.Client(), Timeout: 5 * time.Second},
		StooqQuoteURL:   srv.URL + "/q/l/?s={symbol}&f=sd2t2ohlcv&h&e=csv",
		Now:             func() time.Time { return now },
		MarketHoursOnly: true,
		Backoff429:      time.Millisecond,
		Sleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		},
		Log: func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 3 || summary.RowsWritten != 1 || len(sleeps) != 2 {
		t.Fatalf("hits=%d summary=%+v sleeps=%v", hits.Load(), summary, sleeps)
	}

	hits.Store(0)
	alwaysFail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer alwaysFail.Close()
	upsertSetting(t, mgr, db.KeyLiveQuotesEnabled, "0")
	summary, err = SyncLiveQuotes(context.Background(), mgr, LiveQuotesSyncOptions{
		StooqFetcher:    &HTTPTextFetcher{Client: alwaysFail.Client(), Timeout: 5 * time.Second},
		StooqQuoteURL:   alwaysFail.URL + "/q/l/?s={symbol}",
		Now:             func() time.Time { return now },
		MarketHoursOnly: true,
		Max429Retries:   1,
		Backoff429:      time.Millisecond,
		Sleep:           func(context.Context, time.Duration) error { return nil },
		Log:             func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 2 || summary.RowsWritten != 0 || !strings.Contains(summary.Errors["PKN"], "429") {
		t.Fatalf("bounded hits=%d summary=%+v", hits.Load(), summary)
	}
}

func TestSyncLiveQuotesYFinance429Retry(t *testing.T) {
	mgr, _ := newTestManager(t)
	accountID := insertAccount(t, mgr, "Main")
	instrumentID := insertInstrument(t, mgr, "XNAS", "AAPL", "Apple", "USD", withPref("YFINANCE"))
	insertTransaction(t, mgr, accountID, instrumentID, "BUY", 100_000_000, "2026-01-02")
	var hits atomic.Int64
	fetcher := YFinanceQuoteFetcherFunc(func(_ context.Context, symbol string) (RawYFinanceQuote, error) {
		if symbol != "AAPL" {
			return RawYFinanceQuote{}, nil
		}
		if hits.Add(1) <= 1 {
			return RawYFinanceQuote{}, &YFinanceFetchError{Msg: "yfinance request failed: 429", StatusCode: 429}
		}
		return RawYFinanceQuote{Price: 231.5, PreviousClose: 230.0, Currency: "USD", QuotedAt: "2026-01-15T15:30:00Z"}, nil
	})
	now := time.Date(2026, 1, 15, 15, 30, 0, 0, time.UTC)
	summary, err := SyncLiveQuotes(context.Background(), mgr, LiveQuotesSyncOptions{
		YFinanceQuoteFetcher: fetcher,
		Now:                  func() time.Time { return now },
		MarketHoursOnly:      true,
		Max429Retries:        2,
		Backoff429:           time.Millisecond,
		Sleep:                func(context.Context, time.Duration) error { return nil },
		Log:                  func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 2 || summary.RowsWritten != 1 || summary.QuotesYFinance != 1 {
		t.Fatalf("hits=%d summary=%+v", hits.Load(), summary)
	}
	rows, err := mgr.ReadQueries().ListLiveQuotes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].PriceMicros != 231_500_000 || !rows[0].PrevCloseMicros.Valid || rows[0].PrevCloseMicros.Int64 != 230_000_000 {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestCLIQuotesAndMarketHoursFlag(t *testing.T) {
	t.Setenv("PINGFIN_YFINANCE_CMD", "")
	mgr, path := newTestManager(t)
	accountID := insertAccount(t, mgr, "Main")
	openID := insertInstrument(t, mgr, "XWAR", "PKN", "Orlen", "PLN", withPref("STOOQ"))
	closedID := insertInstrument(t, mgr, "XWAR", "CDR", "CD Projekt", "PLN", withPref("STOOQ"))
	insertTransaction(t, mgr, accountID, openID, "BUY", 100_000_000, "2026-01-02")
	insertTransaction(t, mgr, accountID, closedID, "BUY", 100_000_000, "2026-01-02")
	insertTransaction(t, mgr, accountID, closedID, "SELL", 100_000_000, "2026-01-03")
	sq := &fakeStooqFetcher{responses: map[string]any{
		"s=pkn": "Symbol,Date,Time,Open,High,Low,Close,Volume\nPKN.WA,2026-01-15,12:00:00,60,61,59,60.50,100\n",
	}}
	now := time.Date(2026, 1, 15, 11, 30, 0, 0, time.UTC)
	code, stdout, stderr := runCLI(t, []string{"quotes", "--db", path}, CLIOptions{
		StooqFetcher: sq,
		Now:          func() time.Time { return now },
		Sleep:        func(context.Context, time.Duration) error { return nil },
	})
	if code != 0 {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "status=succeeded") || !strings.Contains(stdout, "rows_written=1") || !strings.Contains(stdout, "market_closed=false") {
		t.Fatalf("stdout = %q", stdout)
	}
	if len(sq.urls) != 1 || strings.Contains(sq.urls[0], "cdr") {
		t.Fatalf("urls = %v", sq.urls)
	}
	var price int64
	if err := mgr.DB().QueryRowContext(context.Background(), "SELECT price_micros FROM live_quotes WHERE instrument_id = ?", openID).Scan(&price); err != nil {
		t.Fatalf("live quote missing: %v", err)
	}
	if price != 60_500_000 {
		t.Fatalf("price = %d", price)
	}
	rows, err := mgr.ReadQueries().ListLiveQuotes(context.Background())
	if err != nil || len(rows) != 1 {
		t.Fatalf("live quotes = %+v err=%v", rows, err)
	}
	status, err := GetLatestStatusForPath(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if status.LatestRun == nil || status.LatestRun.JobType != JobStooq || status.LatestRun.Status != RunSucceeded || status.LatestRun.RowsWritten != 1 {
		t.Fatalf("latest run = %+v", status.LatestRun)
	}
	summary := ParseSummary(*status.LatestRun)
	if summary["rows_written"] != float64(1) || summary["market_closed"] != false {
		t.Fatalf("summary = %v", summary)
	}

	sq.urls = nil
	saturday := time.Date(2026, 1, 17, 11, 30, 0, 0, time.UTC)
	code, stdout, stderr = runCLI(t, []string{"quotes", "--db", path}, CLIOptions{
		StooqFetcher: sq,
		Now:          func() time.Time { return saturday },
	})
	if code != 0 || !strings.Contains(stdout, "market_closed=true") || len(sq.urls) != 0 {
		t.Fatalf("weekend exit=%d stdout=%q stderr=%q urls=%v", code, stdout, stderr, sq.urls)
	}
	code, stdout, stderr = runCLI(t, []string{"quotes", "--db", path, "--market-hours-only=false"}, CLIOptions{
		StooqFetcher: sq,
		Now:          func() time.Time { return saturday },
		Sleep:        func(context.Context, time.Duration) error { return nil },
	})
	if code != 0 || !strings.Contains(stdout, "rows_written=1") || len(sq.urls) != 1 {
		t.Fatalf("override exit=%d stdout=%q stderr=%q urls=%v", code, stdout, stderr, sq.urls)
	}
}

func TestLiveQuotesLoopRunsWhenEnabledAndUsesInterval(t *testing.T) {
	mgr, _ := newTestManager(t)
	accountID := insertAccount(t, mgr, "Main")
	instrumentID := insertInstrument(t, mgr, "XWAR", "PKN", "Orlen", "PLN", withPref("STOOQ"))
	insertTransaction(t, mgr, accountID, instrumentID, "BUY", 100_000_000, "2026-01-02")
	if _, err := db.SaveMarketDataSettings(context.Background(), mgr.Queries(), db.MarketDataSettingsUpdate{
		MarketDataProvider:        db.ProviderStooq,
		StooqBaseURL:              db.DefaultStooqBaseURL,
		ReportingCurrency:         db.CurrencyPLN,
		UILanguage:                db.UILanguageEN,
		LiveQuotesEnabled:         true,
		LiveQuotesIntervalMinutes: 15,
		MarketHoursOnly:           false,
	}); err != nil {
		t.Fatalf("SaveMarketDataSettings: %v", err)
	}
	sq := &fakeStooqFetcher{responses: map[string]any{
		"s=pkn": "Symbol,Date,Time,Open,High,Low,Close,Volume\nPKN.WA,2026-01-15,12:00:00,60,61,59,60.50,100\n",
	}}
	writeGenBefore := mgr.WriteGeneration()
	waitCh := make(chan time.Duration, 1)
	loop := StartLiveQuotesLoop(context.Background(), LiveQuotesLoopOptions{
		Manager: mgr,
		Now:     func() time.Time { return time.Date(2026, 1, 17, 12, 0, 0, 0, time.UTC) },
		Sleep: func(_ context.Context, d time.Duration) error {
			select {
			case waitCh <- d:
			default:
			}
			return context.Canceled
		},
		SyncOptions: LiveQuotesSyncOptions{
			StooqFetcher: sq,
			Log:          func(string, ...any) {},
		},
		Log: func(string, ...any) {},
	})
	select {
	case <-loop.Done():
	case <-time.After(2 * time.Second):
		loop.Stop()
		t.Fatal("loop did not stop after wait returned error")
	}
	got := <-waitCh
	if got != 15*time.Minute {
		t.Fatalf("wait interval = %v, want 15m", got)
	}
	rows, err := mgr.ReadQueries().ListLiveQuotes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].PriceMicros != 60_500_000 {
		t.Fatalf("live quotes = %+v", rows)
	}
	if mgr.WriteGeneration() == writeGenBefore {
		t.Fatal("background loop should call NotifyWrite after batch commit")
	}
	loop.Stop()
}

func TestStartQuoteRunReconcilesStaleQuoteRuns(t *testing.T) {
	mgr, path := newTestManager(t)
	exec(t, mgr, `INSERT INTO etl_runs (job_type, status, trigger_source, current_source, pid)
		VALUES ('STOOQ', 'running', 'CLI', 'QUOTES', 999999)`)
	var staleID int64
	if err := mgr.DB().QueryRowContext(context.Background(), "SELECT MAX(id) FROM etl_runs").Scan(&staleID); err != nil {
		t.Fatal(err)
	}
	exec(t, mgr, `INSERT INTO etl_runs (job_type, status, trigger_source, current_source, pid)
		VALUES ('NBP', 'running', 'SCHEDULED', 'NBP', 888888)`)
	var nbpID int64
	if err := mgr.DB().QueryRowContext(context.Background(), "SELECT MAX(id) FROM etl_runs").Scan(&nbpID); err != nil {
		t.Fatal(err)
	}
	coord := NewCoordinator(path, mgr.Queries())
	active, err := coord.StartQuoteRun(context.Background(), JobStooq, TriggerCLI)
	if err != nil {
		t.Fatalf("StartQuoteRun: %v", err)
	}
	defer active.Release()
	var staleStatus, staleErr string
	if err := mgr.DB().QueryRowContext(context.Background(),
		"SELECT status, error_message FROM etl_runs WHERE id = ?", staleID).Scan(&staleStatus, &staleErr); err != nil {
		t.Fatal(err)
	}
	if staleStatus != RunFailed || staleErr != StaleLockErrorMessage {
		t.Fatalf("stale quote run = %q %q", staleStatus, staleErr)
	}
	var nbpStatus string
	if err := mgr.DB().QueryRowContext(context.Background(),
		"SELECT status FROM etl_runs WHERE id = ?", nbpID).Scan(&nbpStatus); err != nil {
		t.Fatal(err)
	}
	if nbpStatus != RunRunning {
		t.Fatalf("non-quote run status = %q, want running", nbpStatus)
	}
	rows := int64(0)
	if err := active.Finish(context.Background(), RunSucceeded, FinishOptions{RowsWritten: &rows}); err != nil {
		t.Fatal(err)
	}
}

func TestResolveLiveQuotesLoopSettings(t *testing.T) {
	mgr, _ := newTestManager(t)
	enabled, interval, marketHours, err := resolveLiveQuotesLoopSettings(context.Background(), mgr, LiveQuotesOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	if enabled || interval != 5*time.Minute || !marketHours {
		t.Fatalf("defaults = %v %v %v", enabled, interval, marketHours)
	}
	if _, err := db.SaveMarketDataSettings(context.Background(), mgr.Queries(), db.MarketDataSettingsUpdate{
		MarketDataProvider:        db.ProviderYfinance,
		StooqBaseURL:              db.DefaultStooqBaseURL,
		ReportingCurrency:         db.CurrencyPLN,
		UILanguage:                db.UILanguageEN,
		LiveQuotesEnabled:         true,
		LiveQuotesIntervalMinutes: 30,
		MarketHoursOnly:           false,
	}); err != nil {
		t.Fatal(err)
	}
	enabled, interval, marketHours, err = resolveLiveQuotesLoopSettings(context.Background(), mgr, LiveQuotesOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	if !enabled || interval != 30*time.Minute || marketHours {
		t.Fatalf("saved = %v %v %v", enabled, interval, marketHours)
	}
	overrideInterval := 5
	overrideEnabled := false
	overrideHours := true
	enabled, interval, marketHours, err = resolveLiveQuotesLoopSettings(context.Background(), mgr, LiveQuotesOverrides{
		Enabled:         &overrideEnabled,
		IntervalMinutes: &overrideInterval,
		MarketHoursOnly: &overrideHours,
	})
	if err != nil {
		t.Fatal(err)
	}
	if enabled || interval != 5*time.Minute || !marketHours {
		t.Fatalf("overrides = %v %v %v", enabled, interval, marketHours)
	}
}
