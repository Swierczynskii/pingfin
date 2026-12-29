package e2e

import (
	"math"
	"net/http"
	"net/url"
	"strconv"
	"testing"
)

func id(v int64) string { return strconv.FormatInt(v, 10) }

func TestCRUDFlows(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	before := e.history("PLN", asOf).lastPoint(t)

	accountForm := url.Values{
		"name":         {"E2E Broker"},
		"broker":       {"E2E Bank"},
		"account_type": {"BROKERAGE"},
		"tax_wrapper":  {"STANDARD"},
		"currency":     {"PLN"},
		"notes":        {"created by the e2e suite"},
		"active":       {"true"},
	}
	e.assertContains(e.mustPostForm("/accounts", accountForm), "Account saved")
	e.assertContains(e.mustGet("/accounts"), "E2E Broker")
	var accountID int64
	if err := e.mgr.DB().QueryRow("SELECT id FROM accounts WHERE name = 'E2E Broker'").Scan(&accountID); err != nil {
		t.Fatalf("created account not persisted: %v", err)
	}

	renamed := url.Values{
		"name":         {"E2E Broker Renamed"},
		"broker":       {"E2E Bank"},
		"account_type": {"BROKERAGE"},
		"tax_wrapper":  {"STANDARD"},
		"currency":     {"PLN"},
		"notes":        {"renamed by the e2e suite"},
		"active":       {"true"},
	}
	e.assertContains(e.mustPutForm("/accounts/"+id(accountID), renamed), "Account updated")
	e.assertContains(e.mustGet("/accounts"), "E2E Broker Renamed")

	instrumentForm := url.Values{
		"exchange_mic":       {"XWAR"},
		"ticker":             {"E2ETF"},
		"name":               {"E2E Synthetic ETF"},
		"asset_class":        {"ETF"},
		"currency":           {"PLN"},
		"preferred_provider": {"AUTO"},
	}
	e.assertContains(e.mustPostForm("/instruments", instrumentForm), "Instrument saved")
	var instrumentID int64
	if err := e.mgr.DB().QueryRow("SELECT id FROM instruments WHERE ticker = 'E2ETF'").Scan(&instrumentID); err != nil {
		t.Fatalf("created instrument not persisted: %v", err)
	}
	e.assertContains(e.mustGet("/instruments"), "E2E Synthetic ETF")

	deposit := url.Values{
		"account_id":   {id(accountID)},
		"tx_type":      {"DEPOSIT"},
		"trade_date":   {asOf},
		"quantity":     {"0"},
		"price":        {"0"},
		"gross_amount": {"1000.00"},
		"fee":          {"0"},
		"tax":          {"0"},
		"currency":     {"PLN"},
		"notes":        {"e2e deposit"},
	}
	e.assertContains(e.mustPostForm("/transactions", deposit), "Transaction saved")
	afterDeposit := e.history("PLN", asOf).lastPoint(t)
	if got, want := afterDeposit.Cash, before.Cash+1000; math.Abs(got-want) > 0.01 {
		t.Errorf("cash after deposit = %.2f, want %.2f", got, want)
	}
	if got, want := afterDeposit.Total, before.Total+1000; math.Abs(got-want) > 0.01 {
		t.Errorf("total after deposit = %.2f, want %.2f", got, want)
	}

	buy := url.Values{
		"account_id":    {id(accountID)},
		"instrument_id": {id(instrumentID)},
		"tx_type":       {"BUY"},
		"trade_date":    {asOf},
		"quantity":      {"10"},
		"price":         {"100"},
		"gross_amount":  {"1000.00"},
		"fee":           {"5.00"},
		"tax":           {"0"},
		"currency":      {"PLN"},
		"notes":         {"e2e buy"},
	}
	e.assertContains(e.mustPostForm("/transactions", buy), "Transaction saved")
	e.assertContains(e.mustGet("/transactions?account_id="+id(accountID)), "E2ETF")
	afterBuy := e.history("PLN", asOf).lastPoint(t)

	cashForm := url.Values{
		"account_id": {id(accountID)},
		"currency":   {"PLN"},
		"as_of_date": {asOf},
		"balance":    {"500.00"},
		"notes":      {"e2e snapshot"},
	}
	e.assertContains(e.mustPostForm("/cash-balances", cashForm), "Cash balance saved")
	e.assertContains(e.mustGet("/cash-balances?account_id="+id(accountID)), "500.00")

	afterCash := e.history("PLN", asOf).lastPoint(t)
	if got, want := afterCash.Cash, before.Cash+500; math.Abs(got-want) > 0.01 {
		t.Errorf("cash after snapshot = %.2f, want %.2f", got, want)
	}

	priceForm := url.Values{
		"instrument_id": {id(instrumentID)},
		"price_date":    {asOf},
		"price":         {"123.456789"},
		"currency":      {"PLN"},
		"notes":         {"e2e manual mark"},
	}
	e.assertContains(e.mustPostForm("/manual-prices", priceForm), "Manual price saved")
	e.assertContains(e.mustGet("/manual-prices"), "123.456789")

	var priceID, cashID int64
	if err := e.mgr.DB().QueryRow("SELECT id FROM manual_prices WHERE instrument_id = ?", instrumentID).Scan(&priceID); err != nil {
		t.Fatalf("manual price row: %v", err)
	}
	e.assertContains(e.mustPostForm("/manual-prices/"+id(priceID)+"/delete", nil), "Manual price deleted")
	if err := e.mgr.DB().QueryRow("SELECT id FROM cash_balances WHERE account_id = ?", accountID).Scan(&cashID); err != nil {
		t.Fatalf("cash balance row: %v", err)
	}
	e.assertContains(e.mustPostForm("/cash-balances/"+id(cashID)+"/delete", nil), "Cash balance deleted")
	afterDelete := e.history("PLN", asOf).lastPoint(t)
	if got, want := afterDelete.Cash, afterBuy.Cash; math.Abs(got-want) > 0.01 {
		t.Errorf("cash after snapshot delete = %.2f, want %.2f", got, want)
	}

	var depositID, buyID int64
	if err := e.mgr.DB().QueryRow("SELECT id FROM transactions WHERE account_id = ? AND tx_type = 'DEPOSIT'", accountID).Scan(&depositID); err != nil {
		t.Fatalf("deposit row: %v", err)
	}
	if err := e.mgr.DB().QueryRow("SELECT id FROM transactions WHERE account_id = ? AND tx_type = 'BUY'", accountID).Scan(&buyID); err != nil {
		t.Fatalf("buy row: %v", err)
	}

	blocked := e.postForm("/accounts/"+id(accountID)+"/delete", nil)
	e.mustStatus(blocked, http.StatusConflict)
	e.assertContains(blocked, "Account has linked records")
	e.assertContains(blocked, "E2E Broker Renamed")
	e.assertNotContains(blocked, "Cannot delete this account")
	e.assertNotContains(blocked, "banner-error")

	e.assertContains(e.mustPostForm("/transactions/"+id(buyID)+"/delete", nil), "Transaction deleted")
	e.assertContains(e.mustPostForm("/transactions/"+id(depositID)+"/delete", nil), "Transaction deleted")
	e.assertContains(e.mustPostForm("/accounts/"+id(accountID)+"/delete", nil), "Account deleted")
	if n := e.scalar("SELECT COUNT(*) FROM accounts WHERE id = ?", accountID); n != 0 {
		t.Errorf("deleted account still exists")
	}
}

