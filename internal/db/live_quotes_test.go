package db

import (
	"context"
	"errors"
	"testing"
)

func ptrInt64(v int64) *int64 { return &v }

func TestLiveQuotesSchemaAutoMigratesExistingDB(t *testing.T) {
	ctx := context.Background()
	mgr, path := newTestManager(t)
	inst := mustInstrument(t, ctx, mgr, InstrumentInput{
		ExchangeMIC: "XNYS", Ticker: "AAPL", Name: "Apple Inc.",
		AssetClass: "EQUITY", Currency: "USD", PreferredProvider: "AUTO",
	})
	for _, stmt := range []string{
		"DROP TABLE live_quotes",
		"PRAGMA user_version = 2",
	} {
		if _, err := mgr.DB().ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := mgr.Close(); err != nil {
		t.Fatal(err)
	}

	mgr2, report, err := OpenInitialized(path)
	if err != nil {
		t.Fatalf("OpenInitialized old db: %v", err)
	}
	defer func() { _ = mgr2.Close() }()
	if !report.Applied {
		t.Fatal("expected ApplySchema to apply live_quotes to an existing DB")
	}
	if got := userVersionOf(t, mgr2.DB()); got != SchemaUserVersion {
		t.Fatalf("user_version = %d, want %d", got, SchemaUserVersion)
	}
	got, err := GetInstrument(ctx, mgr2.Queries(), inst.ID)
	if err != nil || got == nil || got.Ticker != "AAPL" {
		t.Fatalf("existing instrument after migration = %+v err=%v", got, err)
	}
	if _, err := WriteLiveQuotes(ctx, mgr2, []LiveQuoteInput{{
		InstrumentID: inst.ID, PriceMicros: 2_345_000, PrevCloseMicros: ptrInt64(2_300_000),
		Currency: "USD", Source: "YFINANCE",
		QuotedAt: "2026-12-18T15:30:00Z", FetchedAt: "2026-12-18T15:30:05Z",
	}}); err != nil {
		t.Fatalf("write live quote after migration: %v", err)
	}
}

func TestLiveQuotesUpsertListAndDeleteStale(t *testing.T) {
	ctx := context.Background()
	mgr, _ := newTestManager(t)
	aapl := mustInstrument(t, ctx, mgr, InstrumentInput{
		ExchangeMIC: "XNYS", Ticker: "AAPL", Name: "Apple Inc.",
		AssetClass: "EQUITY", Currency: "USD", PreferredProvider: "AUTO",
	})
	pkn := mustInstrument(t, ctx, mgr, InstrumentInput{
		ExchangeMIC: "XWAR", Ticker: "PKN", Name: "PKN Orlen",
		AssetClass: "EQUITY", Currency: "PLN", PreferredProvider: "AUTO",
	})

	genBefore := mgr.WriteGeneration()
	written, err := WriteLiveQuotes(ctx, mgr, []LiveQuoteInput{
		{
			InstrumentID: pkn.ID, PriceMicros: 6_100_000, Currency: "pln", Source: "yfinance",
			QuotedAt: "2026-12-18T14:00:00Z", FetchedAt: "2026-12-18T14:00:05Z",
		},
		{
			InstrumentID: aapl.ID, PriceMicros: 2_345_000, PrevCloseMicros: ptrInt64(2_300_000),
			Currency: "USD", Source: "YFINANCE",
			QuotedAt: "2026-12-18T15:30:00Z", FetchedAt: "2026-12-18T15:30:05Z",
		},
	})
	if err != nil {
		t.Fatalf("WriteLiveQuotes: %v", err)
	}
	if written != 2 {
		t.Fatalf("written = %d, want 2", written)
	}
	if got := mgr.WriteGeneration(); got != genBefore+1 {
		t.Errorf("WriteGeneration = %d, want %d", got, genBefore+1)
	}

	rows, err := mgr.ReadQueries().ListLiveQuotes(ctx)
	if err != nil {
		t.Fatalf("ListLiveQuotes: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	if rows[0].InstrumentTicker != "AAPL" || rows[1].InstrumentTicker != "PKN" {
		t.Fatalf("order = %q, %q", rows[0].InstrumentTicker, rows[1].InstrumentTicker)
	}
	if rows[0].PriceMicros != 2_345_000 || !rows[0].PrevCloseMicros.Valid || rows[0].PrevCloseMicros.Int64 != 2_300_000 {
		t.Errorf("AAPL row = %+v", rows[0])
	}
	if rows[0].InstrumentMic != "XNYS" || rows[0].Currency != "USD" || rows[0].Source != "YFINANCE" {
		t.Errorf("AAPL row metadata = %+v", rows[0])
	}
	if rows[1].PrevCloseMicros.Valid || rows[1].Currency != "PLN" || rows[1].Source != "YFINANCE" {
		t.Errorf("PKN row = %+v", rows[1])
	}

	genBefore = mgr.WriteGeneration()
	if _, err := WriteLiveQuotes(ctx, mgr, []LiveQuoteInput{{
		InstrumentID: aapl.ID, PriceMicros: 2_360_000, PrevCloseMicros: ptrInt64(2_350_000),
		Currency: "USD", Source: "YFINANCE",
		QuotedAt: "2026-12-18T15:31:00Z", FetchedAt: "2026-12-18T15:31:05Z",
	}}); err != nil {
		t.Fatalf("upsert conflict: %v", err)
	}
	if got := mgr.WriteGeneration(); got != genBefore+1 {
		t.Errorf("WriteGeneration after upsert = %d, want %d", got, genBefore+1)
	}
	rows, err = mgr.Queries().ListLiveQuotes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows after upsert = %d, want 2", len(rows))
	}
	if rows[0].PriceMicros != 2_360_000 || rows[0].Source != "YFINANCE" || rows[0].QuotedAt != "2026-12-18T15:31:00Z" {
		t.Errorf("updated AAPL row = %+v", rows[0])
	}

	if err := mgr.Queries().DeleteStaleLiveQuotes(ctx, "2026-12-18T15:00:00Z"); err != nil {
		t.Fatalf("DeleteStaleLiveQuotes: %v", err)
	}
	rows, err = mgr.Queries().ListLiveQuotes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].InstrumentID != aapl.ID {
		t.Fatalf("rows after stale delete = %+v", rows)
	}
}

