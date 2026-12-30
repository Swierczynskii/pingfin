package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"pingfin/internal/db"
)

func noticeText(lang, action, label string) string {
	switch lang {
	case "pl":
		switch action {
		case "saved":
			return fmt.Sprintf("Utworzono „%s”.", label)
		case "updated":
			return fmt.Sprintf("Zapisano zmiany dla „%s”.", label)
		default:
			return fmt.Sprintf("Usunięto „%s”.", label)
		}
	default:
		switch action {
		case "saved":
			return fmt.Sprintf("Created &#34;%s&#34;.", label)
		case "updated":
			return fmt.Sprintf("Saved changes to &#34;%s&#34;.", label)
		default:
			return fmt.Sprintf("Removed &#34;%s&#34;.", label)
		}
	}
}

func noticeRowID(t *testing.T, env *crudTestEnv, query string, args ...any) int64 {
	t.Helper()
	var id int64
	if err := env.mgr.DB().QueryRow(query, args...).Scan(&id); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return id
}

func runCRUDNoticeLabels(t *testing.T, lang string) {
	t.Helper()
	env := newCrudTestEnv(t)
	if lang == "pl" {
		if _, err := db.SaveUILanguage(context.Background(), env.mgr, "pl"); err != nil {
			t.Fatalf("SaveUILanguage: %v", err)
		}
	}

	rec := env.post(t, "/accounts", crudAccountForm("BOSSA IKE"), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "create account")
	assertContains(t, rec, noticeText(lang, "saved", "BOSSA IKE"))
	accID := noticeRowID(t, env, "SELECT id FROM accounts WHERE name = ?", "BOSSA IKE")

	rec = env.post(t, fmt.Sprintf("/accounts/%d", accID), crudAccountForm("BOSSA IKZE"), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "update account")
	assertContains(t, rec, noticeText(lang, "updated", "BOSSA IKZE"))

	rec = env.post(t, "/accounts", crudAccountForm("Temp Account"), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "create temp account")
	assertContains(t, rec, noticeText(lang, "saved", "Temp Account"))
	tempAccID := noticeRowID(t, env, "SELECT id FROM accounts WHERE name = ?", "Temp Account")
	rec = env.del(fmt.Sprintf("/accounts/%d", tempAccID), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "delete temp account")
	assertContains(t, rec, noticeText(lang, "deleted", "Temp Account"))

	instForm := url.Values{
		"ticker": {"CDR"}, "exchange_mic": {"XWAR"}, "isin": {"PLCDPRO00010"},
		"name": {"CD Projekt"}, "asset_class": {"EQUITY"}, "currency": {"PLN"},
		"yfinance_symbol": {""}, "preferred_provider": {"AUTO"},
	}
	rec = env.post(t, "/instruments", instForm, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "create instrument")
	assertContains(t, rec, noticeText(lang, "saved", "CDR (XWAR)"))
	instID := noticeRowID(t, env, "SELECT id FROM instruments WHERE ticker = ?", "CDR")

	tmpInst := url.Values{
		"ticker": {"TMP"}, "exchange_mic": {"XWAR"}, "isin": {""},
		"name": {"Temp Instrument"}, "asset_class": {"EQUITY"}, "currency": {"PLN"},
		"yfinance_symbol": {""}, "preferred_provider": {"AUTO"},
	}
	rec = env.post(t, "/instruments", tmpInst, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "create temp instrument")
	assertContains(t, rec, noticeText(lang, "saved", "TMP (XWAR)"))
	tmpInstID := noticeRowID(t, env, "SELECT id FROM instruments WHERE ticker = ?", "TMP")
	tmpInst.Set("ticker", "TMP2")
	rec = env.put(fmt.Sprintf("/instruments/%d", tmpInstID), tmpInst, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "update temp instrument")
	assertContains(t, rec, noticeText(lang, "updated", "TMP2 (XWAR)"))
	rec = env.del(fmt.Sprintf("/instruments/%d", tmpInstID), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "delete temp instrument")
	assertContains(t, rec, noticeText(lang, "deleted", "TMP2 (XWAR)"))

	buyForm := url.Values{
		"account_id": {strconv.FormatInt(accID, 10)}, "instrument_id": {strconv.FormatInt(instID, 10)},
		"tx_type": {"BUY"}, "trade_date": {"2026-02-01"}, "settlement_date": {""},
		"currency": {"PLN"}, "quantity": {"10"}, "price": {"100.00"},
		"gross_amount": {"1000.00"}, "fee": {"0.00"}, "tax": {"0.00"},
		"net_amount": {""}, "fx_rate": {""}, "notes": {"notice buy"},
	}
	buyLabel := "Buy CDR"
	depositLabel := "Deposit"
	if lang == "pl" {
		buyLabel = "Kupno CDR"
		depositLabel = "Wpłata"
	}
	rec = env.post(t, "/transactions", buyForm, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "create buy transaction")
	assertContains(t, rec, noticeText(lang, "saved", buyLabel+" (2026-02-01)"))
	buyID := noticeRowID(t, env, "SELECT id FROM transactions WHERE account_id = ? AND tx_type = 'BUY'", accID)
	buyForm.Set("trade_date", "2026-02-02")
	rec = env.put(fmt.Sprintf("/transactions/%d", buyID), buyForm, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "update buy transaction")
	assertContains(t, rec, noticeText(lang, "updated", buyLabel+" (2026-02-02)"))
	rec = env.post(t, fmt.Sprintf("/transactions/%d/delete", buyID), url.Values{}, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "delete buy transaction")
	assertContains(t, rec, noticeText(lang, "deleted", buyLabel+" (2026-02-02)"))

	depositForm := url.Values{
		"account_id": {strconv.FormatInt(accID, 10)}, "instrument_id": {""},
		"tx_type": {"DEPOSIT"}, "trade_date": {"2026-02-01"}, "settlement_date": {""},
		"currency": {"PLN"}, "quantity": {"0"}, "price": {"0"},
		"gross_amount": {"500.00"}, "fee": {"0.00"}, "tax": {"0.00"},
		"net_amount": {""}, "fx_rate": {""}, "notes": {"notice deposit"},
	}
	rec = env.post(t, "/transactions", depositForm, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "create deposit transaction")
	assertContains(t, rec, noticeText(lang, "saved", depositLabel+" (2026-02-01)"))
	depositID := noticeRowID(t, env, "SELECT id FROM transactions WHERE account_id = ? AND tx_type = 'DEPOSIT'", accID)
	depositForm.Set("trade_date", "2026-02-02")
	rec = env.put(fmt.Sprintf("/transactions/%d", depositID), depositForm, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "update deposit transaction")
	assertContains(t, rec, noticeText(lang, "updated", depositLabel+" (2026-02-02)"))
	rec = env.post(t, fmt.Sprintf("/transactions/%d/delete", depositID), url.Values{}, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "delete deposit transaction")
	assertContains(t, rec, noticeText(lang, "deleted", depositLabel+" (2026-02-02)"))

	cbForm := url.Values{
		"account_id": {strconv.FormatInt(accID, 10)}, "currency": {"PLN"},
		"as_of_date": {"2026-02-01"}, "balance": {"500.00"}, "notes": {"notice cb"},
	}
	rec = env.post(t, "/cash-balances", cbForm, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "create cash balance")
	assertContains(t, rec, noticeText(lang, "saved", "BOSSA IKZE · PLN (2026-02-01)"))
	cbID := noticeRowID(t, env, "SELECT id FROM cash_balances WHERE account_id = ?", accID)
	cbForm.Set("as_of_date", "2026-02-02")
	rec = env.put(fmt.Sprintf("/cash-balances/%d", cbID), cbForm, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "update cash balance")
	assertContains(t, rec, noticeText(lang, "updated", "BOSSA IKZE · PLN (2026-02-02)"))
	rec = env.del(fmt.Sprintf("/cash-balances/%d", cbID), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "delete cash balance")
	assertContains(t, rec, noticeText(lang, "deleted", "BOSSA IKZE · PLN (2026-02-02)"))

	mpForm := url.Values{
		"instrument_id": {strconv.FormatInt(instID, 10)}, "price_date": {"2026-02-01"},
		"price": {"123.45"}, "currency": {"PLN"}, "notes": {"notice mp"},
	}
	rec = env.post(t, "/manual-prices", mpForm, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "create manual price")
	assertContains(t, rec, noticeText(lang, "saved", "CDR (XWAR) · 2026-02-01"))
	mpID := noticeRowID(t, env, "SELECT id FROM manual_prices WHERE instrument_id = ?", instID)
	mpForm.Set("price_date", "2026-02-02")
	rec = env.put(fmt.Sprintf("/manual-prices/%d", mpID), mpForm, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "update manual price")
	assertContains(t, rec, noticeText(lang, "updated", "CDR (XWAR) · 2026-02-02"))
	rec = env.del(fmt.Sprintf("/manual-prices/%d", mpID), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "delete manual price")
	assertContains(t, rec, noticeText(lang, "deleted", "CDR (XWAR) · 2026-02-02"))
}

func TestCRUDNoticesUseHumanReadableLabels(t *testing.T) {
	t.Run("en", func(t *testing.T) { runCRUDNoticeLabels(t, "en") })
	t.Run("pl", func(t *testing.T) { runCRUDNoticeLabels(t, "pl") })
}
