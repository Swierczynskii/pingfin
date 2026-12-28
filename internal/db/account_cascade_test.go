package db

import (
	"context"
	"errors"
	"testing"
)

func mustSeedBondLot(t *testing.T, ctx context.Context, mgr *DBManager, accountID int64, code string) int64 {
	t.Helper()
	res, err := mgr.DB().ExecContext(ctx, `
		INSERT INTO bond_purchases (account_id, emission_code, series_type, purchase_date, quantity, first_period_rate_bps, early_redemption_fee_minor)
		VALUES (?, ?, 'TOS', '2026-01-10', 10, 500, 100)`, accountID, code)
	if err != nil {
		t.Fatalf("seed bond purchase %s: %v", code, err)
	}
	lotID, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("bond lot id: %v", err)
	}
	if _, err := mgr.DB().ExecContext(ctx, `
		INSERT INTO bond_redemptions (lot_id, redemption_date, redemption_type, quantity)
		VALUES (?, '2026-06-10', 'EARLY', 2)`, lotID); err != nil {
		t.Fatalf("seed bond redemption: %v", err)
	}
	if _, err := mgr.DB().ExecContext(ctx, `
		INSERT INTO bond_period_rates (lot_id, period_no, rate_bps)
		VALUES (?, 2, 600)`, lotID); err != nil {
		t.Fatalf("seed bond rate: %v", err)
	}
	return lotID
}

func mustSeedAccountDependents(t *testing.T, ctx context.Context, mgr *DBManager, accountID int64, label string) {
	t.Helper()
	if _, err := CreateTransaction(ctx, mgr.Queries(), TransactionInput{
		AccountID: accountID, TxType: "DEPOSIT", TradeDate: "2026-02-01",
		GrossAmount: decimalDec("100.00"), Currency: "PLN", Notes: label,
	}); err != nil {
		t.Fatalf("seed transaction %s: %v", label, err)
	}
	if _, err := CreateCashBalance(ctx, mgr.Queries(), CashBalanceInput{
		AccountID: accountID, AsOfDate: "2026-02-28", Currency: "PLN",
		Balance: decimalDec("100.00"), Notes: label,
	}); err != nil {
		t.Fatalf("seed cash balance %s: %v", label, err)
	}
	mustSeedBondLot(t, ctx, mgr, accountID, "TOS2626"+label)
}

