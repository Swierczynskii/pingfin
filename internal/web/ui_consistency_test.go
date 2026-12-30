package web

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shopspring/decimal"

	bondsPkg "pingfin/internal/bonds"
	"pingfin/internal/db"
)

func newConsistencyTestServer(t *testing.T, lang string) (*Server, *db.DBManager) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "pingfin.db")
	mgr, _, err := db.OpenInitialized(dbPath)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	if lang == "" {
		lang = db.UILanguageEN
	}
	srv, err := NewServer(testConfig(dbPath), Options{
		AppVersion: "test-version",
		LockHeld:   func(string) bool { return false },
		UILanguage: func(context.Context) string { return lang },
		RegisterRoutes: func(s *Server) {
			RegisterDashboardRoutes(s, mgr)
			RegisterInvestmentsRoutes(s, mgr)
			RegisterBondsRoutes(s, mgr)
			RegisterCRUDRoutes(s, mgr)
			RegisterSettingsOpsRoutes(s, mgr)
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return srv, mgr
}

func assertStrContains(t *testing.T, haystack string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(haystack, want) {
			t.Errorf("expected content to contain %q", want)
		}
	}
}

func TestUIConsistencyStaticAndTemplateContracts(t *testing.T) {
	appCSS, err := os.ReadFile("static/css/app.css")
	if err != nil {
		t.Fatalf("read app.css: %v", err)
	}
	if !strings.Contains(string(appCSS), "grid-template-columns: repeat(5, minmax(0, 1fr));") {
		t.Error("app.css .mobile-nav should use repeat(5, minmax(0, 1fr))")
	}
	if strings.Contains(string(appCSS), "repeat(6, minmax(0, 1fr))") {
		t.Error("app.css .mobile-nav should not use repeat(6, minmax(0, 1fr))")
	}

	bondsCSS, err := os.ReadFile("static/css/bonds.css")
	if err != nil {
		t.Fatalf("read bonds.css: %v", err)
	}
	if strings.Contains(string(bondsCSS), ".form-field input,") {
		t.Error("bonds.css should not duplicate .form-field input/select styles")
	}

	dashTmpl, err := os.ReadFile("templates/partials/dashboard_content.html")
	if err != nil {
		t.Fatalf("read dashboard_content.html: %v", err)
	}
	if strings.Contains(string(dashTmpl), `href="/bonds/cpi"`) {
		t.Error("dashboard_content.html must not link to nonexistent /bonds/cpi")
	}
	if !strings.Contains(string(dashTmpl), `href="/transactions/bonds?cpi=1"`) {
		t.Error("dashboard_content.html should link missing CPI badge to /transactions/bonds?cpi=1")
	}

	bondDetailTmpl, err := os.ReadFile("templates/bonds/partials/detail_content.html")
	if err != nil {
		t.Fatalf("read detail_content.html: %v", err)
	}
	for _, hex := range []string{"#2a6f5b", "#435b7c", "#9a8f82"} {
		if strings.Contains(string(bondDetailTmpl), hex) {
			t.Errorf("detail_content.html should not contain hardcoded hex %s", hex)
		}
	}
	assertStrContains(t, string(bondDetailTmpl), "legend-item", "legend-swatch", "var(--color-series-celadon)", "hx-confirm=", "btn-danger-quiet", "summary-strip", "data-bond-detail-range")

	bondDetailJS, err := os.ReadFile("static/js/bond-detail.js")
	if err != nil {
		t.Fatalf("read bond-detail.js: %v", err)
	}
	for _, hex := range []string{"#2a6f5b", "#435b7c", "#9a8f82"} {
		if strings.Contains(string(bondDetailJS), hex) {
			t.Errorf("bond-detail.js should not contain hardcoded hex %s", hex)
		}
	}
	assertStrContains(t, string(bondDetailJS), "PingFinCharts.readTokens()", "PingFinCharts.syncRangeButtons")
}

func TestUIConsistencyPagesHeadersPrivacyAndHierarchy(t *testing.T) {
	srv, mgr := newConsistencyTestServer(t, db.UILanguageEN)
	ctx := context.Background()
	acc, err := db.CreateAccount(ctx, mgr.Queries(), db.AccountInput{
		Name: "IKE Broker", Broker: "BOSSA", AccountType: "BROKERAGE", TaxWrapper: "IKE", Currency: "PLN",
	})
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	inst, err := db.CreateInstrument(ctx, mgr.Queries(), db.InstrumentInput{
		ExchangeMIC: "XWAR", Ticker: "CDR", Name: "CD Projekt", AssetClass: "EQUITY", Currency: "PLN",
	})
	if err != nil {
		t.Fatalf("CreateInstrument: %v", err)
	}
	if _, err := db.CreateTransaction(ctx, mgr.Queries(), db.TransactionInput{
		AccountID: acc.ID, InstrumentID: &inst.ID, TxType: "BUY", TradeDate: "2026-01-10",
		Quantity: decimal.RequireFromString("10"), Price: decimal.RequireFromString("150"),
		GrossAmount: decimal.RequireFromString("1500"), Currency: "PLN",
	}); err != nil {
		t.Fatalf("CreateTransaction: %v", err)
	}
	if _, err := db.CreateCashBalance(ctx, mgr.Queries(), db.CashBalanceInput{
		AccountID: acc.ID, Currency: "PLN", AsOfDate: "2026-01-10", Balance: decimal.RequireFromString("500.00"),
	}); err != nil {
		t.Fatalf("CreateCashBalance: %v", err)
	}
	if _, err := db.CreateManualPrice(ctx, mgr.Queries(), db.ManualPriceInput{
		InstrumentID: inst.ID, PriceDate: "2026-01-10", Price: decimal.RequireFromString("160.00"), Currency: "PLN",
	}); err != nil {
		t.Fatalf("CreateManualPrice: %v", err)
	}
	lot, err := bondsPkg.CreateBondPurchase(ctx, mgr.Queries(), bondsPkg.BondPurchaseInput{
		EmissionCode: "EDO0136", SeriesType: bondsPkg.SeriesEDO, PurchaseDate: bondsPkg.Date(2026, 1, 5),
		Quantity: 10, PurchasePriceMinor: 10000, TaxWrapper: bondsPkg.TaxIKE,
		FirstPeriodRateBps: 680, MarginBps: 200, EarlyRedemptionFeeMinor: 200,
	})
	if err != nil {
		t.Fatalf("CreateBondPurchase: %v", err)
	}

	h := srv.Handler()
	for _, path := range []string{"/", "/investments", "/bonds", "/operations", "/transactions", "/accounts", "/instruments", "/cash-balances", "/manual-prices", "/transactions/bonds", "/import", "/settings", "/ops"} {
		rec := doRequest(h, http.MethodGet, path, nil, nil)
		assertStatus(t, rec, http.StatusOK, "GET "+path)
		assertContains(t, rec, `<header class="page-header">`, `id="pingfin-confirm-dialog"`)
	}

	invBody := doRequest(h, http.MethodGet, "/investments", nil, nil).Body.String()
	heroIdx := strings.Index(invBody, `class="hero-metric"`)
	if heroIdx < 0 {
		t.Errorf("investments missing hero-metric")
	}
	if strings.Contains(invBody, `class="limit-tracker"`) {
		t.Errorf("investments should not render limit-tracker after moving limits to /operations")
	}
	opsBody := doRequest(h, http.MethodGet, "/operations", nil, nil).Body.String()
	if !strings.Contains(opsBody, `class="limit-tracker"`) {
		t.Errorf("operations should render limit-tracker")
	}

	posRec := doRequest(h, http.MethodGet, "/investments/positions/1", nil, nil)
	assertContains(t, posRec, `class="hero-metric"`, `class="summary-strip"`)

	bondOverviewRec := doRequest(h, http.MethodGet, "/bonds", nil, nil)
	assertContains(t, bondOverviewRec, `data-bonds-range="1M"`, `data-cpi-range="1M"`, `aria-pressed="true"`)

	bondDetailRec := doRequest(h, http.MethodGet, "/bonds/1", nil, nil)
	assertContains(t, bondDetailRec, `class="hero-metric"`, `class="summary-strip"`, `data-bond-detail-range="1M"`)

	txRec := doRequest(h, http.MethodGet, "/transactions", nil, nil)
	txBody := txRec.Body.String()
	assertContains(t, txRec, `data-tx-form`, `data-tx-trade-field`, `privacy-mask`, `name="instrument_id"`, `data-auto-submit`)
	if strings.Index(txBody, `id="tx-search"`) > strings.Index(txBody, `id="tx-acc-f"`) {
		t.Error("transactions filter bar should place search input first")
	}

	cbRec := doRequest(h, http.MethodGet, "/cash-balances", nil, nil)
	cbBody := cbRec.Body.String()
	assertContains(t, cbRec, `id="cb-search"`, `privacy-mask`, `data-auto-submit`)
	if strings.Index(cbBody, `id="cb-search"`) > strings.Index(cbBody, `id="cb-acc-f"`) {
		t.Error("cash-balances filter bar should place search input first")
	}

	mpRec := doRequest(h, http.MethodGet, "/manual-prices", nil, nil)
	assertContains(t, mpRec, `privacy-mask`, `data-auto-submit`)

	bondsCrudRec := doRequest(h, http.MethodGet, "/transactions/bonds", nil, nil)
	bondsCrudBody := bondsCrudRec.Body.String()
	assertContains(t, bondsCrudRec, `privacy-mask`, `name="redemption_search"`, `name="redemption_type"`, `name="redemption_per_page"`, `/bonds/purchases/1/edit`)
	if strings.Index(bondsCrudBody, `id="bond-search-f"`) > strings.Index(bondsCrudBody, `id="bond-series-f"`) {
		t.Error("bonds filter bar should place search input first")
	}
	_ = lot
}

func TestUIConsistencyCRUDFiltersSortingBondEditAndPLBanners(t *testing.T) {
	srv, mgr := newConsistencyTestServer(t, db.UILanguagePL)
	ctx := context.Background()
	h := srv.Handler()

	form := url.Values{
		"name":         {"Alpha IKE"},
		"broker":       {"BOSSA"},
		"account_type": {"BROKERAGE"},
		"tax_wrapper":  {"IKE"},
		"currency":     {"PLN"},
		"active":       {"true"},
	}
	rec := doRequest(h, http.MethodPost, "/accounts", bondsCRUDHTMXHeaders, strings.NewReader(form.Encode()))
	assertStatus(t, rec, http.StatusOK, "create account PL")
	assertContains(t, rec, "Zapisano: Konto")

	form2 := url.Values{
		"name":         {"Zeta Cash"},
		"broker":       {"mBank"},
		"account_type": {"CASH"},
		"tax_wrapper":  {"STANDARD"},
		"currency":     {"PLN"},
		"active":       {"false"},
	}
	rec = doRequest(h, http.MethodPost, "/accounts", bondsCRUDHTMXHeaders, strings.NewReader(form2.Encode()))
	assertStatus(t, rec, http.StatusOK, "create second account")

	filteredRec := doRequest(h, http.MethodGet, "/accounts?tax_wrapper=IKE&active=active", bondsCRUDHTMXHeaders, nil)
	assertContains(t, filteredRec, "Alpha IKE")
	assertNotContains(t, filteredRec, "Zeta Cash")

	sorted := doRequest(h, http.MethodGet, "/accounts?sort=name&dir=desc", bondsCRUDHTMXHeaders, nil).Body.String()
	if strings.Index(sorted, "Zeta Cash") > strings.Index(sorted, "Alpha IKE") {
		t.Error("accounts sort=name&dir=desc should list Zeta Cash before Alpha IKE")
	}

	lot, err := bondsPkg.CreateBondPurchase(ctx, mgr.Queries(), bondsPkg.BondPurchaseInput{
		EmissionCode: "EDO0236", SeriesType: bondsPkg.SeriesEDO, PurchaseDate: bondsPkg.Date(2026, 2, 1),
		Quantity: 10, PurchasePriceMinor: 10000, TaxWrapper: bondsPkg.TaxStandard,
		FirstPeriodRateBps: 660, MarginBps: 200, EarlyRedemptionFeeMinor: 200,
	})
	if err != nil {
		t.Fatalf("CreateBondPurchase: %v", err)
	}

	editFormRec := doRequest(h, http.MethodGet, "/bonds/purchases/1/edit?as_of=2026-04-15", bondsCRUDHTMXHeaders, nil)
	assertStatus(t, editFormRec, http.StatusOK, "GET bond edit form")
	assertContains(t, editFormRec, `action="/bonds/purchases/1/edit"`, `EDO0236`, `data-crud-editing`)

	badEdit := url.Values{
		"view":              {"crud"},
		"as_of":             {"2026-04-15"},
		"emission_code":     {"EDO0236"},
		"series_type":       {"EDO"},
		"purchase_date":     {"2026-02-01"},
		"quantity":          {"0"},
		"purchase_price":    {"100.00"},
		"tax_wrapper":       {"STANDARD"},
		"first_period_rate": {"6.60"},
		"margin":            {"2.00"},
	}
	badRec := doRequest(h, http.MethodPost, "/bonds/purchases/1/edit", bondsCRUDHTMXHeaders, strings.NewReader(badEdit.Encode()))
	assertStatus(t, badRec, http.StatusUnprocessableEntity, "invalid bond edit")
	assertContains(t, badRec, `is-invalid`, `field-error`)

	goodEdit := badEdit
	goodEdit.Set("quantity", "15")
	goodRec := doRequest(h, http.MethodPost, "/bonds/purchases/1/edit", bondsCRUDHTMXHeaders, strings.NewReader(goodEdit.Encode()))
	assertStatus(t, goodRec, http.StatusOK, "valid bond edit")
	assertContains(t, goodRec, "Zaktualizowano pakiet obligacji", "15 / 15")
	_ = lot
}
