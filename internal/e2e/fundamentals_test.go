package e2e

import (
	"context"
	"database/sql"
	"net/url"
	"testing"

	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/testdb"
)

func TestFundamentalsAutoMigratesOnServerStartup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath, err := testdb.CreateIn(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("seed database: %v", err)
	}
	legacy, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	if _, err := legacy.DB().ExecContext(ctx, "DROP TABLE instrument_fundamentals"); err != nil {
		_ = legacy.Close()
		t.Fatalf("drop fundamentals table: %v", err)
	}
	if _, err := legacy.DB().ExecContext(ctx, "PRAGMA user_version = 2"); err != nil {
		_ = legacy.Close()
		t.Fatalf("stamp legacy user_version: %v", err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatalf("close legacy database: %v", err)
	}

	e := newEnvForPath(t, dbPath)

	if got := e.scalar("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'instrument_fundamentals'"); got != 1 {
		t.Fatalf("instrument_fundamentals table count = %d, want 1", got)
	}
	if got := e.scalar(`SELECT COUNT(*) FROM pragma_table_info('instrument_fundamentals') WHERE name IN (
		'instrument_id', 'pe_trailing_e4', 'pe_forward_e4', 'pb_ratio_e4',
		'dividend_yield_bps', 'market_cap_minor', 'market_cap_currency',
		'week52_low_micros', 'week52_high_micros', 'beta_e4', 'expense_ratio_bps',
		'sector', 'industry', 'category', 'next_earnings_date', 'source', 'fetched_at')`); got != 17 {
		t.Errorf("fundamentals columns = %d, want 17", got)
	}
	if got := e.scalar("SELECT COUNT(*) FROM pragma_table_info('instrument_fundamentals')"); got != 17 {
		t.Errorf("total fundamentals columns = %d, want 17", got)
	}
	if got := e.scalar("PRAGMA user_version"); got != db.SchemaUserVersion {
		t.Errorf("user_version = %d, want %d", got, db.SchemaUserVersion)
	}

	e.assertContains(e.mustGet("/accounts"), "XTB Domowe")
	e.assertContains(e.mustGet("/investments?as_of="+asOf), "AAPL")
}

