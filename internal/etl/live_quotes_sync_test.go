package etl

import (
	"context"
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

func TestParseRawYFinanceQuote(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 18, 15, 30, 5, 0, time.UTC)
	quote, err := ParseRawYFinanceQuote(RawYFinanceQuote{
		Symbol:        "VWRL.L",
		Price:         1234.5,
		PreviousClose: 1200,
		Currency:      "GBp",
		QuotedAt:      "2026-12-18T15:30:00+00:00",
	}, "EUR", "UNIT", now)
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

	fallback, err := ParseRawYFinanceQuote(RawYFinanceQuote{Price: "42.25"}, "USD", "UNIT", now)
	if err != nil || fallback == nil {
		t.Fatalf("fallback = %+v err=%v", fallback, err)
	}
	if fallback.Currency != "USD" || fallback.PriceMicros != 42_250_000 || fallback.QuotedAt != "2026-12-18T15:30:05Z" {
		t.Fatalf("fallback = %+v", fallback)
	}
	missing, err := ParseRawYFinanceQuote(RawYFinanceQuote{Symbol: "X"}, "USD", "UNIT", now)
	if err != nil || missing != nil {
		t.Fatalf("missing price = %+v err=%v", missing, err)
	}
	malformed, err := ParseRawYFinanceQuote(RawYFinanceQuote{Price: 42.25, QuotedAt: "not-a-timestamp"}, "USD", "UNIT", now)
	if err == nil || malformed != nil || !strings.Contains(err.Error(), "invalid quoted_at") {
		t.Fatalf("malformed quoted_at = %+v err=%v", malformed, err)
	}
	gram, err := ParseRawYFinanceQuote(RawYFinanceQuote{
		Price: 3110.34768, PreviousClose: 1555.17384, Currency: "USD", QuotedAt: "2026-12-18T15:30:00Z",
	}, "EUR", "GRAM", now)
	if err != nil || gram == nil || gram.Currency != "USD" || gram.PriceMicros != 100_000_000 {
		t.Fatalf("gram quote = %+v err=%v", gram, err)
	}
	if gram.PrevCloseMicros == nil || *gram.PrevCloseMicros != 50_000_000 {
		t.Fatalf("gram prev close = %+v", gram.PrevCloseMicros)
	}
	gramGBp, err := ParseRawYFinanceQuote(RawYFinanceQuote{
		Price: 311034.768, PreviousClose: 155517.384, Currency: "GBp", QuotedAt: "2026-12-18T15:30:00Z",
	}, "EUR", "GRAM", now)
	if err != nil || gramGBp == nil || gramGBp.Currency != "GBP" || gramGBp.PriceMicros != 100_000_000 {
		t.Fatalf("gram GBp quote = %+v err=%v", gramGBp, err)
	}
	if gramGBp.PrevCloseMicros == nil || *gramGBp.PrevCloseMicros != 50_000_000 {
		t.Fatalf("gram GBp prev close = %+v", gramGBp.PrevCloseMicros)
	}
	troyOz, err := ParseRawYFinanceQuote(RawYFinanceQuote{
		Price: 2500.0, Currency: "USD", QuotedAt: "2026-12-18T15:30:00Z",
	}, "EUR", "TROY_OZ", now)
	if err != nil || troyOz == nil || troyOz.PriceMicros != 2_500_000_000 {
		t.Fatalf("troy oz quote = %+v err=%v", troyOz, err)
	}
	emptyPrice, err := ParseRawYFinanceQuote(RawYFinanceQuote{Price: "   ", Currency: "USD"}, "USD", "GRAM", now)
	if err != nil || emptyPrice != nil {
		t.Fatalf("empty gram quote = %+v err=%v", emptyPrice, err)
	}
}