func TestCRUDSameOriginGuard(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	form := url.Values{"name": {"CSRF"}, "broker": {"x"}, "account_type": {"OTHER"}, "currency": {"PLN"}}

	missing := e.do(http.MethodPost, "/accounts", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, urlValuesReader(form))
	e.mustStatus(missing, http.StatusForbidden)

	crossOrigin := map[string]string{
		"Content-Type":   "application/x-www-form-urlencoded",
		"Origin":         "http://evil.example",
		"Sec-Fetch-Site": "cross-site",
	}
	e.mustStatus(e.do(http.MethodPost, "/accounts", crossOrigin, urlValuesReader(form)), http.StatusForbidden)

	if n := e.scalar("SELECT COUNT(*) FROM accounts WHERE name = 'CSRF'"); n != 0 {
		t.Errorf("cross-origin request created an account")
	}
}

func TestCRUDValidation(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	invalid := e.postForm("/accounts", url.Values{
		"name":         {"   "},
		"broker":       {""},
		"account_type": {"NOT_A_TYPE"},
		"tax_wrapper":  {"STANDARD"},
		"currency":     {"PLN"},
	})
	e.mustStatus(invalid, http.StatusUnprocessableEntity)
	e.assertContains(invalid, "name")

	e.mustStatus(e.postForm("/accounts/999999/delete", nil), http.StatusNotFound)
	e.mustStatus(e.get("/transactions/999999/edit"), http.StatusNotFound)
}
