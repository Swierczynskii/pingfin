package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/shopspring/decimal"

	"pingfin/internal/db"
)

type cascadeDeps struct {
	transactionID int64
	cashID        int64
	lotID         int64
}

func seedCascadeAccountDeps(t *testing.T, env *crudTestEnv, accountID int64, code string) cascadeDeps {
	t.Helper()
	ctx := context.Background()
	tx, err := db.CreateTransaction(ctx, env.mgr.Queries(), db.TransactionInput{
		AccountID: accountID, TxType: "DEPOSIT", TradeDate: "2026-02-01",
		GrossAmount: decimal.NewFromInt(250), Currency: "PLN", Notes: "cascade dep",
	})
	if err != nil {
		t.Fatalf("seed transaction: %v", err)
	}
	cb, err := db.CreateCashBalance(ctx, env.mgr.Queries(), db.CashBalanceInput{
		AccountID: accountID, AsOfDate: "2026-02-01", Currency: "PLN",
		Balance: decimal.NewFromInt(300), Notes: "cascade dep",
	})
	if err != nil {
		t.Fatalf("seed cash balance: %v", err)
	}
	res, err := env.mgr.DB().ExecContext(ctx, `
		INSERT INTO bond_purchases (account_id, emission_code, series_type, purchase_date, quantity, first_period_rate_bps, early_redemption_fee_minor)
		VALUES (?, ?, 'TOS', '2026-01-10', 5, 500, 100)`, accountID, code)
	if err != nil {
		t.Fatalf("seed bond purchase: %v", err)
	}
	lotID, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("bond lot id: %v", err)
	}
	if _, err := env.mgr.DB().ExecContext(ctx, `
		INSERT INTO bond_redemptions (lot_id, redemption_date, redemption_type, quantity)
		VALUES (?, '2026-06-10', 'EARLY', 1)`, lotID); err != nil {
		t.Fatalf("seed bond redemption: %v", err)
	}
	if _, err := env.mgr.DB().ExecContext(ctx, `
		INSERT INTO bond_period_rates (lot_id, period_no, rate_bps)
		VALUES (?, 2, 600)`, lotID); err != nil {
		t.Fatalf("seed bond rate: %v", err)
	}
	return cascadeDeps{transactionID: tx.ID, cashID: cb.ID, lotID: lotID}
}