func TestFundamentalsLifecycleThroughServerAndCRUD(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	q := e.mgr.Queries()

	form := url.Values{
		"exchange_mic":       {"XNAS"},
		"ticker":             {"FUNDE2E"},
		"name":               {"E2E Fundamentals Corp"},
		"asset_class":        {"ETF"},
		"currency":           {"USD"},
		"preferred_provider": {"AUTO"},
	}
	e.assertContains(e.mustPostForm("/instruments", form), "Instrument saved")
	var instrumentID int64
	if err := e.mgr.DB().QueryRow("SELECT id FROM instruments WHERE ticker = 'FUNDE2E'").Scan(&instrumentID); err != nil {
		t.Fatalf("created instrument lookup: %v", err)
	}

	full := sqlcdb.UpsertInstrumentFundamentalsParams{
		InstrumentID:      instrumentID,
		PeTrailingE4:      sql.NullInt64{Int64: 215000, Valid: true},
		PeForwardE4:       sql.NullInt64{Int64: 189000, Valid: true},
		PbRatioE4:         sql.NullInt64{Int64: 42000, Valid: true},
		DividendYieldBps:  sql.NullInt64{Int64: 185, Valid: true},
		MarketCapMinor:    sql.NullInt64{Int64: 98765432100, Valid: true},
		MarketCapCurrency: sql.NullString{String: "USD", Valid: true},
		Week52LowMicros:   sql.NullInt64{Int64: 150000000, Valid: true},
		Week52HighMicros:  sql.NullInt64{Int64: 250000000, Valid: true},
		BetaE4:            sql.NullInt64{Int64: 11200, Valid: true},
		ExpenseRatioBps:   sql.NullInt64{Int64: 25, Valid: true},
		Sector:            sql.NullString{String: "Technology", Valid: true},
		Industry:          sql.NullString{String: "Software", Valid: true},
		Category:          sql.NullString{String: "Large Blend", Valid: true},
		NextEarningsDate:  sql.NullString{String: "2026-12-31", Valid: true},
		Source:            "YFINANCE",
		FetchedAt:         "2026-12-19T00:00:00Z",
	}
	if _, err := q.UpsertInstrumentFundamentals(ctx, full); err != nil {
		t.Fatalf("upsert fundamentals: %v", err)
	}
	got, err := q.GetInstrumentFundamentals(ctx, instrumentID)
	if err != nil {
		t.Fatalf("get fundamentals: %v", err)
	}
	if got.PeTrailingE4.Int64 != 215000 || got.DividendYieldBps.Int64 != 185 || got.ExpenseRatioBps.Int64 != 25 {
		t.Errorf("stored metrics = %+v", got)
	}
	if got.Sector.String != "Technology" || got.Category.String != "Large Blend" || got.MarketCapCurrency.String != "USD" {
		t.Errorf("stored text metrics = %+v", got)
	}
	if got.NextEarningsDate.String != "2026-12-31" || got.Source != "YFINANCE" || got.FetchedAt != "2026-12-19T00:00:00Z" {
		t.Errorf("stored metadata = %+v", got)
	}

	partial := sqlcdb.UpsertInstrumentFundamentalsParams{
		InstrumentID: instrumentID,
		Source:       "YFINANCE",
		FetchedAt:    "2026-12-20T03:00:00Z",
	}
	if _, err := q.UpsertInstrumentFundamentals(ctx, partial); err != nil {
		t.Fatalf("partial upsert fundamentals: %v", err)
	}
	got, err = q.GetInstrumentFundamentals(ctx, instrumentID)
	if err != nil {
		t.Fatalf("get fundamentals after partial upsert: %v", err)
	}
	if got.PeTrailingE4.Valid || got.MarketCapMinor.Valid || got.Sector.Valid || got.NextEarningsDate.Valid {
		t.Errorf("partial upsert did not clear nullable fields: %+v", got)
	}
	if got.FetchedAt != "2026-12-20T03:00:00Z" || got.Source != "YFINANCE" {
		t.Errorf("partial upsert metadata = %+v", got)
	}

	if _, err := q.UpsertInstrumentFundamentals(ctx, full); err != nil {
		t.Fatalf("restore full fundamentals: %v", err)
	}
	e.assertContains(e.mustGet("/instruments?search=FUNDE2E"), "FUNDE2E")

	e.assertContains(e.mustPostForm("/instruments/"+id(instrumentID)+"/delete", nil), "Instrument deleted")
	if n := e.scalar("SELECT COUNT(*) FROM instrument_fundamentals WHERE instrument_id = ?", instrumentID); n != 0 {
		t.Errorf("fundamentals rows after instrument delete = %d, want 0", n)
	}
	if n := e.scalar("SELECT COUNT(*) FROM instruments WHERE id = ?", instrumentID); n != 0 {
		t.Errorf("instrument rows after delete = %d, want 0", n)
	}
	e.assertNotContains(e.mustGet("/instruments"), "FUNDE2E")
}

