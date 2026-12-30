package web

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/bonds"
	"pingfin/internal/db"
)

func dashDec(t *testing.T, s string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(s)
	if err != nil {
		t.Fatalf("decimal %q: %v", s, err)
	}
	return d
}

func dashDecPtr(t *testing.T, s string) *decimal.Decimal {
	t.Helper()
	d := dashDec(t, s)
	return &d
}

func dashMust(t *testing.T, err error, what string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

type dashSeedIDs struct {
	handler  http.Handler
	instID   int64
	tosLotID int64
	edoLotID int64
	mgr      *db.DBManager
}

func dashSeedServer(t *testing.T) *dashSeedIDs {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "dashboard.db")
	mgr, _, err := db.OpenInitialized(dbPath)
	dashMust(t, err, "OpenInitialized")
	t.Cleanup(func() { _ = mgr.Close() })
	ctx := context.Background()
	q := mgr.Queries()
	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := mgr.DB().ExecContext(ctx, sql, args...); err != nil {
			t.Fatalf("seed %s: %v", sql, err)
		}
	}

	cashAcc, err := db.CreateAccount(ctx, q, db.AccountInput{Name: "mBank Oszczędnościowe", Broker: "mBank", AccountType: "CASH", TaxWrapper: "STANDARD", Currency: "PLN"})
	dashMust(t, err, "CreateAccount cash")
	brokerAcc, err := db.CreateAccount(ctx, q, db.AccountInput{Name: "XTB IKE", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "IKE", Currency: "USD"})
	dashMust(t, err, "CreateAccount broker")
	bondAcc, err := db.CreateAccount(ctx, q, db.AccountInput{Name: "PKO Obligacje", Broker: "PKO BP", AccountType: "BOND", TaxWrapper: "STANDARD", Currency: "PLN"})
	dashMust(t, err, "CreateAccount bond")

	for _, cb := range []db.CashBalanceInput{
		{AccountID: cashAcc.ID, AsOfDate: "2026-01-10", Currency: "PLN", Balance: dashDec(t, "5000.00")},
		{AccountID: cashAcc.ID, AsOfDate: "2026-06-01", Currency: "PLN", Balance: dashDec(t, "8000.00")},
		{AccountID: brokerAcc.ID, AsOfDate: "2026-06-01", Currency: "USD", Balance: dashDec(t, "500.00")},
	} {
		_, err := db.CreateCashBalance(ctx, q, cb)
		dashMust(t, err, "CreateCashBalance")
	}

	isin := "IE00B4L5Y983"
	inst, err := db.CreateInstrument(ctx, q, db.InstrumentInput{ISIN: &isin, ExchangeMIC: "XAMS", Ticker: "IWDA", Name: "iShares Core MSCI World UCITS ETF", AssetClass: "ETF", Currency: "USD"})
	dashMust(t, err, "CreateInstrument")
	_, err = db.CreateTransaction(ctx, q, db.TransactionInput{
		AccountID: brokerAcc.ID, InstrumentID: &inst.ID, TxType: "BUY", TradeDate: "2026-01-10",
		Quantity: dashDec(t, "10"), GrossAmount: dashDec(t, "1000.00"), NetAmount: dashDecPtr(t, "1000.00"), Currency: "USD",
	})
	dashMust(t, err, "CreateTransaction")
	_, err = db.CreateManualPrice(ctx, q, db.ManualPriceInput{InstrumentID: inst.ID, PriceDate: "2026-06-14", Price: dashDec(t, "120.00"), Currency: "USD"})
	dashMust(t, err, "CreateManualPrice")

	mustExec("INSERT INTO fx_rates (rate_date, currency, rate_e6, table_no, source) VALUES ('2026-01-02', 'USD', 4000000, '001/A/NBP', 'NBP')")
	mustExec("INSERT INTO fx_rates (rate_date, currency, rate_e6, table_no, source) VALUES ('2026-06-15', 'USD', 4000000, '001/A/NBP', 'NBP')")
	mustExec("INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source) VALUES (?, '2026-01-10', 100000000, 'USD', 'YFINANCE')", inst.ID)
	mustExec("INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source) VALUES (?, '2026-06-14', 100000000, 'USD', 'YFINANCE')", inst.ID)
	mustExec("INSERT INTO etl_runs (job_type, status, trigger_source, started_at, finished_at) VALUES ('ALL', 'succeeded', 'UI', '2026-06-15T08:00:00Z', '2026-06-15T08:02:10Z')")

	tosID, err := bonds.CreateBondPurchase(ctx, q, bonds.BondPurchaseInput{
		AccountID: &bondAcc.ID, EmissionCode: "TOS0129", SeriesType: bonds.SeriesTOS, PurchaseDate: time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC),
		Quantity: 100, PurchasePriceMinor: 10000, TaxWrapper: bonds.TaxStandard,
		FirstPeriodRateBps: 595, MarginBps: 0, EarlyRedemptionFeeMinor: 100,
	})
	dashMust(t, err, "CreateBondPurchase TOS")
	edoID, err := bonds.CreateBondPurchase(ctx, q, bonds.BondPurchaseInput{
		AccountID: &bondAcc.ID, EmissionCode: "EDO0135", SeriesType: bonds.SeriesEDO, PurchaseDate: time.Date(2025, 1, 10, 0, 0, 0, 0, time.UTC),
		Quantity: 50, PurchasePriceMinor: 10000, TaxWrapper: bonds.TaxIKE,
		FirstPeriodRateBps: 660, MarginBps: 200, EarlyRedemptionFeeMinor: 300,
	})
	dashMust(t, err, "CreateBondPurchase EDO")

	srv, err := NewServer(testConfig(dbPath), Options{
		AppVersion: "test-version",
		RegisterRoutes: func(s *Server) {
			RegisterDashboardRoutes(s, mgr)
		},
	})
	dashMust(t, err, "NewServer")
	return &dashSeedIDs{handler: srv.Handler(), instID: inst.ID, tosLotID: tosID, edoLotID: edoID, mgr: mgr}
}