func countDB(t *testing.T, env *crudTestEnv, query string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := env.mgr.DB().QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

func TestCRUDCascadeDeletePromptAndConfirmationFlow(t *testing.T) {
	env := newCrudTestEnv(t)
	acc := env.mustAccount(t, "Cascade UI Account")
	deps := seedCascadeAccountDeps(t, env, acc.ID, "TOS2601")

	rec := env.del(fmt.Sprintf("/accounts/%d?page=1&per_page=10", acc.ID), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusConflict, "non-cascade delete conflict")
	assertContains(t, rec, "Account has linked records",
		fmt.Sprintf(`data-cascade-confirm="%d"`, acc.ID),
		fmt.Sprintf(`hx-post="/accounts/%d/delete?page=1&amp;per_page=10"`, acc.ID),
		`name="cascade" value="true"`,
		"Delete account and all linked records",
		"Cascade UI Account",
		`href="/accounts?page=1&amp;per_page=10"`)
	assertNotContains(t, rec, "Cannot delete this account", "banner-error")
	body := rec.Body.String()
	panelIdx := strings.Index(body, `id="accounts-form-panel"`)
	if panelIdx < 0 {
		t.Fatalf("expected accounts form panel in response:\n%s", body)
	}
	endIdx := min(panelIdx+180, len(body))
	if strings.Contains(body[panelIdx:endIdx], " open") {
		t.Fatalf("expected accounts form panel collapsed during cascade prompt:\n%s", body[panelIdx:endIdx])
	}
	if got, err := db.GetAccount(context.Background(), env.mgr.Queries(), acc.ID); err != nil || got == nil {
		t.Fatalf("account should remain after refused delete: %v %v", got, err)
	}

	rec = env.post(t, fmt.Sprintf("/accounts/%d/delete", acc.ID), url.Values{}, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusConflict, "non-cascade POST delete conflict")
	assertContains(t, rec, "Account has linked records", "Delete account and all linked records")
	assertNotContains(t, rec, "Cannot delete this account", "banner-error")

	rec = env.post(t, fmt.Sprintf("/accounts/%d/delete?page=1&per_page=10", acc.ID), url.Values{"cascade": {"true"}}, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "cascade POST delete")
	assertContains(t, rec, "Account deleted", "Removed &#34;Cascade UI Account&#34;.")
	if got, err := db.GetAccount(context.Background(), env.mgr.Queries(), acc.ID); err != nil || got != nil {
		t.Fatalf("account after cascade delete = %v err=%v", got, err)
	}
	if n := countDB(t, env, "SELECT COUNT(*) FROM transactions WHERE account_id = ?", acc.ID); n != 0 {
		t.Errorf("transactions after cascade = %d, want 0", n)
	}
	if n := countDB(t, env, "SELECT COUNT(*) FROM cash_balances WHERE account_id = ?", acc.ID); n != 0 {
		t.Errorf("cash_balances after cascade = %d, want 0", n)
	}
	if n := countDB(t, env, "SELECT COUNT(*) FROM bond_purchases WHERE account_id = ?", acc.ID); n != 0 {
		t.Errorf("bond_purchases after cascade = %d, want 0", n)
	}
	if n := countDB(t, env, "SELECT COUNT(*) FROM bond_redemptions WHERE lot_id = ?", deps.lotID); n != 0 {
		t.Errorf("bond_redemptions after cascade = %d, want 0", n)
	}
	if n := countDB(t, env, "SELECT COUNT(*) FROM bond_period_rates WHERE lot_id = ?", deps.lotID); n != 0 {
		t.Errorf("bond_period_rates after cascade = %d, want 0", n)
	}
	if n := countDB(t, env, "SELECT COUNT(*) FROM transactions WHERE id = ?", deps.transactionID); n != 0 {
		t.Errorf("transaction row after cascade = %d, want 0", n)
	}
	if n := countDB(t, env, "SELECT COUNT(*) FROM cash_balances WHERE id = ?", deps.cashID); n != 0 {
		t.Errorf("cash row after cascade = %d, want 0", n)
	}
}

func TestCRUDCascadeDeleteViaDeleteQueryParamAndLocale(t *testing.T) {
	env := newCrudTestEnv(t)
	ctx := context.Background()
	if _, err := db.SaveUILanguage(ctx, env.mgr, "pl"); err != nil {
		t.Fatalf("SaveUILanguage: %v", err)
	}
	acc := env.mustAccount(t, "Konto kaskada")
	seedCascadeAccountDeps(t, env, acc.ID, "TOS2602")

	rec := env.del(fmt.Sprintf("/accounts/%s?cascade=not-a-bool", strconv.FormatInt(acc.ID, 10)), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusConflict, "invalid cascade flag falls back to normal delete")
	assertContains(t, rec, "Konto ma powiązane rekordy",
		"Usuń konto i wszystkie powiązane rekordy",
		"Konto kaskada")
	assertNotContains(t, rec, "Cannot delete this account", "banner-error")

	rec = env.del(fmt.Sprintf("/accounts/%d?cascade=1", acc.ID), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "cascade DELETE delete")
	if got, err := db.GetAccount(ctx, env.mgr.Queries(), acc.ID); err != nil || got != nil {
		t.Fatalf("account after cascade DELETE = %v err=%v", got, err)
	}
	if n := countDB(t, env, "SELECT COUNT(*) FROM transactions WHERE account_id = ?", acc.ID); n != 0 {
		t.Errorf("transactions after cascade DELETE = %d, want 0", n)
	}
}