func TestPositionDetailFundamentalsCard(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	q := e.mgr.Queries()

	empty := e.mustGet("/investments/positions/1?as_of=" + asOf)
	e.assertContains(empty, "Key Metrics &amp; Valuation")
	e.assertContains(empty, "Trailing P/E")
	e.assertContains(empty, "-")
	e.assertNotContains(empty, "Fundamentals as of")

	equity := sqlcdb.UpsertInstrumentFundamentalsParams{
		InstrumentID:      1,
		PeTrailingE4:      sql.NullInt64{Int64: 215000, Valid: true},
		PeForwardE4:       sql.NullInt64{Int64: 189000, Valid: true},
		PbRatioE4:         sql.NullInt64{Int64: 42000, Valid: true},
		DividendYieldBps:  sql.NullInt64{Int64: 185, Valid: true},
		MarketCapMinor:    sql.NullInt64{Int64: 98765432100, Valid: true},
		MarketCapCurrency: sql.NullString{String: "USD", Valid: true},
		Week52LowMicros:   sql.NullInt64{Int64: 50000000, Valid: true},
		Week52HighMicros:  sql.NullInt64{Int64: 100000000, Valid: true},
		BetaE4:            sql.NullInt64{Int64: 11200, Valid: true},
		Sector:            sql.NullString{String: "Technology", Valid: true},
		Industry:          sql.NullString{String: "Software", Valid: true},
		NextEarningsDate:  sql.NullString{String: "2026-12-31", Valid: true},
		Source:            "YFINANCE",
		FetchedAt:         "2026-12-19T00:00:00Z",
	}
	if _, err := q.UpsertInstrumentFundamentals(ctx, equity); err != nil {
		t.Fatalf("upsert equity fundamentals: %v", err)
	}
	equityPage := e.mustGet("/investments/positions/1?as_of=" + asOf)
	for _, want := range []string{
		"Key Metrics &amp; Valuation",
		"Trailing P/E", "21.50",
		"Forward P/E", "18.90",
		"P/B", "4.20",
		"Dividend Yield", "1.85%",
		"Market Cap", "987 654 321.00 USD",
		"Beta", "1.12",
		"Sector", "Technology",
		"Industry", "Software",
		"Next Earnings Date", "2026-12-31",
		"52W Low–High", "50.00 PLN", "100.00 PLN",
		`class="fundamentals-range-marker" style="left: 30.00%;"`,
		"Fundamentals as of 2026-12-19",
	} {
		e.assertContains(equityPage, want)
	}
	e.assertNotContains(equityPage, "Expense Ratio (TER)")

	fund := sqlcdb.UpsertInstrumentFundamentalsParams{
		InstrumentID:      2,
		DividendYieldBps:  sql.NullInt64{Int64: 185, Valid: true},
		MarketCapMinor:    sql.NullInt64{Int64: 12345678900, Valid: true},
		MarketCapCurrency: sql.NullString{String: "EUR", Valid: true},
		ExpenseRatioBps:   sql.NullInt64{Int64: 25, Valid: true},
		Category:          sql.NullString{String: "Large Blend", Valid: true},
		Source:            "YFINANCE",
		FetchedAt:         "2026-12-19T00:00:00Z",
	}
	if _, err := q.UpsertInstrumentFundamentals(ctx, fund); err != nil {
		t.Fatalf("upsert fund fundamentals: %v", err)
	}
	fundPage := e.mustGet("/investments/positions/2?as_of=" + asOf)
	for _, want := range []string{
		"Key Metrics &amp; Valuation",
		"Expense Ratio (TER)", "0.25%",
		"Dividend/Distribution Yield", "1.85%",
		"Category", "Large Blend",
		"Market Cap / AUM", "123 456 789.00 EUR",
		"52W Low–High",
		"Fundamentals as of 2026-12-19",
	} {
		e.assertContains(fundPage, want)
	}
	e.assertNotContains(fundPage, "Trailing P/E")

	partial := sqlcdb.UpsertInstrumentFundamentalsParams{
		InstrumentID: 4,
		Sector:       sql.NullString{String: "Technology", Valid: true},
		Source:       "YFINANCE",
		FetchedAt:    "2026-12-20T03:00:00Z",
	}
	if _, err := q.UpsertInstrumentFundamentals(ctx, partial); err != nil {
		t.Fatalf("upsert partial fundamentals: %v", err)
	}
	partialPage := e.mustGet("/investments/positions/4?as_of=" + asOf)
	for _, want := range []string{
		"Key Metrics &amp; Valuation",
		"Technology",
		"-",
		"Fundamentals as of 2026-12-20",
	} {
		e.assertContains(partialPage, want)
	}

	e.mustPostForm("/settings/market-data", url.Values{
		"ui_language":          {"pl"},
		"market_data_provider": {"yfinance"},
		"reporting_currency":   {"PLN"},
		"stooq_base_url":       {"https://stooq.com/q/d/l/?s={symbol}&i=d"},
	})
	plPage := e.mustGet("/investments/positions/1?as_of=" + asOf)
	for _, want := range []string{
		"Kluczowe wskaźniki i wycena",
		"C/Z (trailing)",
		"Stopa dywidendy",
		"Kapitalizacja rynkowa",
		"Sektor",
		"Branża",
		"Zakres 52 tygodni",
		"Dane fundamentalne na 2026-12-19",
	} {
		e.assertContains(plPage, want)
	}
	e.assertNotContains(plPage, "Key Metrics &amp; Valuation")
}
