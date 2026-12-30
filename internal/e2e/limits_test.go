package e2e

import (
	"net/http"
	"net/url"
	"testing"
)

func TestInvestmentsIKEIKZELimitTracker(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	page := e.mustGet("/operations?as_of=" + asOf)
	e.assertContains(page, "2024 IKE &amp; IKZE contribution limits")
	e.assertContains(page, "limit-tracker")
	e.assertContains(page, `class="privacy-mask">0.00 PLN / 23 472.00 PLN</span>`)
	e.assertContains(page, `class="privacy-mask">0.00 PLN / 9 388.80 PLN</span>`)
	e.assertContains(page, `class="privacy-mask">Remaining: 23 472.00 PLN</span>`)
	e.assertContains(page, "IKZE")

	e.assertContains(e.mustPostForm("/accounts", url.Values{
		"name":         {"E2E IKE"},
		"broker":       {"XTB"},
		"account_type": {"BROKERAGE"},
		"tax_wrapper":  {"IKE"},
		"currency":     {"PLN"},
		"active":       {"true"},
	}), "Account saved")
	var accountID int64
	if err := e.mgr.DB().QueryRow("SELECT id FROM accounts WHERE name = 'E2E IKE'").Scan(&accountID); err != nil {
		t.Fatalf("created IKE account not persisted: %v", err)
	}
	e.assertContains(e.mustPostForm("/transactions", url.Values{
		"account_id":   {id(accountID)},
		"tx_type":      {"DEPOSIT"},
		"trade_date":   {"2024-03-01"},
		"quantity":     {"0"},
		"price":        {"0"},
		"gross_amount": {"1500.00"},
		"fee":          {"0"},
		"tax":          {"0"},
		"currency":     {"PLN"},
		"notes":        {"e2e ike deposit"},
	}), "Transaction saved")

	page = e.mustGet("/operations?as_of=" + asOf)
	e.assertContains(page, "1 500.00 PLN / 23 472.00 PLN")
	e.assertContains(page, "21 972.00 PLN")

	e.mustPostForm("/bonds/purchases", url.Values{
		"emission_code":        {"E2EIKE"},
		"series_type":          {"EDO"},
		"purchase_date":        {"2024-03-15"},
		"quantity":             {"10"},
		"purchase_price":       {"100"},
		"tax_wrapper":          {"IKE"},
		"first_period_rate":    {"6.00"},
		"margin":               {"1.50"},
		"early_redemption_fee": {"0"},
		"notes":                {"e2e ike bond"},
		"as_of":                {asOf},
	})
	page = e.mustGet("/operations?as_of=" + asOf)
	e.assertContains(page, "2 500.00 PLN / 23 472.00 PLN")
	e.assertContains(page, "20 972.00 PLN")

	e.mustPostForm("/settings/market-data", url.Values{
		"ui_language":        {"en"},
		"reporting_currency": {"PLN"},
		"ikze_limit_mode":    {"jdg"},
		"ike_custom_limit":   {""},
		"ikze_custom_limit":  {""},
	})
	if got := e.settingValue("ikze_limit_mode"); got != "jdg" {
		t.Errorf("ikze_limit_mode = %q, want jdg", got)
	}
	page = e.mustGet("/operations?as_of=" + asOf)
	e.assertContains(page, "0.00 PLN / 14 083.20 PLN")
	e.assertContains(page, "JDG")

	e.mustPostForm("/settings/market-data", url.Values{
		"ui_language":        {"en"},
		"reporting_currency": {"PLN"},
		"ikze_limit_mode":    {"standard"},
		"ike_custom_limit":   {"30000"},
		"ikze_custom_limit":  {"16000"},
	})
	page = e.mustGet("/operations?as_of=2027-01-01")
	e.assertContains(page, "2027 IKE &amp; IKZE contribution limits")
	e.assertContains(page, "30 000.00 PLN")
	e.assertContains(page, "16 000.00 PLN")
	e.assertContains(e.mustGet("/settings"), "30000.00")
}

