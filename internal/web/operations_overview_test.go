package web

import (
	"context"
	"net/http"
	"testing"

	"github.com/shopspring/decimal"

	"pingfin/internal/db"
)

func TestOperationsOverviewFullHTMXAndOKI(t *testing.T) {
	t.Parallel()
	env := newCrudTestEnv(t)

	emptyFull := env.get("/operations?as_of=2024-06-30", nil)
	assertStatus(t, emptyFull, http.StatusOK, "GET /operations empty")
	assertContains(t, emptyFull, "<!DOCTYPE html>", `id="crud-workspace"`, "No tax-advantaged accounts yet", "Import CSV / XLSX", "Add Transaction", "Add Bond Purchase")

	badAsOf := env.get("/operations?as_of=not-a-date", nil)
	assertStatus(t, badAsOf, http.StatusBadRequest, "GET /operations invalid as_of")

	ctx := context.Background()
	acc, err := db.CreateAccount(ctx, env.mgr.Queries(), db.AccountInput{
		Name: "OKI Cash", Broker: "mBank", AccountType: "CASH", TaxWrapper: "OKI", Currency: "PLN",
	})
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if _, err := db.CreateCashBalance(ctx, env.mgr.Queries(), db.CashBalanceInput{
		AccountID: acc.ID, AsOfDate: "2024-06-01", Currency: "PLN", Balance: decimal.RequireFromString("30000.00"),
	}); err != nil {
		t.Fatalf("CreateCashBalance: %v", err)
	}

	htmxPartial := env.get("/operations?as_of=2024-06-30", map[string]string{"HX-Request": "true"})
	assertStatus(t, htmxPartial, http.StatusOK, "GET /operations htmx")
	assertNotContains(t, htmxPartial, "<!DOCTYPE html>")
	assertContains(t, htmxPartial, `id="crud-workspace"`, "OKI tax-free asset thresholds", "Total OKI Holdings", "OKI Cash &amp; Bonds", "30 000.00 PLN / 100 000.00 PLN", "30 000.00 PLN / 25 000.00 PLN", "Above tax-free threshold")
}
