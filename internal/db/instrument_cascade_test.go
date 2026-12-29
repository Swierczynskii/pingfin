package db

import (
	"context"
	"errors"
	"testing"
)

func mustSeedInstrumentDependents(t *testing.T, ctx context.Context, mgr *DBManager, instID, accountID int64, label string) {
	t.Helper()
	if _, err := CreateTransaction(ctx, mgr.Queries(), TransactionInput{
		AccountID: accountID, InstrumentID: &instID, TxType: "BUY", TradeDate: "2026-02-01",
		Quantity: decimalDec("10"), Price: decimalDec("100.00"), GrossAmount: decimalDec("1000.00"),
		Currency: "PLN", Notes: label,
	}); err != nil {
		t.Fatalf("seed instrument transaction %s: %v", label, err)
	}
	if _, err := CreateManualPrice(ctx, mgr.Queries(), ManualPriceInput{
		InstrumentID: instID, PriceDate: "2026-02-01", Price: decimalDec("101.50"),
		Currency: "PLN", Notes: label,
	}); err != nil {
		t.Fatalf("seed instrument manual price %s: %v", label, err)
	}
	stmts := []string{
		`INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source) VALUES (?, '2026-02-01', 101500000, 'PLN', 'YFINANCE')`,
		`INSERT INTO market_dividends (instrument_id, ex_date, amount_micros, currency, source) VALUES (?, '2026-02-02', 250000, 'PLN', 'YFINANCE')`,
		`INSERT INTO market_splits (instrument_id, split_date, ratio_e6, source) VALUES (?, '2026-02-03', 2000000, 'YFINANCE')`,
		`INSERT INTO live_quotes (instrument_id, price_micros, currency, source, quoted_at, fetched_at) VALUES (?, 102000000, 'PLN', 'YFINANCE', '2026-02-04T10:00:00Z', '2026-02-04T10:00:01Z')`,
		`INSERT INTO instrument_fundamentals (instrument_id, source, fetched_at) VALUES (?, 'YFINANCE', '2026-02-04T10:00:00Z')`,
	}
	for _, stmt := range stmts {
		if _, err := mgr.DB().ExecContext(ctx, stmt, instID); err != nil {
			t.Fatalf("seed instrument dependent %s: %v", label, err)
		}
	}
}

var instrumentDependentTables = []string{
	"transactions", "manual_prices", "market_prices", "market_dividends",
	"market_splits", "live_quotes", "instrument_fundamentals",
}

func TestDeleteInstrumentNonCascadeRefusesWithTransactions(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	acc := mustAccount(t, ctx, mgr, AccountInput{Name: "Inst Tx Account", Broker: "B", AccountType: "BROKERAGE", Currency: "PLN"})
	inst := mustInstrument(t, ctx, mgr, InstrumentInput{ExchangeMIC: "XWAR", Ticker: "CDR", Name: "CD Projekt", AssetClass: "EQUITY", Currency: "PLN"})
	if _, err := CreateTransaction(ctx, mgr.Queries(), TransactionInput{
		AccountID: acc.ID, InstrumentID: &inst.ID, TxType: "BUY", TradeDate: "2026-02-01",
		Quantity: decimalDec("1"), Price: decimalDec("100.00"), GrossAmount: decimalDec("100.00"), Currency: "PLN",
	}); err != nil {
		t.Fatalf("seed transaction: %v", err)
	}
	if err := DeleteInstrument(ctx, mgr.Queries(), inst.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("non-cascade delete err = %v, want ErrConflict", err)
	}
	if got, err := GetInstrument(ctx, mgr.Queries(), inst.ID); err != nil || got == nil {
		t.Fatalf("instrument should remain: got=%v err=%v", got, err)
	}

	mpOnly := mustInstrument(t, ctx, mgr, InstrumentInput{ExchangeMIC: "XWAR", Ticker: "MPX", Name: "Manual Only", AssetClass: "EQUITY", Currency: "PLN"})
	if _, err := CreateManualPrice(ctx, mgr.Queries(), ManualPriceInput{
		InstrumentID: mpOnly.ID, PriceDate: "2026-02-01", Price: decimalDec("50.00"), Currency: "PLN",
	}); err != nil {
		t.Fatalf("seed manual price: %v", err)
	}
	if err := DeleteInstrument(ctx, mgr.Queries(), mpOnly.ID); err != nil {
		t.Fatalf("non-cascade delete with only cascading dependents: %v", err)
	}
	if n := countQuery(t, ctx, mgr, "SELECT COUNT(*) FROM manual_prices WHERE instrument_id = ?", mpOnly.ID); n != 0 {
		t.Errorf("manual_prices after direct delete = %d, want 0", n)
	}
}

