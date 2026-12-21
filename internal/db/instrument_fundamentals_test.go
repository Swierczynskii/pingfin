package db

import (
	"context"
	"database/sql"
	"testing"

	"pingfin/internal/db/sqlcdb"
)

func newTestInstrument(t *testing.T, q *sqlcdb.Queries, ticker string) int64 {
	t.Helper()
	inst, err := CreateInstrument(context.Background(), q, InstrumentInput{
		ExchangeMIC:       "XNAS",
		Ticker:            ticker,
		Name:              ticker + " Inc.",
		AssetClass:        "EQUITY",
		Currency:          "USD",
		PreferredProvider: "AUTO",
	})
	if err != nil {
		t.Fatalf("CreateInstrument(%s): %v", ticker, err)
	}
	return inst.ID
}

func TestInstrumentFundamentalsAutoMigrates(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	handle := mgr.DB()
	if _, err := handle.ExecContext(ctx, "DROP TABLE instrument_fundamentals"); err != nil {
		t.Fatalf("drop table: %v", err)
	}
	if _, err := handle.ExecContext(ctx, "PRAGMA user_version = 2"); err != nil {
		t.Fatalf("set user_version: %v", err)
	}
	var before int
	if err := handle.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='instrument_fundamentals'").Scan(&before); err != nil || before != 0 {
		t.Fatalf("table present before migration (n=%d err=%v)", before, err)
	}

	report, err := ApplySchema(ctx, handle)
	if err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	if !report.Applied {
		t.Error("expected Applied=true when instrument_fundamentals is missing")
	}
	if v := userVersionOf(t, handle); v != SchemaUserVersion {
		t.Errorf("user_version = %d, want %d", v, SchemaUserVersion)
	}
	want := map[string]string{
		"instrument_id":       "INTEGER",
		"pe_trailing_e4":      "INTEGER",
		"pe_forward_e4":       "INTEGER",
		"pb_ratio_e4":         "INTEGER",
		"dividend_yield_bps":  "INTEGER",
		"market_cap_minor":    "INTEGER",
		"market_cap_currency": "TEXT",
		"week52_low_micros":   "INTEGER",
		"week52_high_micros":  "INTEGER",
		"beta_e4":             "INTEGER",
		"expense_ratio_bps":   "INTEGER",
		"sector":              "TEXT",
		"industry":            "TEXT",
		"category":            "TEXT",
		"next_earnings_date":  "TEXT",
		"source":              "TEXT",
		"fetched_at":          "TEXT",
	}
	rows, err := handle.QueryContext(ctx, "PRAGMA table_info(instrument_fundamentals)")
	if err != nil {
		t.Fatalf("table_info: %v", err)
	}
	defer func() { _ = rows.Close() }()
	got := map[string]string{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			t.Fatalf("scan table_info: %v", err)
		}
		got[name] = typ
	}
	if len(got) != len(want) {
		t.Errorf("columns = %d, want %d (%v)", len(got), len(want), got)
	}
	for name, typ := range want {
		if got[name] != typ {
			t.Errorf("column %s type = %q, want %q", name, got[name], typ)
		}
	}
}