func TestWriteLiveQuotesValidationAndAtomicity(t *testing.T) {
	ctx := context.Background()
	mgr, _ := newTestManager(t)
	inst := mustInstrument(t, ctx, mgr, InstrumentInput{
		ExchangeMIC: "XNYS", Ticker: "MSFT", Name: "Microsoft Corp.",
		AssetClass: "EQUITY", Currency: "USD", PreferredProvider: "AUTO",
	})
	base := LiveQuoteInput{
		InstrumentID: inst.ID, PriceMicros: 4_200_000, Currency: "USD", Source: "YFINANCE",
		QuotedAt: "2026-12-18T15:30:00Z", FetchedAt: "2026-12-18T15:30:05Z",
	}

	if _, err := WriteLiveQuotes(ctx, nil, []LiveQuoteInput{base}); err == nil {
		t.Error("nil manager must fail")
	}
	if n, err := WriteLiveQuotes(ctx, mgr, nil); err != nil || n != 0 {
		t.Errorf("empty batch = %d, %v; want 0, nil", n, err)
	}

	cases := []struct {
		name string
		mod  func(*LiveQuoteInput)
	}{
		{"instrument_id", func(q *LiveQuoteInput) { q.InstrumentID = 0 }},
		{"price", func(q *LiveQuoteInput) { q.PriceMicros = 0 }},
		{"prev_close", func(q *LiveQuoteInput) { q.PrevCloseMicros = ptrInt64(0) }},
		{"currency", func(q *LiveQuoteInput) { q.Currency = "US" }},
		{"source", func(q *LiveQuoteInput) { q.Source = "MANUAL" }},
		{"quoted_at", func(q *LiveQuoteInput) { q.QuotedAt = "  " }},
		{"fetched_at", func(q *LiveQuoteInput) { q.FetchedAt = "" }},
	}
	for _, tc := range cases {
		q := base
		tc.mod(&q)
		if _, err := WriteLiveQuotes(ctx, mgr, []LiveQuoteInput{q}); !errors.Is(err, ErrValidation) {
			t.Errorf("%s: err = %v, want ErrValidation", tc.name, err)
		}
	}

	bad := base
	bad.InstrumentID = 999999
	if _, err := WriteLiveQuotes(ctx, mgr, []LiveQuoteInput{base, bad}); err == nil {
		t.Fatal("expected FK failure for unknown instrument")
	}
	rows, err := mgr.Queries().ListLiveQuotes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("rolled-back batch left %d rows, want 0", len(rows))
	}
}