func TestDeleteInstrumentCascadeRemovesInstrumentAndAllDependentsAtomically(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	acc := mustAccount(t, ctx, mgr, AccountInput{Name: "Cascade Inst Account", Broker: "B", AccountType: "BROKERAGE", Currency: "PLN"})
	target := mustInstrument(t, ctx, mgr, InstrumentInput{ExchangeMIC: "XWAR", Ticker: "CDR", Name: "CD Projekt", AssetClass: "EQUITY", Currency: "PLN"})
	other := mustInstrument(t, ctx, mgr, InstrumentInput{ExchangeMIC: "XWAR", Ticker: "KTY", Name: "Kety", AssetClass: "EQUITY", Currency: "PLN"})
	mustSeedInstrumentDependents(t, ctx, mgr, target.ID, acc.ID, "target")
	mustSeedInstrumentDependents(t, ctx, mgr, other.ID, acc.ID, "other")

	counts, err := GetInstrumentDependentCounts(ctx, mgr.Queries(), target.ID)
	if err != nil {
		t.Fatalf("GetInstrumentDependentCounts: %v", err)
	}
	if counts.Transactions != 1 || counts.ManualPrices != 1 {
		t.Fatalf("dependent counts = %+v, want 1 transaction and 1 manual price", counts)
	}

	if err := DeleteInstrumentCascade(ctx, mgr, target.ID); err != nil {
		t.Fatalf("DeleteInstrumentCascade: %v", err)
	}
	if got, err := GetInstrument(ctx, mgr.Queries(), target.ID); err != nil || got != nil {
		t.Fatalf("target instrument after cascade = %v err=%v", got, err)
	}
	for _, table := range instrumentDependentTables {
		if n := countQuery(t, ctx, mgr, "SELECT COUNT(*) FROM "+table+" WHERE instrument_id = ?", target.ID); n != 0 {
			t.Errorf("%s rows for target after cascade = %d, want 0", table, n)
		}
	}

	if got, err := GetInstrument(ctx, mgr.Queries(), other.ID); err != nil || got == nil {
		t.Fatalf("other instrument after cascade = %v err=%v", got, err)
	}
	for _, table := range instrumentDependentTables {
		if n := countQuery(t, ctx, mgr, "SELECT COUNT(*) FROM "+table+" WHERE instrument_id = ?", other.ID); n != 1 {
			t.Errorf("%s rows for other after cascade = %d, want 1", table, n)
		}
	}

	if err := DeleteInstrumentCascade(ctx, mgr, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cascade missing instrument err = %v, want ErrNotFound", err)
	}
}

func TestDeleteInstrumentCascadeRollsBackOnFailure(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()
	acc := mustAccount(t, ctx, mgr, AccountInput{Name: "Rollback Inst Account", Broker: "B", AccountType: "BROKERAGE", Currency: "PLN"})
	inst := mustInstrument(t, ctx, mgr, InstrumentInput{ExchangeMIC: "XWAR", Ticker: "RBK", Name: "Rollback", AssetClass: "EQUITY", Currency: "PLN"})
	mustSeedInstrumentDependents(t, ctx, mgr, inst.ID, acc.ID, "rollback")
	if _, err := mgr.DB().ExecContext(ctx, `CREATE TRIGGER block_instrument_delete BEFORE DELETE ON instruments BEGIN SELECT RAISE(ABORT, 'delete blocked'); END`); err != nil {
		t.Fatalf("create blocking trigger: %v", err)
	}

	if err := DeleteInstrumentCascade(ctx, mgr, inst.ID); err == nil {
		t.Fatal("cascade with blocking trigger succeeded, want error")
	}
	if got, err := GetInstrument(ctx, mgr.Queries(), inst.ID); err != nil || got == nil {
		t.Fatalf("instrument after failed cascade = %v err=%v", got, err)
	}
	for _, table := range instrumentDependentTables {
		if n := countQuery(t, ctx, mgr, "SELECT COUNT(*) FROM "+table+" WHERE instrument_id = ?", inst.ID); n != 1 {
			t.Errorf("%s rows after failed cascade = %d, want 1", table, n)
		}
	}

	if _, err := mgr.DB().ExecContext(ctx, `DROP TRIGGER block_instrument_delete`); err != nil {
		t.Fatalf("drop blocking trigger: %v", err)
	}
	if err := DeleteInstrumentCascade(ctx, mgr, inst.ID); err != nil {
		t.Fatalf("cascade after removing trigger: %v", err)
	}
	if got, err := GetInstrument(ctx, mgr.Queries(), inst.ID); err != nil || got != nil {
		t.Fatalf("instrument after retried cascade = %v err=%v", got, err)
	}
}
