package e2e

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func (e *env) createClosedAccount(name, wrapper, currency string) int64 {
	e.t.Helper()
	e.assertContains(e.mustPostForm("/accounts", url.Values{
		"name": {name}, "broker": {"E2E Bank"}, "account_type": {"BROKERAGE"},
		"tax_wrapper": {wrapper}, "currency": {currency}, "notes": {"e2e closed"}, "active": {"true"},
	}), "Account saved")
	var accountID int64
	if err := e.mgr.DB().QueryRow("SELECT id FROM accounts WHERE name = ?", name).Scan(&accountID); err != nil {
		e.t.Fatalf("created account not persisted: %v", err)
	}
	return accountID
}

func (e *env) createClosedInstrument(ticker, name, currency string) int64 {
	e.t.Helper()
	e.assertContains(e.mustPostForm("/instruments", url.Values{
		"exchange_mic": {"XWAR"}, "ticker": {ticker}, "name": {name},
		"asset_class": {"EQUITY"}, "currency": {currency}, "preferred_provider": {"AUTO"},
	}), "Instrument saved")
	var instrumentID int64
	if err := e.mgr.DB().QueryRow("SELECT id FROM instruments WHERE ticker = ?", ticker).Scan(&instrumentID); err != nil {
		e.t.Fatalf("created instrument not persisted: %v", err)
	}
	return instrumentID
}

func (e *env) postClosedTx(accountID, instrumentID int64, txType, tradeDate, qty, price, gross, fee, tax, currency string) {
	e.t.Helper()
	e.assertContains(e.mustPostForm("/transactions", url.Values{
		"account_id": {id(accountID)}, "instrument_id": {id(instrumentID)}, "tx_type": {txType},
		"trade_date": {tradeDate}, "quantity": {qty}, "price": {price},
		"gross_amount": {gross}, "fee": {fee}, "tax": {tax}, "currency": {currency}, "notes": {"e2e " + txType},
	}), "Transaction saved")
}

func TestInvestmentsClosedPositionsMultipleOrderingAndAsOf(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	accountID := e.createClosedAccount("E2E Multi Broker", "STANDARD", "PLN")
	olderID := e.createClosedInstrument("E2OLD", "Older Closed SA", "PLN")
	newerID := e.createClosedInstrument("E2NEW", "Newer Closed SA", "PLN")
	partialID := e.createClosedInstrument("E2PART", "Partial Closed SA", "PLN")

	e.postClosedTx(accountID, olderID, "BUY", "2024-01-10", "10", "100", "1000.00", "0", "0", "PLN")
	e.postClosedTx(accountID, olderID, "SELL", "2024-04-01", "10", "90", "900.00", "0", "0", "PLN")

	e.postClosedTx(accountID, newerID, "BUY", "2024-02-01", "5", "200", "1000.00", "0", "0", "PLN")
	e.postClosedTx(accountID, newerID, "SELL", "2024-05-01", "5", "250", "1250.00", "0", "0", "PLN")

	e.postClosedTx(accountID, partialID, "BUY", "2024-01-15", "10", "50", "500.00", "0", "0", "PLN")
	e.postClosedTx(accountID, partialID, "SELL", "2024-04-15", "4", "60", "240.00", "0", "0", "PLN")

	beforeSell := e.mustGet("/investments?as_of=2024-03-01&account_id=" + id(accountID))
	e.assertNotContains(beforeSell, "Closed Positions")
	e.assertContains(beforeSell, "E2PART")

	midSell := e.mustGet("/investments?as_of=2024-04-20&account_id=" + id(accountID))
	e.assertContains(midSell, "Closed Positions")
	e.assertContains(midSell, "1 closed position")
	e.assertContains(midSell, "Older Closed SA")

	page := e.mustGet("/investments?as_of=" + asOf + "&account_id=" + id(accountID))
	e.assertContains(page, "Closed Positions")
	e.assertContains(page, "2 closed positions")
	e.assertContains(page, "-100.00 PLN")
	e.assertContains(page, "&#43;250.00 PLN")
	e.assertContains(page, "&#43;25.00%")
	e.assertContains(page, "-10.00%")

	newerPos := strings.Index(page.text(), "Newer Closed SA")
	olderPos := strings.Index(page.text(), "Older Closed SA")
	if newerPos < 0 || olderPos < 0 || newerPos > olderPos {
		t.Errorf("closed positions order wrong: newer=%d older=%d", newerPos, olderPos)
	}
	e.assertContains(page, "Partial Closed SA")
}