func TestInvestmentsIKEIKZELimitsMultiCurrencyYearAndBondAccount(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	e.assertContains(e.mustPostForm("/accounts", url.Values{
		"name":         {"E2E IKE USD"},
		"broker":       {"XTB"},
		"account_type": {"BROKERAGE"},
		"tax_wrapper":  {"IKE"},
		"currency":     {"USD"},
		"active":       {"true"},
	}), "Account saved")
	var accountID int64
	if err := e.mgr.DB().QueryRow("SELECT id FROM accounts WHERE name = 'E2E IKE USD'").Scan(&accountID); err != nil {
		t.Fatalf("created USD IKE account not persisted: %v", err)
	}
	deposit := func(tradeDate, amount, fxRate string) {
		t.Helper()
		form := url.Values{
			"account_id":   {id(accountID)},
			"tx_type":      {"DEPOSIT"},
			"trade_date":   {tradeDate},
			"quantity":     {"0"},
			"price":        {"0"},
			"gross_amount": {amount},
			"fee":          {"0"},
			"tax":          {"0"},
			"currency":     {"USD"},
			"notes":        {"e2e usd deposit"},
		}
		if fxRate != "" {
			form.Set("fx_rate", fxRate)
		}
		e.assertContains(e.mustPostForm("/transactions", form), "Transaction saved")
	}
	deposit("2023-12-31", "1000.00", "4.000000")
	deposit("2024-02-01", "1000.00", "4.000000")
	deposit("2024-03-29", "500.00", "")
	deposit("2024-07-01", "100.00", "4.000000")

	if _, err := e.mgr.DB().Exec(`INSERT INTO bond_purchases
		(account_id, emission_code, series_type, purchase_date, quantity, purchase_price_minor, tax_wrapper, first_period_rate_bps, margin_bps, early_redemption_fee_minor)
		VALUES (?, 'E2ELINK', 'EDO', '2024-04-01', 10, 10000, 'IKE', 600, 150, 0)`, accountID); err != nil {
		t.Fatalf("insert linked bond lot: %v", err)
	}
	page := e.mustGet("/operations?as_of=2024-06-30")
	e.assertContains(page, "6 010.00 PLN / 23 472.00 PLN")

	e.mustPostForm("/bonds/purchases", url.Values{
		"emission_code":        {"E2EUNLINKED"},
		"series_type":          {"EDO"},
		"purchase_date":        {"2024-04-15"},
		"quantity":             {"10"},
		"purchase_price":       {"100"},
		"tax_wrapper":          {"IKE"},
		"first_period_rate":    {"6.00"},
		"margin":               {"1.50"},
		"early_redemption_fee": {"0"},
		"notes":                {"e2e unlinked ike bond"},
		"as_of":                {"2024-06-30"},
	})
	page = e.mustGet("/operations?as_of=2024-06-30")
	e.assertContains(page, "7 010.00 PLN / 23 472.00 PLN")
	page = e.mustGet("/operations?as_of=2024-12-31")
	e.assertContains(page, "7 410.00 PLN / 23 472.00 PLN")
	page = e.mustGet("/operations?as_of=2023-12-31")
	e.assertContains(page, "2023 IKE &amp; IKZE contribution limits")
	e.assertContains(page, "4 000.00 PLN / 0.00 PLN")

	e.assertContains(e.mustGet("/settings"), `name="ikze_limit_mode"`)
	bad := e.postForm("/settings/market-data", url.Values{
		"ui_language":        {"en"},
		"reporting_currency": {"PLN"},
		"ikze_limit_mode":    {"standard"},
		"ike_custom_limit":   {"-5"},
		"ikze_custom_limit":  {""},
	})
	e.mustStatus(bad, http.StatusUnprocessableEntity)
	e.assertContains(bad, "ike_custom_limit")
	e.assertContains(bad, "non-negative PLN amount")
}

func TestInvestmentsIKEIKZELimitsHiddenWithoutAccountsOrBonds(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.assertContains(e.mustGet("/operations?as_of="+asOf), "IKE &amp; IKZE contribution limits")

	for _, stmt := range []string{
		"DELETE FROM bond_redemptions WHERE lot_id IN (SELECT id FROM bond_purchases WHERE tax_wrapper IN ('IKE', 'IKZE', 'OKI'))",
		"DELETE FROM bond_period_rates WHERE lot_id IN (SELECT id FROM bond_purchases WHERE tax_wrapper IN ('IKE', 'IKZE', 'OKI'))",
		"DELETE FROM bond_purchases WHERE tax_wrapper IN ('IKE', 'IKZE', 'OKI')",
		"DELETE FROM cash_balances WHERE account_id IN (SELECT id FROM accounts WHERE tax_wrapper IN ('IKE', 'IKZE', 'OKI'))",
		"DELETE FROM transactions WHERE account_id IN (SELECT id FROM accounts WHERE tax_wrapper IN ('IKE', 'IKZE', 'OKI'))",
		"DELETE FROM accounts WHERE tax_wrapper IN ('IKE', 'IKZE', 'OKI')",
	} {
		if _, err := e.mgr.DB().Exec(stmt); err != nil {
			t.Fatalf("cleanup %q: %v", stmt, err)
		}
	}

	page := e.mustGet("/operations?as_of=" + asOf)
	e.assertNotContains(page, "IKE &amp; IKZE contribution limits")
	e.assertNotContains(page, "OKI tax-free asset thresholds")
	e.assertContains(page, "No tax-advantaged accounts yet")
}

func TestOperationsOKIThresholdTracker(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	e.assertContains(e.mustPostForm("/accounts", url.Values{
		"name":         {"E2E OKI Cash"},
		"broker":       {"mBank"},
		"account_type": {"CASH"},
		"tax_wrapper":  {"OKI"},
		"currency":     {"PLN"},
		"active":       {"true"},
	}), "Account saved")
	var cashAccID int64
	if err := e.mgr.DB().QueryRow("SELECT id FROM accounts WHERE name = 'E2E OKI Cash'").Scan(&cashAccID); err != nil {
		t.Fatalf("created OKI cash account not persisted: %v", err)
	}
	e.assertContains(e.mustPostForm("/cash-balances", url.Values{
		"account_id": {id(cashAccID)},
		"as_of_date": {asOf},
		"currency":   {"PLN"},
		"balance":    {"15000.00"},
	}), "Cash balance saved")

	e.mustPostForm("/bonds/purchases", url.Values{
		"emission_code":        {"E2EOKI"},
		"series_type":          {"EDO"},
		"purchase_date":        {"2024-03-15"},
		"quantity":             {"120"},
		"purchase_price":       {"100"},
		"tax_wrapper":          {"OKI"},
		"first_period_rate":    {"6.00"},
		"margin":               {"1.50"},
		"early_redemption_fee": {"0"},
		"notes":                {"e2e oki bond"},
		"as_of":                {asOf},
	})

	page := e.mustGet("/operations?as_of=" + asOf)
	e.assertContains(page, "OKI tax-free asset thresholds")
	e.assertContains(page, "Total OKI Holdings")
	e.assertContains(page, "OKI Cash &amp; Bonds")
	e.assertContains(page, "100 000.00 PLN")
	e.assertContains(page, "25 000.00 PLN")
	e.assertContains(page, "Above tax-free threshold")
}
