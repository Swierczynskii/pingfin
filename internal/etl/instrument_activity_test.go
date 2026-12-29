package etl

import (
	"context"
	"strings"
	"testing"
	"time"

	"pingfin/internal/db"
)

func insertArchivedAccount(t *testing.T, mgr *db.DBManager, name string) int64 {
	t.Helper()
	res, err := mgr.DB().ExecContext(context.Background(),
		`INSERT INTO accounts (name, broker, account_type, currency, is_archived) VALUES (?, 'BROKER', 'BROKERAGE', 'PLN', 1)`, name)
	if err != nil {
		t.Fatalf("insert archived account %s: %v", name, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func insertMarketPrice(t *testing.T, mgr *db.DBManager, instrumentID int64, priceDate string, closeMicros int64, currency string) {
	t.Helper()
	_, err := mgr.DB().ExecContext(context.Background(),
		`INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source, fetched_at) VALUES (?, ?, ?, ?, 'YFINANCE', '2026-01-01T00:00:00Z')`,
		instrumentID, priceDate, closeMicros, currency)
	if err != nil {
		t.Fatalf("insert market_price: %v", err)
	}
}

func insertMarketSplit(t *testing.T, mgr *db.DBManager, instrumentID int64, splitDate string, ratioE6 int64) {
	t.Helper()
	_, err := mgr.DB().ExecContext(context.Background(),
		`INSERT INTO market_splits (instrument_id, split_date, ratio_e6, source, fetched_at) VALUES (?, ?, ?, 'YFINANCE', '2026-01-01T00:00:00Z')`,
		instrumentID, splitDate, ratioE6)
	if err != nil {
		t.Fatalf("insert market_split: %v", err)
	}
}

func TestSyncMarketDataSkipsClosedCoveredArchivedUntradedAndManual(t *testing.T) {
	mgr, _ := newTestManager(t)
	mainAcc := insertAccount(t, mgr, "Active Brokerage")
	archAcc := insertArchivedAccount(t, mgr, "Archived Brokerage")

	activeID := insertInstrument(t, mgr, "XNAS", "AAPL", "Apple", "USD")
	closedCoveredID := insertInstrument(t, mgr, "XNAS", "MSFT", "Microsoft", "USD")
	archivedID := insertInstrument(t, mgr, "XNAS", "ARCH", "Archived Corp", "USD")
	untradedID := insertInstrument(t, mgr, "XNAS", "IDLE", "Untraded Corp", "USD")
	manualID := insertInstrument(t, mgr, "XNAS", "MANU", "Manual Corp", "USD", withPref("MANUAL"))

	insertTransaction(t, mgr, mainAcc, activeID, "BUY", 200_000_000, "2026-01-05")
	insertTransaction(t, mgr, mainAcc, closedCoveredID, "BUY", 100_000_000, "2025-03-03")
	insertTransaction(t, mgr, mainAcc, closedCoveredID, "SELL", 100_000_000, "2025-06-13")
	insertMarketPrice(t, mgr, closedCoveredID, "2025-03-03", 400_000_000, "USD")
	insertMarketPrice(t, mgr, closedCoveredID, "2025-06-13", 450_000_000, "USD")

	insertTransaction(t, mgr, archAcc, archivedID, "BUY", 100_000_000, "2025-01-10")
	insertMarketPrice(t, mgr, archivedID, "2025-01-10", 50_000_000, "USD")

	insertTransaction(t, mgr, mainAcc, manualID, "BUY", 100_000_000, "2026-01-05")
	_ = untradedID

	yf := &fakeYFFetcher{responses: map[string]any{
		"AAPL": RawYFinanceHistory{
			Currency: "USD",
			Prices:   []RawPriceRow{{Date: "2026-12-03", Close: 230.0}},
		},
		"MSFT": RawYFinanceHistory{
			Currency: "USD",
			Prices:   []RawPriceRow{{Date: "2026-12-03", Close: 460.0}},
		},
		"ARCH": RawYFinanceHistory{
			Currency: "USD",
			Prices:   []RawPriceRow{{Date: "2026-12-03", Close: 55.0}},
		},
		"IDLE": RawYFinanceHistory{
			Currency: "USD",
			Prices:   []RawPriceRow{{Date: "2026-12-03", Close: 10.0}},
		},
		"MANU": RawYFinanceHistory{
			Currency: "USD",
			Prices:   []RawPriceRow{{Date: "2026-12-03", Close: 99.0}},
		},
	}}

	summary, err := SyncMarketData(context.Background(), mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate:        "2026-12-04",
		YFinanceFetcher: yf,
		Log:             func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary.InstrumentsTotal != 2 || summary.InstrumentsSynced != 1 || summary.InstrumentsSkipped != 1 {
		t.Fatalf("summary = %+v", summary)
	}
	called := map[string]bool{}
	for _, call := range yf.calls {
		called[call[0]] = true
	}
	if !called["AAPL"] {
		t.Fatalf("expected AAPL fetch, calls=%v", yf.calls)
	}
	for _, forbidden := range []string{"MSFT", "ARCH", "IDLE", "MANU"} {
		if called[forbidden] {
			t.Fatalf("unexpected outbound call for %s: calls=%v", forbidden, yf.calls)
		}
	}

	var msftCount, archCount int
	if err := mgr.DB().QueryRow("SELECT COUNT(*) FROM market_prices WHERE instrument_id = ?", closedCoveredID).Scan(&msftCount); err != nil {
		t.Fatal(err)
	}
	if err := mgr.DB().QueryRow("SELECT COUNT(*) FROM market_prices WHERE instrument_id = ?", archivedID).Scan(&archCount); err != nil {
		t.Fatal(err)
	}
	if msftCount != 2 || archCount != 1 {
		t.Fatalf("existing history altered: msft=%d arch=%d", msftCount, archCount)
	}
}

func TestSyncMarketDataBackfillsClosedPositionOnceUpToLastSellDate(t *testing.T) {
	mgr, _ := newTestManager(t)
	acc := insertAccount(t, mgr, "Brokerage")
	closedID := insertInstrument(t, mgr, "XNAS", "NFLX", "Netflix", "USD")
	weekendClosedID := insertInstrument(t, mgr, "XNAS", "NVDA", "Nvidia", "USD")
	archAcc := insertArchivedAccount(t, mgr, "Old Brokerage")
	archClosedID := insertInstrument(t, mgr, "XNAS", "OLDX", "Old Corp", "USD")

	insertTransaction(t, mgr, acc, closedID, "BUY", 100_000_000, "2024-03-04")
	insertTransaction(t, mgr, acc, closedID, "SELL", 100_000_000, "2024-06-14")

	insertTransaction(t, mgr, acc, weekendClosedID, "BUY", 100_000_000, "2024-03-02")
	insertTransaction(t, mgr, acc, weekendClosedID, "SELL", 100_000_000, "2024-06-15")

	insertTransaction(t, mgr, archAcc, archClosedID, "BUY", 100_000_000, "2024-03-04")
	insertTransaction(t, mgr, archAcc, archClosedID, "SELL", 100_000_000, "2024-06-14")

	first := &fakeYFFetcher{responses: map[string]any{
		"NFLX": RawYFinanceHistory{
			Currency: "USD",
			Prices: []RawPriceRow{
				{Date: "2024-03-04", Close: 600.0},
				{Date: "2024-06-14", Close: 670.0},
			},
		},
		"NVDA": RawYFinanceHistory{
			Currency: "USD",
			Prices: []RawPriceRow{
				{Date: "2024-03-04", Close: 85.0},
				{Date: "2024-06-14", Close: 131.0},
			},
		},
	}}

	summary1, err := SyncMarketData(context.Background(), mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate:        "2026-12-04",
		YFinanceFetcher: first,
		Log:             func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary1.InstrumentsTotal != 2 || summary1.InstrumentsSynced != 2 || summary1.PricesWritten != 4 {
		t.Fatalf("summary1 = %+v", summary1)
	}
	callBySymbol := map[string][3]string{}
	for _, call := range first.calls {
		callBySymbol[call[0]] = call
	}
	if callBySymbol["NFLX"] != [3]string{"NFLX", "", "2024-06-14"} {
		t.Fatalf("NFLX call = %v, want end capped at last_sell_date", callBySymbol["NFLX"])
	}
	if callBySymbol["NVDA"] != [3]string{"NVDA", "", "2024-06-15"} {
		t.Fatalf("NVDA call = %v, want end capped at last_sell_date", callBySymbol["NVDA"])
	}
	if _, called := callBySymbol["OLDX"]; called {
		t.Fatalf("archived closed instrument should not be fetched: %v", first.calls)
	}

	second := &fakeYFFetcher{responses: map[string]any{}}
	summary2, err := SyncMarketData(context.Background(), mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate:        "2026-12-05",
		YFinanceFetcher: second,
		Log:             func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary2.InstrumentsTotal != 0 || summary2.InstrumentsSynced != 0 {
		t.Fatalf("summary2 = %+v, want 0 instruments synced on second run", summary2)
	}
	for _, call := range second.calls {
		if call[0] == "NFLX" || call[0] == "NVDA" || call[0] == "OLDX" {
			t.Fatalf("unexpected second-run fetch for covered closed instrument: %v", second.calls)
		}
	}
}

func TestSyncMarketDataIncludeHistoricalAndCLIFlag(t *testing.T) {
	mgr, path := newTestManager(t)
	acc := insertAccount(t, mgr, "Brokerage")
	archAcc := insertArchivedAccount(t, mgr, "Archived")

	closedID := insertInstrument(t, mgr, "XNAS", "MSFT", "Microsoft", "USD")
	archID := insertInstrument(t, mgr, "XNAS", "ARCH", "Archived Corp", "USD")
	untradedID := insertInstrument(t, mgr, "XNAS", "IDLE", "Untraded Corp", "USD")
	manualID := insertInstrument(t, mgr, "XNAS", "MANU", "Manual Corp", "USD", withPref("MANUAL"))

	insertTransaction(t, mgr, acc, closedID, "BUY", 100_000_000, "2025-01-10")
	insertTransaction(t, mgr, acc, closedID, "SELL", 100_000_000, "2025-02-10")
	insertMarketPrice(t, mgr, closedID, "2025-01-10", 400_000_000, "USD")
	insertMarketPrice(t, mgr, closedID, "2025-02-10", 410_000_000, "USD")
	insertTransaction(t, mgr, archAcc, archID, "BUY", 100_000_000, "2025-01-10")
	_ = untradedID
	_ = manualID

	yf := &fakeYFFetcher{responses: map[string]any{
		"MSFT": RawYFinanceHistory{Currency: "USD", Prices: []RawPriceRow{{Date: "2026-12-03", Close: 460.0}}},
		"ARCH": RawYFinanceHistory{Currency: "USD", Prices: []RawPriceRow{{Date: "2026-12-03", Close: 55.0}}},
		"IDLE": RawYFinanceHistory{Currency: "USD", Prices: []RawPriceRow{{Date: "2026-12-03", Close: 12.0}}},
	}}

	fixedNow := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	code, stdout, stderr := runCLI(t, []string{"prices", "--db", path, "--include-historical"}, CLIOptions{
		YFinanceFetcher: yf,
		Now:             func() time.Time { return fixedNow },
	})
	if code != 0 {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	called := map[string]bool{}
	for _, call := range yf.calls {
		called[call[0]] = true
	}
	for _, want := range []string{"MSFT", "ARCH", "IDLE"} {
		if !called[want] {
			t.Errorf("missing expected historical fetch for %s; calls=%v", want, yf.calls)
		}
	}
	if called["MANU"] {
		t.Errorf("MANUAL instrument should still be skipped with --include-historical: %v", yf.calls)
	}

	codeBad, _, _ := runCLI(t, []string{"fx", "--db", path, "--include-historical"}, CLIOptions{})
	if codeBad != 2 {
		t.Fatalf("expected exit 2 for --include-historical on fx, got %d", codeBad)
	}
}

func TestSyncFundamentalsActiveNonManualOnly(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	q := mgr.Queries()
	acc := insertAccount(t, mgr, "Active")
	archAcc := insertArchivedAccount(t, mgr, "Archived")

	activeID := insertInstrument(t, mgr, "XNAS", "AAPL", "Apple", "USD")
	manualID := insertInstrument(t, mgr, "XNAS", "MANU", "Manual Corp", "USD", withPref("MANUAL"))
	goldID := insertInstrument(t, mgr, "XXXX", "XAU", "Physical Gold (g)", "USD",
		withAsset("GOLD"), withYFSymbol("GC=F"), withQuantityUnit("GRAM"))
	closedID := insertInstrument(t, mgr, "XNAS", "MSFT", "Microsoft", "USD")
	archivedID := insertInstrument(t, mgr, "XNAS", "ARCH", "Archived Corp", "USD")
	insertInstrument(t, mgr, "XNAS", "IDLE", "Untraded Corp", "USD")

	insertTransaction(t, mgr, acc, activeID, "BUY", 100_000_000, "2026-01-05")
	insertTransaction(t, mgr, acc, manualID, "BUY", 100_000_000, "2026-01-05")
	insertTransaction(t, mgr, acc, goldID, "BUY", 100_000_000, "2026-01-05")
	insertTransaction(t, mgr, acc, closedID, "BUY", 100_000_000, "2025-01-05")
	insertTransaction(t, mgr, acc, closedID, "SELL", 100_000_000, "2025-06-05")
	insertTransaction(t, mgr, archAcc, archivedID, "BUY", 100_000_000, "2026-01-05")

	var requested []string
	fetcher := FundamentalsFetcherFunc(func(_ context.Context, symbols []string, _ bool) ([]RawFundamentals, error) {
		requested = append(requested, symbols...)
		return []RawFundamentals{{Symbol: "AAPL", PeTrailing: 29.5, Sector: "Technology"}}, nil
	})
	fixedNow := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	summary, err := SyncFundamentals(ctx, q, FundamentalsSyncOptions{
		Fetcher: fetcher,
		Now:     func() time.Time { return fixedNow },
		Log:     func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary.InstrumentsTotal != 3 || summary.InstrumentsSynced != 1 || summary.InstrumentsSkipped != 2 || summary.RowsWritten != 1 {
		t.Fatalf("summary = %+v", summary)
	}
	if strings.Join(requested, ",") != "AAPL" {
		t.Fatalf("requested symbols = %v, want [AAPL]", requested)
	}
}

func TestSplitAdjustedOpenQuantityForEODFundamentalsAndLiveQuotes(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	acc := insertAccount(t, mgr, "Brokerage")

	revClosedID := insertInstrument(t, mgr, "XNAS", "REVS", "Reverse Split Closed", "USD")
	insertTransaction(t, mgr, acc, revClosedID, "BUY", 1_000_000_000, "2025-01-10")
	insertMarketSplit(t, mgr, revClosedID, "2025-03-01", 500_000)
	insertTransaction(t, mgr, acc, revClosedID, "SELL", 500_000_000, "2025-04-10")
	insertMarketPrice(t, mgr, revClosedID, "2025-01-10", 10_000_000, "USD")
	insertMarketPrice(t, mgr, revClosedID, "2025-04-10", 20_000_000, "USD")

	fwdOpenID := insertInstrument(t, mgr, "XNAS", "FWDO", "Forward Split Open", "USD")
	insertTransaction(t, mgr, acc, fwdOpenID, "BUY", 1_000_000_000, "2025-01-10")
	insertMarketSplit(t, mgr, fwdOpenID, "2025-03-01", 2_000_000)
	insertTransaction(t, mgr, acc, fwdOpenID, "SELL", 1_500_000_000, "2025-04-10")

	yf := &fakeYFFetcher{responses: map[string]any{
		"FWDO": RawYFinanceHistory{Currency: "USD", Prices: []RawPriceRow{{Date: "2026-12-03", Close: 120.0}}},
		"REVS": RawYFinanceHistory{Currency: "USD", Prices: []RawPriceRow{{Date: "2026-12-03", Close: 25.0}}},
	}}
	eodSummary, err := SyncMarketData(ctx, mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate:        "2026-12-04",
		YFinanceFetcher: yf,
		Log:             func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if eodSummary.InstrumentsTotal != 1 || eodSummary.InstrumentsSynced != 1 {
		t.Fatalf("eodSummary = %+v", eodSummary)
	}
	for _, call := range yf.calls {
		if call[0] == "REVS" {
			t.Fatalf("reverse-split closed position should not be fetched: %v", yf.calls)
		}
	}

	var fundRequested []string
	fundSummary, err := SyncFundamentals(ctx, mgr.Queries(), FundamentalsSyncOptions{
		Fetcher: FundamentalsFetcherFunc(func(_ context.Context, symbols []string, _ bool) ([]RawFundamentals, error) {
			fundRequested = append(fundRequested, symbols...)
			return []RawFundamentals{{Symbol: "FWDO", Sector: "Technology"}}, nil
		}),
		Now: func() time.Time { return time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC) },
		Log: func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if fundSummary.InstrumentsTotal != 1 || fundSummary.InstrumentsSynced != 1 || strings.Join(fundRequested, ",") != "FWDO" {
		t.Fatalf("fundSummary = %+v requested=%v", fundSummary, fundRequested)
	}

	var quoteRequested []string
	quoteSummary, err := SyncLiveQuotesLocked(ctx, mgr, LiveQuotesSyncOptions{
		Now:             func() time.Time { return time.Date(2026, 12, 4, 16, 0, 0, 0, time.UTC) },
		MarketHoursOnly: false,
		YFinanceQuoteFetcher: YFinanceQuoteFetcherFunc(func(_ context.Context, symbol string) (RawYFinanceQuote, error) {
			quoteRequested = append(quoteRequested, symbol)
			return RawYFinanceQuote{Symbol: symbol, Price: 121.0, Currency: "USD"}, nil
		}),
		Log: func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if quoteSummary.InstrumentsTotal != 1 || quoteSummary.InstrumentsFetched != 1 || strings.Join(quoteRequested, ",") != "FWDO" {
		t.Fatalf("quoteSummary = %+v requested=%v", quoteSummary, quoteRequested)
	}
}

func TestClosedPositionWeekdayHolidayBoundariesDoNotRefetch(t *testing.T) {
	mgr, _ := newTestManager(t)
	acc := insertAccount(t, mgr, "Brokerage")
	holidayID := insertInstrument(t, mgr, "XNAS", "HOLI", "Holiday Corp", "USD")
	cryptoID := insertInstrument(t, mgr, "XXXX", "BITCOIN", "BITCOIN", "PLN", withAsset("OTHER"))

	insertTransaction(t, mgr, acc, holidayID, "BUY", 100_000_000, "2024-03-29")
	insertTransaction(t, mgr, acc, holidayID, "SELL", 100_000_000, "2024-07-04")

	insertTransaction(t, mgr, acc, cryptoID, "BUY", 100_000_000, "2024-03-29")
	insertTransaction(t, mgr, acc, cryptoID, "SELL", 100_000_000, "2024-07-04")
	insertMarketPrice(t, mgr, cryptoID, "2024-03-29", 70_000_000_000, "USD")
	insertMarketPrice(t, mgr, cryptoID, "2024-07-03", 60_000_000_000, "USD")

	first := &fakeYFFetcher{responses: map[string]any{
		"HOLI": RawYFinanceHistory{
			Currency: "USD",
			Prices: []RawPriceRow{
				{Date: "2024-04-02", Close: 100.0},
				{Date: "2024-07-03", Close: 112.0},
			},
		},
		"BTC-USD": RawYFinanceHistory{
			Currency: "USD",
			Prices:   []RawPriceRow{{Date: "2024-07-04", Close: 58000.0}},
		},
	}}

	summary1, err := SyncMarketData(context.Background(), mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate:        "2026-12-04",
		YFinanceFetcher: first,
		Log:             func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary1.InstrumentsTotal != 2 || summary1.InstrumentsSynced != 2 {
		t.Fatalf("summary1 = %+v", summary1)
	}

	second := &fakeYFFetcher{responses: map[string]any{}}
	summary2, err := SyncMarketData(context.Background(), mgr.DB(), mgr.Queries(), MarketSyncOptions{
		AsOfDate:        "2026-12-05",
		YFinanceFetcher: second,
		Log:             func(string, ...any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if summary2.InstrumentsTotal != 0 || summary2.InstrumentsSynced != 0 {
		t.Fatalf("summary2 = %+v, want 0 instruments synced on second run", summary2)
	}
	for _, call := range second.calls {
		if call[0] == "HOLI" || call[0] == "BTC-USD" {
			t.Fatalf("unexpected second-run fetch after holiday/crypto coverage: %v", second.calls)
		}
	}

	gapInst := MarketInstrument{AssetClass: "EQUITY", ExchangeMIC: "XNAS", Ticker: "GAP"}
	start, end, needs := closedWindowSyncRange(gapInst, "2024-03-04", "2024-06-14", "2026-12-04", priceDateBounds{
		minDate: "2024-03-04",
		maxDate: "2024-05-01",
		has:     true,
	})
	if !needs || start != "2024-05-02" || end != "2024-06-14" {
		t.Fatalf("tail gap = (%q, %q, %v), want (2024-05-02, 2024-06-14, true)", start, end, needs)
	}
	start2, end2, needs2 := closedWindowSyncRange(gapInst, "2024-03-04", "2024-06-14", "2026-12-04", priceDateBounds{
		minDate: "2024-05-01",
		maxDate: "2024-06-14",
		has:     true,
	})
	if !needs2 || start2 != "" || end2 != "2024-04-30" {
		t.Fatalf("head gap = (%q, %q, %v), want ('', 2024-04-30, true)", start2, end2, needs2)
	}
}