func TestInvestmentsClosedPositionsHTMXAndWrappers(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	accountID := e.createClosedAccount("E2E IKE Closed", "IKE", "PLN")
	instrumentID := e.createClosedInstrument("E2IKE", "IKE Closed SA", "PLN")
	e.postClosedTx(accountID, instrumentID, "BUY", "2024-01-10", "10", "100", "1000.00", "10.00", "0", "PLN")
	e.postClosedTx(accountID, instrumentID, "SELL", "2024-05-01", "10", "150", "1500.00", "15.00", "0", "PLN")
	e.postClosedTx(accountID, instrumentID, "DIVIDEND", "2024-05-15", "0", "0", "100.00", "0", "19.00", "PLN")
	e.postClosedTx(accountID, instrumentID, "FEE", "2024-05-20", "0", "0", "0", "20.00", "0", "PLN")

	htmx := e.do(http.MethodGet, "/investments?as_of="+asOf+"&tax_wrapper=IKE", map[string]string{"HX-Request": "true"}, nil)
	e.mustStatus(htmx, http.StatusOK)
	e.assertNotContains(htmx, "<!DOCTYPE html>")
	e.assertContains(htmx, "Closed Positions")
	e.assertContains(htmx, "1 closed position")
	e.assertContains(htmx, "IKE Closed SA")
	e.assertContains(htmx, "&#43;536.00 PLN")
	e.assertContains(htmx, `href="/investments/positions/`+id(instrumentID)+`?currency=PLN&amp;group_by=position&amp;tax_wrapper=IKE&amp;as_of=`+asOf+`"`)
	e.assertNotContains(htmx, "PKN")

	otherWrapper := e.mustGet("/investments?as_of=" + asOf + "&tax_wrapper=IKZE")
	e.assertContains(otherWrapper, "CSPX")
	e.assertNotContains(otherWrapper, "IKE Closed SA")
	e.assertNotContains(otherWrapper, "Closed Positions")

	full := e.mustGet("/investments?as_of=" + asOf + "&tax_wrapper=IKE")
	e.assertContains(full, "<!DOCTYPE html>")
	e.assertContains(full, "IKE Closed SA")
}

func TestInvestmentsClosedPositionsUSDReporting(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	accountID := e.createClosedAccount("E2E USD Closed", "STANDARD", "USD")
	instrumentID := e.createClosedInstrument("E2USD", "USD Closed Inc.", "USD")
	e.postClosedTx(accountID, instrumentID, "BUY", "2024-01-10", "10", "100", "1000.00", "0", "0", "USD")
	e.postClosedTx(accountID, instrumentID, "SELL", "2024-05-01", "10", "120", "1200.00", "0", "0", "USD")
	e.postClosedTx(accountID, instrumentID, "DIVIDEND", "2024-05-15", "0", "0", "10.00", "0", "0", "USD")

	page := e.mustGet("/investments?currency=USD&as_of=" + asOf + "&account_id=" + id(accountID))
	e.assertContains(page, "Closed Positions")
	e.assertContains(page, "1 000.00 USD")
	e.assertContains(page, "&#43;200.00 USD")
	e.assertContains(page, "10.00 USD")
	e.assertContains(page, "&#43;210.00 USD")
	e.assertContains(page, "&#43;21.00%")

	filtered := e.mustGet("/investments?currency=PLN&as_of=" + asOf + "&account_id=" + id(accountID))
	e.assertContains(filtered, "Closed Positions")
	e.assertContains(filtered, "4 000.00 PLN")
	e.assertContains(filtered, "&#43;836.00 PLN")
	e.assertContains(filtered, "40.30 PLN")
	e.assertContains(filtered, "&#43;876.30 PLN")
	e.assertContains(filtered, "&#43;21.91%")

	detail := e.mustGet("/investments/positions/" + id(instrumentID) + "?currency=USD&as_of=" + asOf)
	e.assertContains(detail, "USD Closed Inc.")
	e.assertContains(detail, "SELL")
	e.assertContains(detail, "&#43;200.00 USD")
	e.assertContains(detail, "Realized P&amp;L")
}
