package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/shopspring/decimal"

	bondsPkg "pingfin/internal/bonds"

	"pingfin/internal/db"
)

type crudTestEnv struct {
	handler http.Handler
	mgr     *db.DBManager
	locked  *bool
}

func newCrudTestEnv(t *testing.T) *crudTestEnv {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "pingfin.db")
	mgr, _, err := db.OpenInitialized(dbPath)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	locked := false
	srv, err := NewServer(testConfig(dbPath), Options{
		AppVersion: "test-version",
		LockHeld:   func(string) bool { return locked },
		RegisterRoutes: func(s *Server) {
			RegisterBondsRoutes(s, mgr)
			RegisterCRUDRoutes(s, mgr)
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return &crudTestEnv{handler: srv.Handler(), mgr: mgr, locked: &locked}
}

func (e *crudTestEnv) post(t *testing.T, target string, form url.Values, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	return doRequest(e.handler, http.MethodPost, target, headers, strings.NewReader(form.Encode()))
}

func (e *crudTestEnv) get(target string, headers map[string]string) *httptest.ResponseRecorder {
	if headers == nil {
		headers = map[string]string{}
	}
	return doRequest(e.handler, http.MethodGet, target, headers, nil)
}

func (e *crudTestEnv) put(target string, form url.Values, headers map[string]string) *httptest.ResponseRecorder {
	return doRequest(e.handler, http.MethodPut, target, headers, strings.NewReader(form.Encode()))
}

func (e *crudTestEnv) del(target string, headers map[string]string) *httptest.ResponseRecorder {
	return doRequest(e.handler, http.MethodDelete, target, headers, nil)
}

func crudAccountForm(name string) url.Values {
	return url.Values{
		"name": {name}, "broker": {"BrokerX"}, "account_type": {"BROKERAGE"},
		"tax_wrapper": {"IKE"}, "currency": {"PLN"}, "notes": {"note-a"},
		"active": {"false", "true"},
	}
}

func (e *crudTestEnv) mustAccount(t *testing.T, name string) db.Account {
	t.Helper()
	rec := e.post(t, "/accounts", crudAccountForm(name), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "create account")
	rows, err := db.ListAccounts(context.Background(), e.mgr.Queries(), false)
	if err != nil {
		t.Fatalf("ListAccounts: %v", err)
	}
	for _, r := range rows {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("account %q not persisted", name)
	return db.Account{}
}

func (e *crudTestEnv) mustInstrument(t *testing.T, ticker string) db.Instrument {
	t.Helper()
	form := url.Values{
		"ticker": {ticker}, "exchange_mic": {"XWAR"}, "isin": {"PLKETY000011"},
		"name": {"Kety SA"}, "asset_class": {"EQUITY"}, "currency": {"PLN"},
		"yfinance_symbol": {""}, "preferred_provider": {"AUTO"},
	}
	rec := e.post(t, "/instruments", form, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "create instrument")
	rows, err := db.ListInstruments(context.Background(), e.mgr.Queries())
	if err != nil {
		t.Fatalf("ListInstruments: %v", err)
	}
	for _, r := range rows {
		if r.Ticker == ticker {
			return r
		}
	}
	t.Fatalf("instrument %q not persisted", ticker)
	return db.Instrument{}
}

func TestCRUDAccountsCycleAndPartials(t *testing.T) {
	env := newCrudTestEnv(t)

	full := env.get("/accounts", nil)
	assertStatus(t, full, http.StatusOK, "GET /accounts full")
	assertContains(t, full, "<!DOCTYPE html>", `id="crud-workspace"`, "Operations")
	partial := env.get("/accounts", map[string]string{"HX-Request": "true"})
	assertStatus(t, partial, http.StatusOK, "GET /accounts htmx")
	assertNotContains(t, partial, "<!DOCTYPE html>")
	assertContains(t, partial, `id="crud-workspace"`)
	targetOnly := env.get("/accounts", map[string]string{"HX-Target": "crud-workspace"})
	assertStatus(t, targetOnly, http.StatusOK, "GET /accounts HX-Target only")
	assertNotContains(t, targetOnly, "<!DOCTYPE html>")
	assertContains(t, targetOnly, `id="crud-workspace"`)

	acc := env.mustAccount(t, "Main IKE")

	edit := env.get(fmt.Sprintf("/accounts/%d/edit", acc.ID), bondsHTMXHeaders)
	assertStatus(t, edit, http.StatusOK, "GET account edit")
	assertContains(t, edit, "Main IKE", `hx-put="/accounts/`+strconv.FormatInt(acc.ID, 10)+`"`)

	upd := crudAccountForm("Renamed IKE")
	rec := env.post(t, fmt.Sprintf("/accounts/%d", acc.ID), upd, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "POST account update")
	assertContains(t, rec, "Account updated", "Renamed IKE", "Saved changes to &#34;Renamed IKE&#34;.")
	rec = env.put(fmt.Sprintf("/accounts/%d", acc.ID), crudAccountForm("Put IKE"), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "PUT account update")
	assertContains(t, rec, "Put IKE", "Saved changes to &#34;Put IKE&#34;.")

	missing := env.get("/accounts/999999/edit", bondsHTMXHeaders)
	assertStatus(t, missing, http.StatusNotFound, "GET missing account edit")

	rec = env.post(t, fmt.Sprintf("/accounts/%d/delete", acc.ID), url.Values{}, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "POST account delete")
	assertContains(t, rec, "Account deleted", "Removed &#34;Put IKE&#34;.")
	assertNotContains(t, rec, fmt.Sprintf(`hx-delete="/accounts/%d?`, acc.ID))

	acc2 := env.mustAccount(t, "Second Cash")
	rec = env.del(fmt.Sprintf("/accounts/%d", acc2.ID), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "DELETE account")
	assertContains(t, rec, "Account deleted", "Removed &#34;Second Cash&#34;.")
	assertNotContains(t, rec, fmt.Sprintf(`hx-delete="/accounts/%d?`, acc2.ID))
}

func TestCRUDInstrumentsCycle(t *testing.T) {
	env := newCrudTestEnv(t)
	inst := env.mustInstrument(t, "KTY")

	edit := env.get(fmt.Sprintf("/instruments/%d/edit", inst.ID), bondsHTMXHeaders)
	assertStatus(t, edit, http.StatusOK, "GET instrument edit")
	assertContains(t, edit, "KTY", "Kety SA", "PLKETY000011")

	form := url.Values{
		"ticker": {"KTY2"}, "exchange_mic": {"XWAR"}, "isin": {"PLKETY000011"},
		"name": {"Kety Renamed"}, "asset_class": {"EQUITY"}, "currency": {"PLN"},
		"preferred_provider": {"AUTO"},
	}
	rec := env.post(t, fmt.Sprintf("/instruments/%d", inst.ID), form, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "update instrument")
	assertContains(t, rec, "Instrument updated", "Kety Renamed", "yf:KTY2.WA")

	rec = env.del(fmt.Sprintf("/instruments/%d", inst.ID), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "delete instrument")
	assertContains(t, rec, "Instrument deleted")
}

func TestCRUDInstrumentCryptoAndUnsupportedSymbolDisplay(t *testing.T) {
	env := newCrudTestEnv(t)
	cryptoForm := url.Values{
		"ticker": {"BITCOIN"}, "exchange_mic": {"XXXX"}, "isin": {""},
		"name": {"BITCOIN"}, "asset_class": {"OTHER"}, "currency": {"PLN"},
		"yfinance_symbol": {""}, "preferred_provider": {"AUTO"},
	}
	rec := env.post(t, "/instruments", cryptoForm, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "create crypto instrument")
	assertContains(t, rec, "yf:BTC-USD", "(auto)")

	unknownForm := url.Values{
		"ticker": {"UNKNOWN"}, "exchange_mic": {"XXXX"}, "isin": {""},
		"name": {"Unknown Asset"}, "asset_class": {"OTHER"}, "currency": {"PLN"},
		"yfinance_symbol": {""}, "preferred_provider": {"AUTO"},
	}
	rec = env.post(t, "/instruments", unknownForm, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "create unsupported instrument")
	assertContains(t, rec, "no auto symbol", "Set yfinance symbol or choose MANUAL")
	assertNotContains(t, rec, "yf:UNKNOWN")

	rows, err := db.ListInstruments(context.Background(), env.mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	var cryptoID int64
	for _, row := range rows {
		if row.Ticker == "BITCOIN" {
			cryptoID = row.ID
		}
	}
	if cryptoID == 0 {
		t.Fatal("crypto instrument not persisted")
	}
	updateForm := url.Values{
		"ticker": {"BITCOIN"}, "exchange_mic": {"XXXX"}, "isin": {""},
		"name": {"BITCOIN"}, "asset_class": {"CRYPTO"}, "currency": {"PLN"},
		"yfinance_symbol": {"BTC-PLN"}, "preferred_provider": {"AUTO"},
	}
	rec = env.post(t, fmt.Sprintf("/instruments/%d", cryptoID), updateForm, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "update crypto override")
	assertContains(t, rec, "Instrument updated", "yf:BTC-PLN")
	assertNotContains(t, rec, "yf:BTC-USD")
	inst, err := db.GetInstrument(context.Background(), env.mgr.Queries(), cryptoID)
	if err != nil || inst == nil {
		t.Fatalf("GetInstrument: %v", err)
	}
	if inst.AssetClass != "CRYPTO" || inst.YfinanceSymbol == nil || *inst.YfinanceSymbol != "BTC-PLN" {
		t.Fatalf("updated instrument = %+v", inst)
	}
}

func TestCRUDTransactionsCycle(t *testing.T) {
	env := newCrudTestEnv(t)
	acc := env.mustAccount(t, "Tx Account")
	inst := env.mustInstrument(t, "KTY")

	form := url.Values{
		"account_id": {strconv.FormatInt(acc.ID, 10)}, "instrument_id": {strconv.FormatInt(inst.ID, 10)},
		"tx_type": {"BUY"}, "trade_date": {"2026-01-15"}, "settlement_date": {""},
		"currency": {"PLN"}, "quantity": {"10"}, "price": {"120.00"},
		"gross_amount": {"1200.00"}, "fee": {"5.00"}, "tax": {"0.00"},
		"net_amount": {""}, "fx_rate": {""}, "notes": {"manual buy"},
	}
	rec := env.post(t, "/transactions", form, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "create transaction")
	assertContains(t, rec, "Transaction saved", "2026-01-15", "BUY")

	txs, _, _, err := db.ListTransactionsPage(context.Background(), env.mgr.Queries(), db.TransactionPageFilter{}, db.PageParams{Page: 1, PerPage: 10})
	if err != nil || len(txs) != 1 {
		t.Fatalf("ListTransactionsPage: %v len=%d", err, len(txs))
	}
	tx := txs[0]

	if tx.NetAmount.String() != "1195" && tx.NetAmount.String() != "1195.00" {
		t.Fatalf("net = %s, want 1195", tx.NetAmount.String())
	}

	edit := env.get(fmt.Sprintf("/transactions/%d/edit", tx.ID), bondsHTMXHeaders)
	assertStatus(t, edit, http.StatusOK, "GET transaction edit")
	assertContains(t, edit, "1200.00", "manual buy")

	form.Set("quantity", "5")
	form.Set("gross_amount", "600.00")
	rec = env.put(fmt.Sprintf("/transactions/%d", tx.ID), form, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "PUT transaction update")
	assertContains(t, rec, "Transaction updated")

	rec = env.del(fmt.Sprintf("/accounts/%d", acc.ID), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusConflict, "delete referenced account")
	assertContains(t, rec, "Account has linked records", "Tx Account", "Delete account and all linked records")
	assertNotContains(t, rec, "Cannot delete this account", "banner-error")

	rec = env.post(t, fmt.Sprintf("/transactions/%d/delete", tx.ID), url.Values{}, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "delete transaction")
	assertContains(t, rec, "Transaction deleted")
}

func TestCRUDCashBalancesAndManualPricesCycle(t *testing.T) {
	env := newCrudTestEnv(t)
	acc := env.mustAccount(t, "Cash Holder")
	inst := env.mustInstrument(t, "KTY")

	cbForm := url.Values{
		"account_id": {strconv.FormatInt(acc.ID, 10)}, "currency": {"PLN"},
		"as_of_date": {"2026-02-01"}, "balance": {"12345.67"}, "notes": {"stmt"},
	}
	rec := env.post(t, "/cash-balances", cbForm, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "create cash balance")
	assertContains(t, rec, "Cash balance saved", "12345.67")

	cbs, _, _, err := db.ListCashBalancesPage(context.Background(), env.mgr.Queries(), db.CashBalancePageFilter{}, db.PageParams{Page: 1, PerPage: 10})
	if err != nil || len(cbs) != 1 {
		t.Fatalf("ListCashBalancesPage: %v len=%d", err, len(cbs))
	}
	edit := env.get(fmt.Sprintf("/cash-balances/%d/edit", cbs[0].ID), bondsHTMXHeaders)
	assertStatus(t, edit, http.StatusOK, "GET cash balance edit")
	assertContains(t, edit, "12345.67")

	cbForm.Set("balance", "999.00")
	rec = env.post(t, fmt.Sprintf("/cash-balances/%d", cbs[0].ID), cbForm, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "update cash balance")
	assertContains(t, rec, "Cash balance updated", "999.00")

	mpForm := url.Values{
		"instrument_id": {strconv.FormatInt(inst.ID, 10)}, "price_date": {"2026-02-01"},
		"price": {"121.50"}, "currency": {"PLN"}, "notes": {"override"},
	}
	rec = env.post(t, "/manual-prices", mpForm, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "create manual price")
	assertContains(t, rec, "Manual price saved", "121.50")

	mps, _, _, err := db.ListManualPricesPage(context.Background(), env.mgr.Queries(), db.ManualPricePageFilter{}, db.PageParams{Page: 1, PerPage: 10})
	if err != nil || len(mps) != 1 {
		t.Fatalf("ListManualPricesPage: %v len=%d", err, len(mps))
	}
	edit = env.get(fmt.Sprintf("/manual-prices/%d/edit", mps[0].ID), bondsHTMXHeaders)
	assertStatus(t, edit, http.StatusOK, "GET manual price edit")
	assertContains(t, edit, "121.50")

	mpForm.Set("price", "122.00")
	rec = env.put(fmt.Sprintf("/manual-prices/%d", mps[0].ID), mpForm, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "update manual price")
	assertContains(t, rec, "Manual price updated")

	rec = env.del(fmt.Sprintf("/manual-prices/%d", mps[0].ID), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "delete manual price")
	assertContains(t, rec, "Manual price deleted")

	rec = env.del(fmt.Sprintf("/cash-balances/%d", cbs[0].ID), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "delete cash balance")
	assertContains(t, rec, "Cash balance deleted")
}

func TestCRUDValidationErrors(t *testing.T) {
	env := newCrudTestEnv(t)

	form := crudAccountForm("")
	rec := env.post(t, "/accounts", form, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusUnprocessableEntity, "account missing name")
	assertContains(t, rec, "name is required")

	txForm := url.Values{
		"account_id": {"abc"}, "tx_type": {"BUY"}, "trade_date": {"2026-01-15"},
		"currency": {"PLN"}, "quantity": {"1"}, "price": {"10"},
	}
	rec = env.post(t, "/transactions", txForm, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusUnprocessableEntity, "transaction bad account_id")
	assertContains(t, rec, "account_id must be a valid integer")

	instForm := url.Values{
		"ticker": {"KTY"}, "exchange_mic": {"XWAR"}, "isin": {"BAD"},
		"name": {"Bad"}, "asset_class": {"EQUITY"}, "currency": {"PLN"},
	}
	rec = env.post(t, "/instruments", instForm, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusUnprocessableEntity, "instrument bad isin")
	assertContains(t, rec, "ISIN must be 12")

	rec = env.post(t, "/accounts/999999", crudAccountForm(""), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusNotFound, "update missing account")
}

func TestCRUDTransactionsBondsTab(t *testing.T) {
	env := newCrudTestEnv(t)

	full := env.get("/transactions/bonds", nil)
	assertStatus(t, full, http.StatusOK, "GET /transactions/bonds full")
	assertContains(t, full, "<!DOCTYPE html>", `id="crud-workspace"`, "/transactions/bonds", "Bonds")

	partial := env.get("/transactions/bonds", bondsCRUDHTMXHeaders)
	assertStatus(t, partial, http.StatusOK, "GET /transactions/bonds htmx")
	assertNotContains(t, partial, "<!DOCTYPE html>")
	assertContains(t, partial, `id="crud-workspace"`)

	rec := env.post(t, "/bonds/purchases", tosPurchaseForm(), bondsHeaders(map[string]string{"HX-Request": "true", "HX-Target": "crud-workspace", "view": "crud"}))
	_ = rec
	withLot := env.get("/transactions/bonds", bondsCRUDHTMXHeaders)
	assertStatus(t, withLot, http.StatusOK, "GET /transactions/bonds with lot")
	assertContains(t, withLot, "TOS1027")
}

func TestCRUDAccountsPaginationAndSearch(t *testing.T) {
	env := newCrudTestEnv(t)
	for i := 1; i <= 12; i++ {
		env.mustAccount(t, fmt.Sprintf("Acc%02d", i))
	}
	rec := env.get("/accounts", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "accounts page1")
	assertContains(t, rec, "Showing 1–10 of 12", "Acc01", "Acc10")
	assertNotContains(t, rec, "Acc11")

	rec = env.get("/accounts?page=2", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "accounts page2")
	assertContains(t, rec, "Showing 11–12 of 12", "Acc11", "Acc12")
	assertNotContains(t, rec, "Acc01")

	rec = env.get("/accounts?search=Acc12", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "accounts search")
	assertContains(t, rec, "Showing 1–1 of 1", "Acc12")
	assertNotContains(t, rec, "Acc11")

	rec = env.get("/accounts?per_page=5&page=3", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "accounts per_page")
	assertContains(t, rec, "Showing 11–12 of 12", "Acc11")
}

func TestCRUDTransactionsPaginationAndFilters(t *testing.T) {
	env := newCrudTestEnv(t)
	acc := env.mustAccount(t, "Pg Tx Account")
	acc2 := env.mustAccount(t, "Pg Tx Account2")
	inst := env.mustInstrument(t, "KTY")
	for i := 1; i <= 12; i++ {
		txType := "BUY"
		if i == 12 {
			txType = "SELL"
		}
		_, err := db.CreateTransaction(context.Background(), env.mgr.Queries(), db.TransactionInput{
			AccountID: acc.ID, InstrumentID: &inst.ID, TxType: txType,
			TradeDate: fmt.Sprintf("2026-01-%02d", i), Currency: "PLN",
			Quantity: decimal.NewFromInt(1), Price: decimal.NewFromInt(10),
			GrossAmount: decimal.NewFromInt(10),
		})
		if err != nil {
			t.Fatalf("seed tx %d: %v", i, err)
		}
	}
	_ = acc2

	rec := env.get("/transactions", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "tx page1")
	assertContains(t, rec, "Showing 1–10 of 12", "2026-01-12", "2026-01-03")
	assertNotContains(t, rec, "2026-01-01")

	rec = env.get("/transactions?page=2", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "tx page2")
	assertContains(t, rec, "Showing 11–12 of 12", "2026-01-01")
	assertNotContains(t, rec, "2026-01-12")

	rec = env.get("/transactions?tx_type=SELL", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "tx type filter")
	assertContains(t, rec, "Showing 1–1 of 1", "2026-01-12")
	assertNotContains(t, rec, "Showing 1–10 of 12")

	rec = env.get("/transactions?search=KTY", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "tx search")
	assertContains(t, rec, "Showing 1–10 of 12")

	rec = env.get(fmt.Sprintf("/transactions?account_id=%d&date_from=2026-01-10&date_to=2026-01-11", acc.ID), bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "tx account+date filter")
	assertContains(t, rec, "Showing 1–2 of 2", "2026-01-10", "2026-01-11")
	assertNotContains(t, rec, "2026-01-12")

	rec = env.get(fmt.Sprintf("/transactions?account_id=%d", acc2.ID), bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "tx other account filter")
	assertContains(t, rec, "Showing 0–0 of 0")
}

func TestCRUDCashBalancesAndManualPricesPagination(t *testing.T) {
	env := newCrudTestEnv(t)
	acc := env.mustAccount(t, "Pg Cash Account")
	inst := env.mustInstrument(t, "KTY")
	for i := 1; i <= 11; i++ {
		if _, err := db.CreateCashBalance(context.Background(), env.mgr.Queries(), db.CashBalanceInput{
			AccountID: acc.ID, Currency: "PLN", AsOfDate: fmt.Sprintf("2026-02-%02d", i),
			Balance: decimal.NewFromInt(int64(i)),
		}); err != nil {
			t.Fatalf("seed cb %d: %v", i, err)
		}
		if _, err := db.CreateManualPrice(context.Background(), env.mgr.Queries(), db.ManualPriceInput{
			InstrumentID: inst.ID, PriceDate: fmt.Sprintf("2026-03-%02d", i),
			Price: decimal.NewFromInt(100), Currency: "PLN",
		}); err != nil {
			t.Fatalf("seed mp %d: %v", i, err)
		}
	}

	rec := env.get("/cash-balances", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "cb page1")
	assertContains(t, rec, "Showing 1–10 of 11", "2026-02-11")
	assertNotContains(t, rec, "2026-02-01")

	rec = env.get("/cash-balances?currency=EUR", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "cb currency filter")
	assertContains(t, rec, "Showing 0–0 of 0")

	rec = env.get("/cash-balances?date_from=2026-02-05&date_to=2026-02-06", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "cb date filter")
	assertContains(t, rec, "Showing 1–2 of 2")

	rec = env.get("/manual-prices", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "mp page1")
	assertContains(t, rec, "Showing 1–10 of 11", "2026-03-11")

	rec = env.get("/manual-prices?search=KTY&date_from=2026-03-01&date_to=2026-03-02", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "mp search+date filter")
	assertContains(t, rec, "Showing 1–2 of 2")
}

func TestCRUD_BondsSeriesFilterAndPagination(t *testing.T) {
	env := newCrudTestEnv(t)
	ctx := context.Background()
	for i := 1; i <= 12; i++ {
		form := tosPurchaseForm()
		form.Set("emission_code", fmt.Sprintf("TOS26%02d", i))
		form.Set("purchase_date", fmt.Sprintf("2026-01-%02d", i))
		form.Set("view", "crud")
		rec := env.post(t, "/bonds/purchases", form, bondsCRUDHTMXHeaders)
		assertStatus(t, rec, http.StatusOK, "seed TOS lot")
	}

	for i := 1; i <= 12; i++ {
		ym := fmt.Sprintf("2025-%02d", i)
		if i == 1 {
			ym = "2024-12"
		}
		if err := bondsPkg.UpsertCPIMonthly(ctx, env.mgr.Queries(), ym, 490, ""); err != nil {
			t.Fatalf("seed cpi: %v", err)
		}
	}

	rec := env.get("/transactions/bonds?series=TOS", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "bonds series TOS page1")
	assertContains(t, rec, "Showing 1–10 of 12", "<strong>TOS2612</strong>")
	assertNotContains(t, rec, "<strong>TOS2601</strong>")

	rec = env.get("/transactions/bonds?series=TOS&page=2", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "bonds series TOS page2")
	assertContains(t, rec, "Showing 11–12 of 12", "<strong>TOS2601</strong>")
	assertNotContains(t, rec, "<strong>TOS2612</strong>")

	rec = env.get("/transactions/bonds?series=tos&search=TOS2603", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "bonds emission search")
	assertContains(t, rec, "Showing 1–1 of 1", "TOS2603")

	rec = env.get("/transactions/bonds?series=TOS&wrapper=IKE", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "bonds wrapper filter (none)")
	assertContains(t, rec, "Showing 0–0 of 0")

	rec = env.get("/transactions/bonds?series=TOS&status=active", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "bonds status active")
	assertContains(t, rec, "Showing 1–10 of 12")

	rec = env.get("/transactions/bonds?series=TOS&status=redeemed", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "bonds status redeemed")
	assertContains(t, rec, "Showing 0–0 of 0")

	rec = env.get("/transactions/bonds?series=TOS&cpi_page=2", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "bonds cpi page2")
	assertContains(t, rec, "Showing 11–12 of 12")

	rec = env.get("/transactions/bonds?series=EDO", bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "bonds series EDO empty")
	assertContains(t, rec, "Showing 0–0 of 0")
}

func TestCRUDUXOverhaulContracts(t *testing.T) {
	env := newCrudTestEnv(t)
	acc := env.mustAccount(t, "USD Broker")

	usdForm := crudAccountForm("USD Broker")
	usdForm.Set("currency", "USD")
	rec := env.put(fmt.Sprintf("/accounts/%d", acc.ID), usdForm, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "update account USD")

	list := env.get("/transactions", bondsHTMXHeaders)
	assertStatus(t, list, http.StatusOK, "tx list collapsed")
	listBody := list.Body.String()
	panelIdx := strings.Index(listBody, `id="tx-form-panel"`)
	if panelIdx < 0 {
		t.Fatalf("missing tx-form-panel in list")
	}
	if strings.Contains(listBody[panelIdx:panelIdx+160], "\n    open") || strings.Contains(listBody[panelIdx:panelIdx+160], " open") {
		t.Fatalf("expected tx-form-panel collapsed by default:\n%s", listBody[panelIdx:panelIdx+160])
	}

	openNew := env.get("/transactions?new=1", bondsHTMXHeaders)
	assertStatus(t, openNew, http.StatusOK, "tx list ?new=1")
	openBody := openNew.Body.String()
	panelIdx = strings.Index(openBody, `id="tx-form-panel"`)
	if panelIdx < 0 || !strings.Contains(openBody[panelIdx:panelIdx+180], "open") {
		t.Fatalf("expected tx-form-panel open on ?new=1")
	}

	filtered := env.get(fmt.Sprintf("/transactions?account_id=%d", acc.ID), bondsHTMXHeaders)
	assertStatus(t, filtered, http.StatusOK, "tx filtered by account")
	assertContains(t, filtered, "crud-filters--active", "1 active",
		fmt.Sprintf(`<option value="%d" data-currency="USD" selected>`, acc.ID),
		`value="USD"`)

	badTx := url.Values{
		"account_id": {"abc"}, "tx_type": {"BUY"}, "trade_date": {"2026-01-15"},
		"currency": {"PLN"}, "quantity": {"1"}, "price": {"10"},
	}
	errRes := env.post(t, "/transactions", badTx, bondsCRUDHTMXHeaders)
	assertStatus(t, errRes, http.StatusUnprocessableEntity, "tx validation error")
	errBody := errRes.Body.String()
	panelIdx = strings.Index(errBody, `id="tx-form-panel"`)
	if panelIdx < 0 || !strings.Contains(errBody[panelIdx:panelIdx+180], "open") {
		t.Fatalf("expected tx-form-panel open on 422")
	}

	tx, err := db.CreateTransaction(context.Background(), env.mgr.Queries(), db.TransactionInput{
		AccountID: acc.ID, TxType: "DEPOSIT", TradeDate: "2026-02-10", Currency: "USD",
		Quantity: decimal.Zero, Price: decimal.Zero, GrossAmount: decimal.NewFromInt(500),
		Notes: "wire transfer",
	})
	if err != nil {
		t.Fatalf("seed tx: %v", err)
	}
	edit := env.get(fmt.Sprintf("/transactions/%d/edit?tx_type=DEPOSIT&page=1&per_page=10", tx.ID), bondsHTMXHeaders)
	assertStatus(t, edit, http.StatusOK, "tx edit")
	assertContains(t, edit, "crud-panel--editing", `class="is-editing"`, "btn-edit-active",
		"wire transfer", "badge-tx-in", `hx-get="/transactions?page=1&amp;per_page=10&amp;tx_type=DEPOSIT"`)

	bondForm := tosPurchaseForm()
	bondForm.Set("view", "crud")
	bondRes := env.post(t, "/bonds/purchases", bondForm, bondsCRUDHTMXHeaders)
	assertStatus(t, bondRes, http.StatusOK, "bonds crud create keeps tabs")
	assertContains(t, bondRes, `class="tab-bar"`, `class="bonds-subnav"`, "TOS1027")

	cpiSearch := env.get("/transactions/bonds?cpi_search=2025", bondsHTMXHeaders)
	assertStatus(t, cpiSearch, http.StatusOK, "bonds cpi_search opens panel")
	cpiBody := cpiSearch.Body.String()
	cpiIdx := strings.Index(cpiBody, `id="bond-cpi-panel"`)
	if cpiIdx < 0 || !strings.Contains(cpiBody[cpiIdx:cpiIdx+160], "open") {
		t.Fatalf("expected bond-cpi-panel open when cpi_search is active")
	}
}