func TestInstrumentFundamentalsUpsertGetList(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	q := mgr.Queries()
	first := newTestInstrument(t, q, "FUND1")
	second := newTestInstrument(t, q, "FUND2")

	full := sqlcdb.UpsertInstrumentFundamentalsParams{
		InstrumentID:      first,
		PeTrailingE4:      sql.NullInt64{Int64: 125000, Valid: true},
		PeForwardE4:       sql.NullInt64{Int64: 110000, Valid: true},
		PbRatioE4:         sql.NullInt64{Int64: 32000, Valid: true},
		DividendYieldBps:  sql.NullInt64{Int64: 340, Valid: true},
		MarketCapMinor:    sql.NullInt64{Int64: 12345678900, Valid: true},
		MarketCapCurrency: sql.NullString{String: "USD", Valid: true},
		Week52LowMicros:   sql.NullInt64{Int64: 10000000, Valid: true},
		Week52HighMicros:  sql.NullInt64{Int64: 20000000, Valid: true},
		BetaE4:            sql.NullInt64{Int64: 12500, Valid: true},
		Sector:            sql.NullString{String: "Technology", Valid: true},
		Industry:          sql.NullString{String: "Software", Valid: true},
		Source:            "YFINANCE",
		FetchedAt:         "2026-12-19T00:00:00Z",
	}
	if _, err := q.UpsertInstrumentFundamentals(ctx, full); err != nil {
		t.Fatalf("upsert full: %v", err)
	}

	got, err := q.GetInstrumentFundamentals(ctx, first)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.PeTrailingE4.Int64 != 125000 || !got.PeTrailingE4.Valid {
		t.Errorf("pe_trailing_e4 = %+v", got.PeTrailingE4)
	}
	if got.MarketCapCurrency.String != "USD" || !got.MarketCapCurrency.Valid {
		t.Errorf("market_cap_currency = %+v", got.MarketCapCurrency)
	}
	if got.Sector.String != "Technology" || got.Source != "YFINANCE" || got.FetchedAt != "2026-12-19T00:00:00Z" {
		t.Errorf("row = %+v", got)
	}
	if got.ExpenseRatioBps.Valid || got.Category.Valid || got.NextEarningsDate.Valid {
		t.Errorf("unset fields should be NULL: %+v", got)
	}

	partial := sqlcdb.UpsertInstrumentFundamentalsParams{
		InstrumentID: first,
		Source:       "YFINANCE",
		FetchedAt:    "2026-12-20T00:00:00Z",
	}
	if _, err := q.UpsertInstrumentFundamentals(ctx, partial); err != nil {
		t.Fatalf("upsert partial: %v", err)
	}
	got, err = q.GetInstrumentFundamentals(ctx, first)
	if err != nil {
		t.Fatalf("get after partial: %v", err)
	}
	if got.PeTrailingE4.Valid || got.MarketCapMinor.Valid || got.Sector.Valid {
		t.Errorf("partial upsert should clear nullable fields: %+v", got)
	}
	if got.FetchedAt != "2026-12-20T00:00:00Z" || got.Source != "YFINANCE" {
		t.Errorf("partial upsert metadata = %+v", got)
	}

	secondRow := sqlcdb.UpsertInstrumentFundamentalsParams{
		InstrumentID: second,
		Sector:       sql.NullString{String: "Financials", Valid: true},
		Source:       "YFINANCE",
		FetchedAt:    "2026-12-19T00:00:00Z",
	}
	if _, err := q.UpsertInstrumentFundamentals(ctx, secondRow); err != nil {
		t.Fatalf("upsert second: %v", err)
	}
	all, err := q.ListInstrumentFundamentals(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(all) != 2 || all[0].InstrumentID != first || all[1].InstrumentID != second {
		t.Fatalf("list = %+v", all)
	}
	if all[1].Sector.String != "Financials" {
		t.Errorf("second sector = %+v", all[1].Sector)
	}
}

func TestInstrumentFundamentalsCascadeDelete(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	q := mgr.Queries()
	id := newTestInstrument(t, q, "FUNDDEL")
	params := sqlcdb.UpsertInstrumentFundamentalsParams{
		InstrumentID: id,
		Source:       "YFINANCE",
		FetchedAt:    "2026-12-19T00:00:00Z",
	}
	if _, err := q.UpsertInstrumentFundamentals(ctx, params); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := DeleteInstrument(ctx, q, id); err != nil {
		t.Fatalf("delete instrument: %v", err)
	}
	if _, err := q.GetInstrumentFundamentals(ctx, id); err != sql.ErrNoRows {
		t.Fatalf("get after cascade = %v, want sql.ErrNoRows", err)
	}
}