func TestSyncLiveQuotesConvertsGramInstrument(t *testing.T) {
	mgr, _ := newTestManager(t)
	accountID := insertAccount(t, mgr, "Main Brokerage")
	goldID := insertInstrument(t, mgr, "XXXX", "XAU", "Physical Gold (g)", "USD",
		withAsset("GOLD"), withYFSymbol("GC=F"), withQuantityUnit("GRAM"))
	insertTransaction(t, mgr, accountID, goldID, "BUY", 1_000_000_000, "2026-01-02")

	var symbols []string
	yf := YFinanceQuoteFetcherFunc(func(_ context.Context, symbol string) (RawYFinanceQuote, error) {
		symbols = append(symbols, symbol)
		return RawYFinanceQuote{
			Symbol: symbol, Price: 3110.34768, PreviousClose: 1555.17384,
			Currency: "USD", QuotedAt: "2026-01-15T15:30:00Z",
		}, nil
	})
	now := time.Date(2026, 1, 15, 16, 0, 0, 0, time.UTC)
	summary, err := SyncLiveQuotes(context.Background(), mgr, LiveQuotesSyncOptions{
		YFinanceQuoteFetcher: yf,
		Now:                  func() time.Time { return now },
		MarketHoursOnly:      false,
		Max429Retries:        -1,
		Log:                  func(string, ...any) {},
	})
	if err != nil {
		t.Fatalf("SyncLiveQuotes: %v", err)
	}
	if summary.InstrumentsTotal != 1 || summary.RowsWritten != 1 || summary.QuotesYFinance != 1 {
		t.Fatalf("summary = %+v", summary)
	}
	if len(symbols) != 1 || symbols[0] != "GC=F" {
		t.Fatalf("symbols = %v, want [GC=F]", symbols)
	}
	var price int64
	var currency string
	if err := mgr.DB().QueryRowContext(context.Background(),
		"SELECT price_micros, currency FROM live_quotes WHERE instrument_id = ?", goldID).Scan(&price, &currency); err != nil {
		t.Fatalf("live quote missing: %v", err)
	}
	if price != 100_000_000 || currency != "USD" {
		t.Fatalf("stored per-gram quote = %d %s", price, currency)
	}
}