func dashGet(t *testing.T, h http.Handler, target string, htmx bool) (int, string) {
	t.Helper()
	headers := map[string]string{}
	if htmx {
		headers["HX-Request"] = "true"
	}
	rec := doRequest(h, http.MethodGet, target, headers, nil)
	return rec.Code, rec.Body.String()
}

func TestDashboardPopulatedFullAndHTMX(t *testing.T) {
	ids := dashSeedServer(t)

	code, body := dashGet(t, ids.handler, "/?currency=PLN&as_of=2026-06-15", false)
	if code != http.StatusOK {
		t.Fatalf("full PLN status=%d body=%s", code, body)
	}
	for _, want := range []string{
		"<!DOCTYPE html>", "IWDA", "TOS0129", "EDO0135",
		fmt.Sprintf("/investments/positions/%d?currency=PLN", ids.instID),
		fmt.Sprintf("/bonds/%d", ids.tosLotID),
		fmt.Sprintf("/bonds/%d", ids.edoLotID),
		"/cash-balances", "2026-06-14", "2026-06-15",
		"Missing CPI", "data-inflation-toggle",
		"Cost Basis (CPI-adjusted, PLN)", "Cost Basis (CPI-adjusted, __CCY__)",
		"/static/css/dashboard.css?v=test-version",
		"/static/vendor/lightweight-charts.standalone.production.js",
		"/static/js/dashboard.js?v=test-version",
		"/static/js/dashboard-allocation.js?v=test-version",
		"data-chart-hover",
		"/dashboard/history.json?currency=PLN&amp;as_of=2026-06-15",
		"to display the CPI-adjusted cost basis line.",

		`style="left: `, "heatmap-tier--",
		`data-allocation-legend="treemap"`,
		`data-allocation-legend="donut"`,
		"1M change:",
		"0% / no 1M data",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("full body missing %q", want)
		}
	}
	allocJS, err := os.ReadFile(filepath.Join("static", "js", "dashboard-allocation.js"))
	dashMust(t, err, "read dashboard-allocation.js")
	if !strings.Contains(string(allocJS), "data-allocation-legend") {
		t.Error("dashboard-allocation.js missing data-allocation-legend")
	}
	if strings.Contains(body, "ZgotmplZ") {
		t.Errorf("full body contains ZgotmplZ (sanitized style): %s", body)
	}
	dashboardJS, err := os.ReadFile(filepath.Join("static", "js", "dashboard.js"))
	dashMust(t, err, "read dashboard.js")
	if !strings.Contains(string(dashboardJS), "computeInflationAdjustedCostBasisSeries") {
		t.Error("dashboard.js missing computeInflationAdjustedCostBasisSeries")
	}
	if strings.Contains(string(dashboardJS), "computeInflationAdjustedSeries") {
		t.Errorf("legacy JS name present")
	}
	if strings.Contains(body, "Inflation-adjusted (") {
		t.Errorf("stale real-cost-basis label present")
	}

	code, body = dashGet(t, ids.handler, "/?currency=USD&as_of=2026-06-15", true)
	if code != http.StatusOK {
		t.Fatalf("htmx USD status=%d body=%s", code, body)
	}
	if strings.Contains(body, "<!DOCTYPE html>") {
		t.Errorf("HTMX body must not be a full page")
	}
	for _, want := range []string{
		`Reporting in <strong class="mono">USD</strong>`,
		"1 200.00 USD", "2 500.00 USD",
		"Cost Basis (CPI-adjusted, USD)",
		fmt.Sprintf("/investments/positions/%d?currency=USD", ids.instID),
	} {
		if !strings.Contains(body, want) {
			t.Errorf("htmx USD body missing %q", want)
		}
	}

	code, body = dashGet(t, ids.handler, "/?currency=EUR&as_of=2026-06-15", true)
	if code != http.StatusOK || !strings.Contains(body, `Reporting in <strong class="mono">PLN</strong>`) {
		t.Errorf("currency=EUR fallback code=%d body snippet=%s", code, body[:min(400, len(body))])
	}
	code, body = dashGet(t, ids.handler, "/?currency=usd&as_of=2026-06-15", true)
	if code != http.StatusOK || !strings.Contains(body, `Reporting in <strong class="mono">USD</strong>`) {
		t.Errorf("currency=usd code=%d", code)
	}

	code, _ = dashGet(t, ids.handler, "/?as_of=not-a-date", false)
	if code != http.StatusBadRequest {
		t.Errorf("invalid as_of / status=%d want 400", code)
	}
	code, _ = dashGet(t, ids.handler, "/dashboard/history.json?as_of=not-a-date", false)
	if code != http.StatusBadRequest {
		t.Errorf("invalid as_of history status=%d want 400", code)
	}
}