func countQuery(t *testing.T, ctx context.Context, mgr *DBManager, query string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := mgr.DB().QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

func TestDeleteAccountNonCascadeRefusesEachDependentType(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()

	txAcc := mustAccount(t, ctx, mgr, AccountInput{Name: "TxOnly", Broker: "B", AccountType: "BROKERAGE", Currency: "PLN"})
	if _, err := CreateTransaction(ctx, mgr.Queries(), TransactionInput{
		AccountID: txAcc.ID, TxType: "DEPOSIT", TradeDate: "2026-02-01",
		GrossAmount: decimalDec("10.00"), Currency: "PLN",
	}); err != nil {
		t.Fatalf("seed tx dependent: %v", err)
	}
	cbAcc := mustAccount(t, ctx, mgr, AccountInput{Name: "CashOnly", Broker: "B", AccountType: "CASH", Currency: "PLN"})
	if _, err := CreateCashBalance(ctx, mgr.Queries(), CashBalanceInput{
		AccountID: cbAcc.ID, AsOfDate: "2026-02-01", Currency: "PLN", Balance: decimalDec("20.00"),
	}); err != nil {
		t.Fatalf("seed cash dependent: %v", err)
	}
	bondAcc := mustAccount(t, ctx, mgr, AccountInput{Name: "BondOnly", Broker: "B", AccountType: "BOND", Currency: "PLN"})
	mustSeedBondLot(t, ctx, mgr, bondAcc.ID, "TOS2611")

	for _, acc := range []*Account{txAcc, cbAcc, bondAcc} {
		if err := DeleteAccount(ctx, mgr.Queries(), acc.ID); !errors.Is(err, ErrConflict) {
			t.Fatalf("non-cascade delete %s err = %v, want ErrConflict", acc.Name, err)
		}
		got, err := GetAccount(ctx, mgr.Queries(), acc.ID)
		if err != nil || got == nil {
			t.Fatalf("account %s should remain: got=%v err=%v", acc.Name, got, err)
		}
	}
}

func TestDeleteAccountCascadeRemovesAccountAndAllDependentsAtomically(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()

	target := mustAccount(t, ctx, mgr, AccountInput{Name: "Cascade Target", Broker: "B", AccountType: "BROKERAGE", Currency: "PLN"})
	mustSeedAccountDependents(t, ctx, mgr, target.ID, "A")
	var targetLot int64
	if err := mgr.DB().QueryRowContext(ctx, "SELECT id FROM bond_purchases WHERE account_id = ?", target.ID).Scan(&targetLot); err != nil {
		t.Fatalf("target bond lot: %v", err)
	}

	other := mustAccount(t, ctx, mgr, AccountInput{Name: "Other Account", Broker: "B", AccountType: "BROKERAGE", Currency: "PLN"})
	mustSeedAccountDependents(t, ctx, mgr, other.ID, "B")

	if err := DeleteAccountCascade(ctx, mgr, target.ID); err != nil {
		t.Fatalf("DeleteAccountCascade: %v", err)
	}

	if got, err := GetAccount(ctx, mgr.Queries(), target.ID); err != nil || got != nil {
		t.Fatalf("target account after cascade = %v err=%v", got, err)
	}
	for _, table := range []string{"transactions", "cash_balances", "bond_purchases"} {
		if n := countQuery(t, ctx, mgr, "SELECT COUNT(*) FROM "+table+" WHERE account_id = ?", target.ID); n != 0 {
			t.Errorf("%s rows for target after cascade = %d, want 0", table, n)
		}
	}
	if n := countQuery(t, ctx, mgr, "SELECT COUNT(*) FROM bond_redemptions WHERE lot_id = ?", targetLot); n != 0 {
		t.Errorf("bond_redemptions for target lot = %d, want 0", n)
	}
	if n := countQuery(t, ctx, mgr, "SELECT COUNT(*) FROM bond_period_rates WHERE lot_id = ?", targetLot); n != 0 {
		t.Errorf("bond_period_rates for target lot = %d, want 0", n)
	}

	if got, err := GetAccount(ctx, mgr.Queries(), other.ID); err != nil || got == nil {
		t.Fatalf("other account after cascade = %v err=%v", got, err)
	}
	for _, table := range []string{"transactions", "cash_balances", "bond_purchases"} {
		if n := countQuery(t, ctx, mgr, "SELECT COUNT(*) FROM "+table+" WHERE account_id = ?", other.ID); n != 1 {
			t.Errorf("%s rows for other after cascade = %d, want 1", table, n)
		}
	}

	if err := DeleteAccountCascade(ctx, mgr, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cascade missing account err = %v, want ErrNotFound", err)
	}
}

func TestDeleteAccountCascadeRollsBackOnFailure(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()

	acc := mustAccount(t, ctx, mgr, AccountInput{Name: "Rollback Target", Broker: "B", AccountType: "BROKERAGE", Currency: "PLN"})
	mustSeedAccountDependents(t, ctx, mgr, acc.ID, "C")
	var lotID int64
	if err := mgr.DB().QueryRowContext(ctx, "SELECT id FROM bond_purchases WHERE account_id = ?", acc.ID).Scan(&lotID); err != nil {
		t.Fatalf("rollback bond lot: %v", err)
	}
	if _, err := mgr.DB().ExecContext(ctx, `CREATE TRIGGER block_account_delete BEFORE DELETE ON accounts BEGIN SELECT RAISE(ABORT, 'delete blocked'); END`); err != nil {
		t.Fatalf("create blocking trigger: %v", err)
	}

	err := DeleteAccountCascade(ctx, mgr, acc.ID)
	if err == nil {
		t.Fatal("cascade with blocking trigger succeeded, want error")
	}

	if got, err := GetAccount(ctx, mgr.Queries(), acc.ID); err != nil || got == nil {
		t.Fatalf("account after failed cascade = %v err=%v", got, err)
	}
	for _, table := range []string{"transactions", "cash_balances", "bond_purchases"} {
		if n := countQuery(t, ctx, mgr, "SELECT COUNT(*) FROM "+table+" WHERE account_id = ?", acc.ID); n != 1 {
			t.Errorf("%s rows after failed cascade = %d, want 1", table, n)
		}
	}
	if n := countQuery(t, ctx, mgr, "SELECT COUNT(*) FROM bond_redemptions WHERE lot_id = ?", lotID); n != 1 {
		t.Errorf("bond_redemptions after failed cascade = %d, want 1", n)
	}
	if n := countQuery(t, ctx, mgr, "SELECT COUNT(*) FROM bond_period_rates WHERE lot_id = ?", lotID); n != 1 {
		t.Errorf("bond_period_rates after failed cascade = %d, want 1", n)
	}

	if _, err := mgr.DB().ExecContext(ctx, `DROP TRIGGER block_account_delete`); err != nil {
		t.Fatalf("drop blocking trigger: %v", err)
	}
	if err := DeleteAccountCascade(ctx, mgr, acc.ID); err != nil {
		t.Fatalf("cascade after removing trigger: %v", err)
	}
	if got, err := GetAccount(ctx, mgr.Queries(), acc.ID); err != nil || got != nil {
		t.Fatalf("account after retried cascade = %v err=%v", got, err)
	}
}