func TestYFinanceSubprocessFetchQuote(t *testing.T) {
	t.Parallel()
	script := filepath.Join(t.TempDir(), "quote.sh")
	content := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--mode\" ] && [ \"$2\" = \"quote\" ] && [ \"$4\" = \"AAPL\" ]; then\n" +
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
	quote, err := ParseRawYFinanceQuote(raw, "EUR", "UNIT", time.Date(2026, 12, 18, 15, 31, 0, 0, time.UTC))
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
	openID := insertInstrument(t, mgr, "XWAR", "PKN", "Orlen", "PLN")
	closedID := insertInstrument(t, mgr, "XWAR", "CDR", "CD Projekt", "PLN")
	otherOpenID := insertInstrument(t, mgr, "XWAR", "PZU", "PZU", "PLN")
	insertTransaction(t, mgr, accountID, openID, "BUY", 1_000_000_000, "2026-01-02")
	insertTransaction(t, mgr, accountID, closedID, "BUY", 500_000_000, "2026-01-02")
	insertTransaction(t, mgr, accountID, closedID, "SELL", 500_000_000, "2026-01-03")
	insertTransaction(t, mgr, accountID, otherOpenID, "BUY", 200_000_000, "2026-01-02")

	archivedAccountID := insertAccount(t, mgr, "Archived")
	archivedInstrumentID := insertInstrument(t, mgr, "XWAR", "OLD", "Old Co", "PLN")
	insertTransaction(t, mgr, archivedAccountID, archivedInstrumentID, "BUY", 100_000_000, "2026-01-02")
	if _, err := mgr.DB().ExecContext(context.Background(), "UPDATE accounts SET is_archived = 1 WHERE id = ?", archivedAccountID); err != nil {
		t.Fatal(err)
	}

	var symbols []string
	yf := YFinanceQuoteFetcherFunc(func(_ context.Context, symbol string) (RawYFinanceQuote, error) {
		symbols = append(symbols, symbol)
		switch symbol {
		case "PKN.WA":
			return RawYFinanceQuote{Symbol: symbol, Price: 60.50, Currency: "PLN", QuotedAt: "2026-01-15T11:00:00Z"}, nil
		case "PZU.WA":
			return RawYFinanceQuote{Symbol: symbol, Price: 40.25, Currency: "PLN", QuotedAt: "2026-01-15T11:00:00Z"}, nil
		default:
			return RawYFinanceQuote{}, nil
		}
	})
	now := time.Date(2026, 1, 15, 11, 30, 0, 0, time.UTC)
	summary, err := SyncLiveQuotes(context.Background(), mgr, LiveQuotesSyncOptions{
		YFinanceQuoteFetcher: yf,
		Now:                  func() time.Time { return now },
		MarketHoursOnly:      true,
		Max429Retries:        -1,
		Log:                  func(string, ...any) {},
	})
	if err != nil {
		t.Fatalf("SyncLiveQuotes: %v", err)
	}
	if summary.InstrumentsTotal != 2 || summary.RowsWritten != 2 || summary.InstrumentsFetched != 2 || summary.QuotesYFinance != 2 {
		t.Fatalf("summary = %+v", summary)
	}
	if len(symbols) != 2 {
		t.Fatalf("yfinance symbols = %v", symbols)
	}
	for _, s := range symbols {
		if strings.Contains(s, "CDR") || strings.Contains(s, "OLD") {
			t.Fatalf("closed/archived instrument fetched: %v", symbols)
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
	instrumentID := insertInstrument(t, mgr, "XNYS", "AAPL", "Apple", "USD")
	insertTransaction(t, mgr, accountID, instrumentID, "BUY", 100_000_000, "2026-01-02")
	manualID := insertInstrument(t, mgr, "XNYS", "MANUAL", "Manual Only", "USD", withPref("MANUAL"))
	insertTransaction(t, mgr, accountID, manualID, "BUY", 100_000_000, "2026-01-02")
	upsertSetting(t, mgr, db.KeyMarketHoursOnly, "1")
	var symbols []string
	yf := YFinanceQuoteFetcherFunc(func(_ context.Context, symbol string) (RawYFinanceQuote, error) {
		symbols = append(symbols, symbol)
		return RawYFinanceQuote{Symbol: symbol, Price: 180.50, Currency: "USD", QuotedAt: "2026-01-17T12:00:00Z"}, nil
	})
	saturday := time.Date(2026, 1, 17, 15, 0, 0, 0, time.UTC)
	summary, err := SyncLiveQuotes(context.Background(), mgr, LiveQuotesSyncOptions{
		YFinanceQuoteFetcher: yf,
		Now:                  func() time.Time { return saturday },
		MarketHoursOnly:      true,
		Log:                  func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !summary.MarketClosed || summary.SkippedMarketClosed != 1 || summary.SkippedManual != 1 || summary.RowsWritten != 0 || len(symbols) != 0 {
		t.Fatalf("closed summary = %+v symbols=%v", summary, symbols)
	}
	summary, err = SyncLiveQuotes(context.Background(), mgr, LiveQuotesSyncOptions{
		YFinanceQuoteFetcher: yf,
		Now:                  func() time.Time { return saturday },
		MarketHoursOnly:      false,
		Max429Retries:        -1,
		Log:                  func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary.MarketClosed || summary.SkippedManual != 1 || summary.RowsWritten != 1 || len(symbols) != 1 {
		t.Fatalf("override summary = %+v symbols=%v", summary, symbols)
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
	openID := insertInstrument(t, mgr, "XWAR", "PKN", "Orlen", "PLN")
	closedID := insertInstrument(t, mgr, "XWAR", "CDR", "CD Projekt", "PLN")
	insertTransaction(t, mgr, accountID, openID, "BUY", 100_000_000, "2026-01-02")
	insertTransaction(t, mgr, accountID, closedID, "BUY", 100_000_000, "2026-01-02")
	insertTransaction(t, mgr, accountID, closedID, "SELL", 100_000_000, "2026-01-03")
	var symbols []string
	yf := YFinanceQuoteFetcherFunc(func(_ context.Context, symbol string) (RawYFinanceQuote, error) {
		symbols = append(symbols, symbol)
		if symbol == "PKN.WA" {
			return RawYFinanceQuote{Symbol: symbol, Price: 60.50, Currency: "PLN", QuotedAt: "2026-01-15T11:00:00Z"}, nil
		}
		return RawYFinanceQuote{}, nil
	})
	now := time.Date(2026, 1, 15, 11, 30, 0, 0, time.UTC)
	code, stdout, stderr := runCLI(t, []string{"quotes", "--db", path}, CLIOptions{
		YFinanceQuoteFetcher: yf,
		Now:                  func() time.Time { return now },
		Sleep:                func(context.Context, time.Duration) error { return nil },
	})
	if code != 0 {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "status=succeeded") || !strings.Contains(stdout, "rows_written=1") || !strings.Contains(stdout, "market_closed=false") {
		t.Fatalf("stdout = %q", stdout)
	}
	if len(symbols) != 1 || strings.Contains(symbols[0], "CDR") {
		t.Fatalf("symbols = %v", symbols)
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
	if status.LatestRun == nil || status.LatestRun.JobType != JobQuotes || status.LatestRun.Status != RunSucceeded || status.LatestRun.RowsWritten != 1 {
		t.Fatalf("latest run = %+v", status.LatestRun)
	}
	summary := ParseSummary(*status.LatestRun)
	if summary["rows_written"] != float64(1) || summary["market_closed"] != false {
		t.Fatalf("summary = %v", summary)
	}

	symbols = nil
	saturday := time.Date(2026, 1, 17, 11, 30, 0, 0, time.UTC)
	code, stdout, stderr = runCLI(t, []string{"quotes", "--db", path}, CLIOptions{
		YFinanceQuoteFetcher: yf,
		Now:                  func() time.Time { return saturday },
	})
	if code != 0 || !strings.Contains(stdout, "market_closed=true") || len(symbols) != 0 {
		t.Fatalf("weekend exit=%d stdout=%q stderr=%q symbols=%v", code, stdout, stderr, symbols)
	}
	code, stdout, stderr = runCLI(t, []string{"quotes", "--db", path, "--market-hours-only=false"}, CLIOptions{
		YFinanceQuoteFetcher: yf,
		Now:                  func() time.Time { return saturday },
		Sleep:                func(context.Context, time.Duration) error { return nil },
	})
	if code != 0 || !strings.Contains(stdout, "rows_written=1") || len(symbols) != 1 {
		t.Fatalf("override exit=%d stdout=%q stderr=%q symbols=%v", code, stdout, stderr, symbols)
	}
}

func TestLiveQuotesLoopRunsWhenEnabledAndUsesInterval(t *testing.T) {
	mgr, _ := newTestManager(t)
	accountID := insertAccount(t, mgr, "Main")
	instrumentID := insertInstrument(t, mgr, "XWAR", "PKN", "Orlen", "PLN")
	insertTransaction(t, mgr, accountID, instrumentID, "BUY", 100_000_000, "2026-01-02")
	if _, err := db.SaveMarketDataSettings(context.Background(), mgr.Queries(), db.MarketDataSettingsUpdate{
		MarketDataProvider:        db.ProviderYfinance,
		ReportingCurrency:         db.CurrencyPLN,
		UILanguage:                db.UILanguageEN,
		LiveQuotesEnabled:         true,
		LiveQuotesIntervalMinutes: 15,
		MarketHoursOnly:           false,
	}); err != nil {
		t.Fatalf("SaveMarketDataSettings: %v", err)
	}
	yf := YFinanceQuoteFetcherFunc(func(_ context.Context, symbol string) (RawYFinanceQuote, error) {
		return RawYFinanceQuote{Symbol: symbol, Price: 60.50, Currency: "PLN", QuotedAt: "2026-01-15T11:00:00Z"}, nil
	})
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
			YFinanceQuoteFetcher: yf,
			Log:                  func(string, ...any) {},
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
		VALUES ('QUOTES', 'running', 'CLI', 'QUOTES', 999999)`)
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
	active, err := coord.StartQuoteRun(context.Background(), JobQuotes, TriggerCLI)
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