func dashGoldenServer(t *testing.T, lang string) http.Handler {
	t.Helper()
	src := filepath.Join("..", "..", "testdata", "golden", "fixture.db")
	data, err := os.ReadFile(src)
	dashMust(t, err, "read golden fixture")
	dbPath := filepath.Join(t.TempDir(), "fixture.db")
	dashMust(t, os.WriteFile(dbPath, data, 0o600), "copy golden fixture")
	mgr, _, err := db.OpenInitialized(dbPath)
	dashMust(t, err, "OpenInitialized golden copy")
	t.Cleanup(func() { _ = mgr.Close() })
	opts := Options{
		AppVersion: "test-version",
		RegisterRoutes: func(s *Server) {
			RegisterDashboardRoutes(s, mgr)
		},
	}
	if lang == "pl" {
		opts.UILanguage = func(context.Context) string { return "pl" }
	}
	srv, err := NewServer(testConfig(dbPath), opts)
	dashMust(t, err, "NewServer golden")
	return srv.Handler()
}

type dashGoldenPoint struct {
	Date        string `json:"date"`
	Total       string `json:"total"`
	Cash        string `json:"cash"`
	Investments string `json:"investments"`
	Bonds       string `json:"bonds"`
	CostBasis   string `json:"cost_basis"`
}

func dashFloatEq(t *testing.T, label string, got float64, wantStr string) {
	t.Helper()
	want, err := decimal.NewFromString(wantStr)
	dashMust(t, err, "parse golden "+label)
	wantF, _ := want.Float64()
	if got != wantF {
		t.Errorf("%s = %v, want %v (%s)", label, got, wantF, wantStr)
	}
}

func TestDashboardGoldenHistoryJSON(t *testing.T) {
	goldenData, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden", "net_worth.json"))
	dashMust(t, err, "read net_worth golden")
	var golden struct {
		AsOf    string `json:"as_of"`
		Reports map[string]struct {
			CPIMonthly map[string]int64  `json:"cpi_monthly"`
			History    []dashGoldenPoint `json:"history"`
		} `json:"reports"`
	}
	dashMust(t, json.Unmarshal(goldenData, &golden), "decode golden")

	h := dashGoldenServer(t, "en")
	for _, ccy := range []string{"PLN", "USD"} {
		rec := doRequest(h, http.MethodGet, fmt.Sprintf("/dashboard/history.json?currency=%s&as_of=%s", ccy, golden.AsOf), nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s history status=%d body=%s", ccy, rec.Code, rec.Body.String())
		}
		var payload struct {
			Currency   string           `json:"currency"`
			AsOf       string           `json:"as_of"`
			CPIMonthly map[string]int64 `json:"cpi_monthly"`
			Series     []struct {
				Time        string  `json:"time"`
				Total       float64 `json:"total"`
				CostBasis   float64 `json:"cost_basis"`
				Cash        float64 `json:"cash"`
				Investments float64 `json:"investments"`
				Bonds       float64 `json:"bonds"`
			} `json:"series"`
		}
		dashMust(t, json.Unmarshal(rec.Body.Bytes(), &payload), "decode "+ccy)
		want := golden.Reports[ccy]
		if payload.Currency != ccy || payload.AsOf != golden.AsOf {
			t.Fatalf("%s header %+v", ccy, payload)
		}
		if len(payload.CPIMonthly) != len(want.CPIMonthly) {
			t.Fatalf("%s cpi len=%d want %d", ccy, len(payload.CPIMonthly), len(want.CPIMonthly))
		}
		for ym, v := range want.CPIMonthly {
			if payload.CPIMonthly[ym] != v {
				t.Errorf("%s cpi[%s]=%d want %d", ccy, ym, payload.CPIMonthly[ym], v)
			}
		}
		if len(payload.Series) != len(want.History) {
			t.Fatalf("%s series len=%d want %d", ccy, len(payload.Series), len(want.History))
		}
		for i, wp := range want.History {
			got := payload.Series[i]
			if got.Time != wp.Date {
				t.Errorf("%s series[%d].time=%q want %q", ccy, i, got.Time, wp.Date)
			}
			dashFloatEq(t, ccy+" total "+wp.Date, got.Total, wp.Total)
			dashFloatEq(t, ccy+" cost_basis "+wp.Date, got.CostBasis, wp.CostBasis)
			dashFloatEq(t, ccy+" cash "+wp.Date, got.Cash, wp.Cash)
			dashFloatEq(t, ccy+" investments "+wp.Date, got.Investments, wp.Investments)
			dashFloatEq(t, ccy+" bonds "+wp.Date, got.Bonds, wp.Bonds)
		}
	}

	rec := doRequest(h, http.MethodGet, "/dashboard/history.json?as_of="+golden.AsOf, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"currency":"PLN"`) {
		t.Fatalf("default currency code=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestDashboardGoldenFullHTMXEnPl(t *testing.T) {
	hEn := dashGoldenServer(t, "en")
	code, body := dashGet(t, hEn, "/?currency=PLN&as_of=2025-12-31", false)
	if code != http.StatusOK {
		t.Fatalf("golden EN full status=%d body=%s", code, body)
	}
	for _, want := range []string{
		"<!DOCTYPE html>", "Net Worth", "76 313.03 PLN",
		"2025-12-31", "data-inflation-toggle",
		"/dashboard/history.json?currency=PLN&amp;as_of=2025-12-31",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("golden EN full missing %q", want)
		}
	}
	code, body = dashGet(t, hEn, "/?currency=USD&as_of=2025-12-31", true)
	if code != http.StatusOK || strings.Contains(body, "<!DOCTYPE html>") {
		t.Fatalf("golden EN htmx code=%d doctype=%v", code, strings.Contains(body, "<!DOCTYPE html>"))
	}
	if !strings.Contains(body, `Reporting in <strong class="mono">USD</strong>`) {
		t.Errorf("golden EN htmx USD missing reporting label")
	}

	hPl := dashGoldenServer(t, "pl")
	for _, htmx := range []bool{false, true} {
		code, body = dashGet(t, hPl, "/?currency=PLN&as_of=2025-12-31", htmx)
		if code != http.StatusOK {
			t.Fatalf("golden PL htmx=%v status=%d body=%s", htmx, code, body)
		}
		if htmx && strings.Contains(body, "<!DOCTYPE html>") {
			t.Errorf("PL htmx must be partial")
		}
		if !htmx && !strings.Contains(body, "<!DOCTYPE html>") {
			t.Errorf("PL full must contain doctype")
		}
		for _, want := range []string{"Wartość netto", "Koszt zakupu zwaloryzowany CPI (PLN)"} {
			if !strings.Contains(body, want) {
				t.Errorf("golden PL htmx=%v missing %q", htmx, want)
			}
		}

		if !htmx && !strings.Contains(body, "Koszt zakupu zwaloryzowany CPI (__CCY__)") {
			t.Errorf("golden PL full missing __CCY__ variant")
		}
		if strings.Contains(body, "Skorygowane o inflację") {
			t.Errorf("golden PL stale label present")
		}
	}
}

func TestDashboardAllocationBreakdownModes(t *testing.T) {
	ids := dashSeedServer(t)
	for _, ccy := range []string{"PLN", "USD"} {
		code, body := dashGet(t, ids.handler, fmt.Sprintf("/?currency=%s&as_of=2026-06-15", ccy), false)
		if code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", ccy, code, body)
		}
		for _, want := range []string{
			`data-allocation-mode="assets"`, `data-allocation-mode="pillars"`,
			`data-allocation-mode="currency"`, `data-allocation-mode="wrapper"`,
			`data-allocation-mode-panel="assets"`, `data-allocation-mode-panel="pillars"`,
			`data-allocation-mode-panel="currency"`, `data-allocation-mode-panel="wrapper"`,
			`data-view-disabled-title`,
			"Assets", "Pillars", "Currency Exposure", "Tax Wrapper",
			"Group by:", "View:", "Range:", "Series:", "Currency:",
			"PLN", "USD", "Standard", "IKE",
			"/static/js/dashboard-allocation.js",
			"fill: var(--color-series-", "background-color: var(--color-series-",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s body missing %q", ccy, want)
			}
		}
	}
	allocJS, err := os.ReadFile(filepath.Join("static", "js", "dashboard-allocation.js"))
	dashMust(t, err, "read dashboard-allocation.js")
	for _, want := range []string{"pingfin.allocationMode", "applyAllocationMode", "aria-disabled", "viewDisabledTitle"} {
		if !strings.Contains(string(allocJS), want) {
			t.Errorf("dashboard-allocation.js missing %q", want)
		}
	}
	code, body := dashGet(t, ids.handler, "/?currency=PLN&as_of=2026-06-15", true)
	if code != http.StatusOK || strings.Contains(body, "<!DOCTYPE html>") {
		t.Fatalf("htmx status=%d", code)
	}
	for _, want := range []string{`data-allocation-mode="currency"`, "Currency Exposure", "IKE"} {
		if !strings.Contains(body, want) {
			t.Errorf("htmx body missing %q", want)
		}
	}
	hPl := dashGoldenServer(t, "pl")
	code, body = dashGet(t, hPl, "/?currency=PLN&as_of=2025-12-31", true)
	if code != http.StatusOK {
		t.Fatalf("PL status=%d", code)
	}
	for _, want := range []string{"Aktywa", "Filary", "Waluty", "Opakowania", "Ekspozycja walutowa", "Opakowanie podatkowe", "Grupuj:", "Widok:", "Okres:", "Serie:", "Waluta:"} {
		if !strings.Contains(body, want) {
			t.Errorf("PL body missing %q", want)
		}
	}
	css, err := os.ReadFile(filepath.Join("static", "css", "dashboard.css"))
	dashMust(t, err, "read dashboard.css")
	for _, want := range []string{".allocation-mode-panel[hidden]", ".allocation-panel[hidden]", ".allocation-breakdown-title"} {
		if !strings.Contains(string(css), want) {
			t.Errorf("dashboard.css missing %q", want)
		}
	}
	for _, forbid := range []string{".allocation-view-group[hidden]", ".allocation-view-cluster[hidden]"} {
		if strings.Contains(string(css), forbid) {
			t.Errorf("dashboard.css should not hide %q", forbid)
		}
	}
}

func TestDashboardAllocationDonutSVGNoSpan(t *testing.T) {
	ids := dashSeedServer(t)
	code, body := dashGet(t, ids.handler, "/?currency=PLN&as_of=2026-06-15", false)
	if code != http.StatusOK {
		t.Fatalf("status=%d body=%s", code, body)
	}
	parts := strings.Split(body, `class="donut-svg"`)
	if len(parts) < 5 {
		t.Fatalf("expected at least 4 donut SVGs, got %d", len(parts)-1)
	}
	for i := 1; i < len(parts); i++ {
		end := strings.Index(parts[i], "</svg>")
		if end == -1 {
			t.Fatalf("donut SVG %d missing closing tag", i)
		}
		svgInner := parts[i][:end]
		if !strings.Contains(svgInner, "<path") {
			t.Errorf("donut SVG %d missing <path element", i)
		}
		if strings.Contains(svgInner, "<span") {
			t.Errorf("donut SVG %d contains invalid <span element inside <svg>", i)
		}
	}
	for _, panelID := range []string{
		`id="allocation-mode-panel-currency"`,
		`id="allocation-mode-panel-wrapper"`,
	} {
		idx := strings.Index(body, panelID)
		if idx == -1 {
			t.Fatalf("missing panel %s", panelID)
		}
		section := body[idx:]
		svgStart := strings.Index(section, `class="donut-svg"`)
		if svgStart == -1 {
			t.Fatalf("panel %s missing donut-svg", panelID)
		}
		svgEnd := strings.Index(section[svgStart:], "</svg>")
		if svgEnd == -1 {
			t.Fatalf("panel %s missing closing svg tag", panelID)
		}
		svgInner := section[svgStart : svgStart+svgEnd]
		if !strings.Contains(svgInner, `<g`) || !strings.Contains(svgInner, `class="donut-slice-link"`) {
			t.Errorf("panel %s donut SVG missing <g class=\"donut-slice-link\">", panelID)
		}
	}
}

func TestDashboardEmptyDB(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "empty.db")
	mgr, _, err := db.OpenInitialized(dbPath)
	dashMust(t, err, "OpenInitialized empty")
	defer func() { _ = mgr.Close() }()
	srv, err := NewServer(testConfig(dbPath), Options{
		AppVersion: "test-version",
		RegisterRoutes: func(s *Server) {
			RegisterDashboardRoutes(s, mgr)
		},
	})
	dashMust(t, err, "NewServer empty")
	h := srv.Handler()

	code, body := dashGet(t, h, "/", false)
	if code != http.StatusOK {
		t.Fatalf("empty full status=%d body=%s", code, body)
	}
	for _, want := range []string{
		"<!DOCTYPE html>", "Net Worth", "0.00 PLN", "/import",
		"/cash-balances", "/static/css/dashboard.css",
		"/static/vendor/lightweight-charts.standalone.production.js",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("empty full missing %q", want)
		}
	}
	if strings.Contains(body, "Wartość netto") {
		t.Errorf("empty EN body contains PL title")
	}

	code, body = dashGet(t, h, "/", true)
	if code != http.StatusOK || strings.Contains(body, "<!DOCTYPE html>") {
		t.Fatalf("empty htmx code=%d", code)
	}
	if !strings.Contains(body, "0.00 PLN") {
		t.Errorf("empty htmx missing 0.00 PLN")
	}

	rec := doRequest(h, http.MethodGet, "/dashboard/history.json?currency=PLN&as_of=2026-06-15", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty history status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Currency   string            `json:"currency"`
		AsOf       string            `json:"as_of"`
		CPIMonthly map[string]int64  `json:"cpi_monthly"`
		Series     []json.RawMessage `json:"series"`
	}
	dashMust(t, json.Unmarshal(rec.Body.Bytes(), &payload), "decode empty history")
	if payload.CPIMonthly == nil || len(payload.CPIMonthly) != 0 {
		t.Errorf("empty cpi=%v want {}", payload.CPIMonthly)
	}
	if payload.Series == nil || len(payload.Series) != 0 {
		t.Errorf("empty series=%v want []", payload.Series)
	}

	if !strings.Contains(rec.Body.String(), `"cpi_monthly":{}`) || !strings.Contains(rec.Body.String(), `"series":[]`) {
		t.Errorf("empty history raw=%s", rec.Body.String())
	}
}

func TestDashboardCPIToggleDisabledInPillarsMode(t *testing.T) {
	ids := dashSeedServer(t)
	code, body := dashGet(t, ids.handler, "/?currency=PLN&as_of=2026-06-15", false)
	if code != http.StatusOK {
		t.Fatalf("full status=%d body=%s", code, body)
	}
	for _, want := range []string{

		`data-inflation-toggle aria-pressed="false" aria-disabled="false"`,
		`data-cpi-disabled-title="CPI adjustment is only available in Total mode"`,
		`dashboard-cpi-note`,

		"cpiPillarsDisabled",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("pin-32lx body missing %q", want)
		}
	}

	dashboardJS, err := os.ReadFile(filepath.Join("static", "js", "dashboard.js"))
	dashMust(t, err, "read dashboard.js")
	for _, want := range []string{
		"syncInflationToggleForMode",
		"savedShowInflation",
		"inflationBtn.disabled = true",
		`inflationBtn.setAttribute("aria-disabled", "true")`,
		"inflationBtn.disabled = false",
		`inflationBtn.setAttribute("aria-disabled", "false")`,
		"dataset.cpiDisabledTitle",
		`activeMode === "pillars"`,
		`showInflation && activeMode !== "pillars"`,
		"if (savedShowInflation === null)",
		"showInflation = savedShowInflation;",
		"savedShowInflation = null;",
		`cpiNote.hidden = true;`,
	} {
		if !strings.Contains(string(dashboardJS), want) {
			t.Errorf("pin-32lx JS missing %q", want)
		}
	}

	css, err := os.ReadFile(filepath.Join("static", "css", "app.css"))
	dashMust(t, err, "read app.css")
	for _, want := range []string{
		".chart-mode-btn:disabled",
		`.chart-mode-btn[aria-disabled="true"]`,
		"cursor: not-allowed;",
		"opacity: 0.55;",
		"--color-ink-muted",
	} {
		if !strings.Contains(string(css), want) {
			t.Errorf("app.css missing %q", want)
		}
	}

	hPl := dashGoldenServer(t, "pl")
	code, body = dashGet(t, hPl, "/?currency=PLN&as_of=2025-12-31", true)
	if code != http.StatusOK {
		t.Fatalf("PL htmx status=%d", code)
	}
	if !strings.Contains(body, `data-cpi-disabled-title="Korekta CPI jest dostępna tylko w trybie Łącznie"`) {
		t.Errorf("PL body missing localized CPI pillars tooltip")
	}
}

func TestDashboardChartLegendSyncsWithRenderedSeries(t *testing.T) {
	ids := dashSeedServer(t)
	code, body := dashGet(t, ids.handler, "/?currency=PLN&as_of=2026-06-15", false)
	if code != http.StatusOK {
		t.Fatalf("full status=%d body=%s", code, body)
	}
	for _, want := range []string{
		`data-legend-series="total"`,
		`data-legend-series="cost" hidden`,
		`data-legend-series="real" hidden`,
		`data-legend-series="investments" hidden`,
		`data-legend-series="bonds" hidden`,
		`data-legend-series="cash" hidden`,
		"Investments",
		"/static/js/dashboard.js",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("pin-lei3 body missing %q", want)
		}
	}
	dashboardJS, err := os.ReadFile(filepath.Join("static", "js", "dashboard.js"))
	dashMust(t, err, "read dashboard.js")
	for _, want := range []string{
		"syncChartLegend",
		`renderedSeries.push("investments", "bonds", "cash")`,
		`renderedSeries.push("total")`,
		`renderedSeries.push("cost")`,
		`renderedSeries.push("real")`,
		"syncChartLegend(renderedSeries)",
		"syncChartLegend([])",
		"color: seriesIndigo,",
		"I18N.investments",
	} {
		if !strings.Contains(string(dashboardJS), want) {
			t.Errorf("pin-lei3 dashboard.js missing %q", want)
		}
	}

	invIdx := strings.Index(body, `data-legend-series="investments"`)
	if invIdx < 0 {
		t.Fatalf("pin-lei3 investments legend item missing")
	}
	invItem := body[invIdx:]
	if end := strings.Index(invItem, "</span>"); end >= 0 {
		invItem = invItem[:end]
	}
	if !strings.Contains(invItem, "var(--color-series-indigo)") {
		t.Errorf("pin-lei3 investments legend swatch = %q, want indigo token", invItem)
	}
	if strings.Contains(invItem, "--color-series-slate") {
		t.Errorf("pin-lei3 investments legend swatch still slate: %q", invItem)
	}

	css, err := os.ReadFile(filepath.Join("static", "css", "app.css"))
	dashMust(t, err, "read app.css")
	for _, want := range []string{
		".chart-controls-row > .chart-control-group",
		"border: 1px solid var(--color-border-subtle);",
		"background-color: var(--color-bg-subtle);",
		".legend-item[hidden]",
		"display: none;",
	} {
		if !strings.Contains(string(css), want) {
			t.Errorf("app.css missing %q", want)
		}
	}
}

var dashHeroPerfRe = regexp.MustCompile(`<span class="mono[^"]*">([^<]+)</span>`)

func dashHeroPerfValues(t *testing.T, heroHTML string) []float64 {
	t.Helper()
	var out []float64
	for _, m := range dashHeroPerfRe.FindAllStringSubmatch(heroHTML, -1) {
		s := strings.TrimSpace(strings.ReplaceAll(m[1], "&#43;", "+"))
		s = strings.TrimSuffix(s, "%")
		v, err := strconv.ParseFloat(s, 64)
		dashMust(t, err, "parse hero percent "+m[1])
		out = append(out, v)
	}
	return out
}

func TestDashboardHeroShowsWholePortfolioTWRAndCAGR(t *testing.T) {
	ids := dashSeedServer(t)
	code, body := dashGet(t, ids.handler, "/?currency=PLN&as_of=2026-06-15", false)
	if code != http.StatusOK {
		t.Fatalf("status=%d body=%s", code, body)
	}
	for _, want := range []string{
		`class="hero-performance"`, "TWR", "CAGR",
		`aria-label="Whole portfolio performance"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}

	heroIdx := strings.Index(body, "hero-performance")
	rest := body[heroIdx:]
	if end := strings.Index(rest, "</section>"); end >= 0 {
		rest = rest[:end]
	}
	values := dashHeroPerfValues(t, rest)
	if len(values) != 2 {
		t.Fatalf("hero performance values = %v, want [TWR CAGR]", values)
	}
	if math.Abs(values[0]-6.96) > 0.1 {
		t.Errorf("hero TWR = %.2f%%, want +6.96%% (buy treated as inflow, no ~+75%% jump)", values[0])
	}
	if math.Abs(values[1]-4.83) > 0.1 {
		t.Errorf("hero CAGR = %.2f%%, want +4.83%%", values[1])
	}

	code, body = dashGet(t, ids.handler, "/?currency=USD&as_of=2026-06-15", true)
	if code != http.StatusOK || !strings.Contains(body, "hero-performance") {
		t.Fatalf("USD htmx code=%d missing hero-performance", code)
	}
	heroIdx = strings.Index(body, "hero-performance")
	rest = body[heroIdx:]
	if end := strings.Index(rest, "</section>"); end >= 0 {
		rest = rest[:end]
	}
	usdValues := dashHeroPerfValues(t, rest)
	if len(usdValues) != 2 || math.Abs(usdValues[0]-6.96) > 0.1 || math.Abs(usdValues[1]-4.83) > 0.1 {
		t.Errorf("USD hero values = %v, want [+6.96 +4.83]", usdValues)
	}
}

func TestDashboardRangePillsAndPeriodSummary(t *testing.T) {
	ids := dashSeedServer(t)
	code, body := dashGet(t, ids.handler, "/?currency=PLN&as_of=2026-06-15", false)
	if code != http.StatusOK {
		t.Fatalf("GET / code=%d", code)
	}
	for _, rKey := range []string{"1M", "3M", "YTD", "1Y", "3Y", "5Y", "ALL"} {
		needle := fmt.Sprintf(`data-range="%s"`, rKey)
		if !strings.Contains(body, needle) {
			t.Errorf("missing range pill %s", needle)
		}
	}
	for _, want := range []string{
		`class="chart-mode-btn is-active" data-range="ALL" aria-pressed="true"`,
		`id="dashboard-period-summary"`,
		`id="dashboard-period-delta"`,
		`id="dashboard-period-delta-pct"`,
		`id="dashboard-period-twr"`,
		"/static/js/dashboard.js",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard missing %q", want)
		}
	}
	dashboardJS, err := os.ReadFile(filepath.Join("static", "js", "dashboard.js"))
	dashMust(t, err, "read dashboard.js")
	for _, want := range []string{"rebaseTwrSeries", "syncRangeButtons"} {
		if !strings.Contains(string(dashboardJS), want) {
			t.Errorf("dashboard.js missing %q", want)
		}
	}

	code, raw := dashGet(t, ids.handler, "/dashboard/history.json?currency=PLN&as_of=2026-06-15", false)
	if code != http.StatusOK {
		t.Fatalf("GET /dashboard/history.json code=%d", code)
	}
	var payload struct {
		Series []struct {
			Time   string   `json:"time"`
			TwrPct *float64 `json:"twr_pct"`
		} `json:"series"`
	}
	dashMust(t, json.Unmarshal([]byte(raw), &payload), "unmarshal history")
	if len(payload.Series) == 0 {
		t.Fatalf("expected non-empty history series")
	}
	last := payload.Series[len(payload.Series)-1]
	if last.TwrPct == nil {
		t.Fatalf("expected last history point twr_pct to be populated")
	}
	if math.Abs(*last.TwrPct-6.96) > 0.1 {
		t.Errorf("last history twr_pct = %.2f%%, want +6.96%%", *last.TwrPct)
	}

	code, partial := dashGet(t, ids.handler, "/?currency=USD&as_of=2026-06-15", true)
	if code != http.StatusOK {
		t.Fatalf("HTMX GET / code=%d", code)
	}
	if !strings.Contains(partial, `data-range="YTD"`) || !strings.Contains(partial, `id="dashboard-period-twr"`) {
		t.Errorf("HTMX dashboard partial missing range pills or period summary")
	}
}

func TestDashboardRebalancePreviewOnlyOnSubmit(t *testing.T) {
	ids := dashSeedServer(t)
	code, body := dashGet(t, ids.handler, "/?currency=PLN&as_of=2026-06-15", false)
	if code != http.StatusOK {
		t.Fatalf("GET / code=%d", code)
	}

	inputIdx := strings.Index(body, `id="rebalance-new-cash"`)
	if inputIdx < 0 {
		t.Fatalf("missing rebalance-new-cash input")
	}
	inputStart := strings.LastIndex(body[:inputIdx], "<input")
	inputEnd := strings.Index(body[inputIdx:], ">")
	if inputStart < 0 || inputEnd < 0 {
		t.Fatalf("could not isolate rebalance-new-cash input tag")
	}
	inputTag := body[inputStart : inputIdx+inputEnd+1]
	for _, attr := range []string{"hx-post", "hx-trigger", "hx-target", "hx-swap", "hx-include"} {
		if strings.Contains(inputTag, attr) {
			t.Errorf("rebalance-new-cash input must not carry %s: %s", attr, inputTag)
		}
	}

	for _, formID := range []string{"rebalance-preview-form", "rebalance-targets-form"} {
		formIdx := strings.Index(body, `id="`+formID+`"`)
		if formIdx < 0 {
			t.Fatalf("missing %s", formID)
		}
		formStart := strings.LastIndex(body[:formIdx], "<form")
		formEnd := strings.Index(body[formIdx:], ">")
		if formStart < 0 || formEnd < 0 {
			t.Fatalf("could not isolate %s tag", formID)
		}
		formTag := body[formStart : formIdx+formEnd+1]
		action := "/dashboard/rebalance-preview"
		if formID == "rebalance-targets-form" {
			action = "/dashboard/rebalance-targets"
		}
		for _, want := range []string{
			`action="` + action + `"`,
			`hx-post="` + action + `"`,
			`hx-target="#rebalance-panel"`,
			`hx-swap="outerHTML"`,
		} {
			if !strings.Contains(formTag, want) {
				t.Errorf("%s form missing %q: %s", formID, want, formTag)
			}
		}
	}
}

func TestDashboardMonthlyReturnsHeatmap(t *testing.T) {
	ids := dashSeedServer(t)

	code, body := dashGet(t, ids.handler, "/?currency=PLN&as_of=2026-06-15", false)
	if code != http.StatusOK {
		t.Fatalf("EN GET / status=%d body=%s", code, body)
	}
	for _, want := range []string{
		`class="heatmap-table"`,
		"Monthly &amp; Yearly Net Worth Returns",
		"Total-portfolio compounded monthly TWR (%) — investments, bonds &amp; cash",
		"<th>Jan</th>",
		"<th>Dec</th>",
		`<th class="heatmap-ytd-col">YTD</th>`,
		`<td class="heatmap-year-col">2026</td>`,
		`<td class="heatmap-year-col">2025</td>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("EN dashboard missing %q", want)
		}
	}

	code, usdPartial := dashGet(t, ids.handler, "/?currency=USD&as_of=2026-06-15", true)
	if code != http.StatusOK {
		t.Fatalf("USD HTMX GET / status=%d", code)
	}
	if !strings.Contains(usdPartial, `class="heatmap-table"`) || !strings.Contains(usdPartial, `<td class="heatmap-year-col">2026</td>`) {
		t.Errorf("USD HTMX dashboard missing heatmap table")
	}

	hPl := dashGoldenServer(t, "pl")
	code, plBody := dashGet(t, hPl, "/?currency=PLN&as_of=2025-12-31", false)
	if code != http.StatusOK {
		t.Fatalf("PL GET / status=%d", code)
	}
	for _, want := range []string{
		`class="heatmap-table"`,
		"Miesięczne i roczne stopy zwrotu wartości netto",
		"Skumulowany miesięczny TWR całego portfela (%) — inwestycje, obligacje i gotówka",
		"<th>Sty</th>",
		"<th>Gru</th>",
		`<th class="heatmap-ytd-col">YTD</th>`,
		`<td class="heatmap-year-col">2025</td>`,
		`<td class="heatmap-year-col">2024</td>`,
	} {
		if !strings.Contains(plBody, want) {
			t.Errorf("PL dashboard missing %q", want)
		}
	}

	appCSS, err := os.ReadFile(filepath.Join("static", "css", "app.css"))
	dashMust(t, err, "read app.css")
	for _, want := range []string{".heatmap-table", ".heatmap-cell--pos-1", ".heatmap-cell--neg-1"} {
		if !strings.Contains(string(appCSS), want) {
			t.Errorf("app.css missing shared heatmap rule %q", want)
		}
	}
}

func TestDashboardMonthlyReturnsHeatmapEmptyAndBondsOnly(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "empty_dash.db")
	mgr, _, err := db.OpenInitialized(dbPath)
	dashMust(t, err, "OpenInitialized")
	t.Cleanup(func() { _ = mgr.Close() })
	srv, err := NewServer(testConfig(dbPath), Options{
		AppVersion: "test-version",
		RegisterRoutes: func(s *Server) {
			RegisterDashboardRoutes(s, mgr)
		},
	})
	dashMust(t, err, "NewServer")

	code, body := dashGet(t, srv.Handler(), "/?currency=PLN&as_of=2026-06-15", false)
	if code != http.StatusOK {
		t.Fatalf("empty GET / status=%d", code)
	}
	if strings.Contains(body, "heatmap-table") {
		t.Fatalf("empty dashboard should not render heatmap-table")
	}

	ctx := context.Background()
	q := mgr.Queries()
	bondAcc, err := db.CreateAccount(ctx, q, db.AccountInput{Name: "PKO", Broker: "PKO BP", AccountType: "BOND", TaxWrapper: "STANDARD", Currency: "PLN"})
	dashMust(t, err, "CreateAccount bond")
	_, err = bonds.CreateBondPurchase(ctx, q, bonds.BondPurchaseInput{
		AccountID: &bondAcc.ID, EmissionCode: "TOS0129", SeriesType: bonds.SeriesTOS, PurchaseDate: time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC),
		Quantity: 100, PurchasePriceMinor: 10000, TaxWrapper: bonds.TaxStandard,
		FirstPeriodRateBps: 595, MarginBps: 0, EarlyRedemptionFeeMinor: 100,
	})
	dashMust(t, err, "CreateBondPurchase")
	mgr.NotifyWrite()

	code, bondsBody := dashGet(t, srv.Handler(), "/?currency=PLN&as_of=2026-06-15", false)
	if code != http.StatusOK {
		t.Fatalf("bonds-only GET / status=%d", code)
	}
	if !strings.Contains(bondsBody, `class="heatmap-table"`) || !strings.Contains(bondsBody, `<td class="heatmap-year-col">2026</td>`) {
		t.Fatalf("bonds-only dashboard should render whole-net-worth heatmap")
	}
}
