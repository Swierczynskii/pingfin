package web

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	bondsPkg "pingfin/internal/bonds"
	"pingfin/internal/db"
)

type bondsTestEnv struct {
	handler http.Handler
	mgr     *db.DBManager
	locked  *bool
}

func newBondsTestEnv(t *testing.T) *bondsTestEnv {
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
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return &bondsTestEnv{handler: srv.Handler(), mgr: mgr, locked: &locked}
}

func bondsHeaders(extra map[string]string) map[string]string {
	out := map[string]string{
		"Sec-Fetch-Site": "same-origin",
		"Origin":         "http://127.0.0.1:3000",
		"Content-Type":   "application/x-www-form-urlencoded",
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

var bondsHTMXHeaders = bondsHeaders(map[string]string{"HX-Request": "true"})
var bondsCRUDHTMXHeaders = bondsHeaders(map[string]string{"HX-Request": "true", "HX-Target": "crud-workspace"})

func (e *bondsTestEnv) post(t *testing.T, target string, form url.Values, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	return doRequest(e.handler, http.MethodPost, target, headers, strings.NewReader(form.Encode()))
}

func (e *bondsTestEnv) get(target string, headers map[string]string) *httptest.ResponseRecorder {
	if headers == nil {
		headers = map[string]string{}
	}
	return doRequest(e.handler, http.MethodGet, target, headers, nil)
}

func (e *bondsTestEnv) del(target string, headers map[string]string) *httptest.ResponseRecorder {
	return doRequest(e.handler, http.MethodDelete, target, headers, nil)
}

func assertStatus(t *testing.T, rec *httptest.ResponseRecorder, want int, label string) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("%s: status = %d, want %d, body: %s", label, rec.Code, want, rec.Body.String())
	}
}

func assertContains(t *testing.T, rec *httptest.ResponseRecorder, wants ...string) {
	t.Helper()
	body := rec.Body.String()
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q\n--- body ---\n%s", want, body)
		}
	}
}

func assertNotContains(t *testing.T, rec *httptest.ResponseRecorder, wants ...string) {
	t.Helper()
	body := rec.Body.String()
	for _, want := range wants {
		if strings.Contains(body, want) {
			t.Errorf("body unexpectedly contains %q\n--- body ---\n%s", want, body)
		}
	}
}

func tosPurchaseForm() url.Values {
	return url.Values{
		"as_of":                {"2026-04-15"},
		"emission_code":        {"TOS1027"},
		"series_type":          {"TOS"},
		"purchase_date":        {"2024-10-15"},
		"quantity":             {"100"},
		"purchase_price":       {"100.00"},
		"tax_wrapper":          {"STANDARD"},
		"first_period_rate":    {"5.95"},
		"margin":               {"0"},
		"early_redemption_fee": {""},
		"notes":                {"ADR 7 example"},
	}
}

func TestBondsOverviewEmptyAndHTMXPartial(t *testing.T) {
	t.Parallel()
	env := newBondsTestEnv(t)

	rec := env.get("/bonds?as_of=2026-04-15", nil)
	assertStatus(t, rec, http.StatusOK, "overview empty")
	assertContains(t, rec, "Polish Treasury Bonds", "No bond lots recorded yet", "<!DOCTYPE html>",
		`id="bonds-portfolio-chart"`, `data-series-url="/bonds/portfolio-series.json?as_of=2026-04-15"`, `id="bonds-cpi-chart"`, "/static/js/charts.js",
		`class="chart-control-group" role="group" aria-label="Inflation chart range"`,
		`data-cpi-range="1M"`, `data-cpi-range="3M"`, `data-cpi-range="1Y"`,
		`data-cpi-range="SINCE_FIRST_BOND"`, `data-cpi-range="ALL"`, "Since first bond")
	assertContains(t, rec, "filterCpiSeriesByRange", "SINCE_FIRST_BOND")
	chartsJS, err := os.ReadFile(filepath.Join("static", "js", "charts.js"))
	if err != nil {
		t.Fatalf("read charts.js: %v", err)
	}
	if !strings.Contains(string(chartsJS), "attributionLogo: false") {
		t.Error("charts.js missing attributionLogo: false")
	}
	assertNotContains(t, rec, `action="/bonds/purchases"`, `action="/bonds/cpi"`, "Add Bond Purchase")

	// HTMX overview returns the full page (Python parity, pin-7tux):
	// bonds_overview has no HTMX partial on GET.
	rec = env.get("/bonds?as_of=2026-04-15", map[string]string{"HX-Request": "true"})
	assertStatus(t, rec, http.StatusOK, "overview htmx")
	assertContains(t, rec, "No bond lots recorded yet", "<!DOCTYPE html>")

	// Invalid as_of -> 400 JSON detail.
	rec = env.get("/bonds?as_of=not-a-date", nil)
	assertStatus(t, rec, http.StatusBadRequest, "overview bad as_of")
	assertContains(t, rec, `Invalid as_of date 'not-a-date'. Use YYYY-MM-DD.`)

	// Empty portfolio series.
	rec = env.get("/bonds/portfolio-series.json?as_of=2026-04-15", nil)
	assertStatus(t, rec, http.StatusOK, "empty portfolio series")
	var emptyPayload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &emptyPayload); err != nil {
		t.Fatalf("empty portfolio json: %v body %s", err, rec.Body.String())
	}
	if emptyPayload["as_of"] != "2026-04-15" {
		t.Fatalf("empty portfolio as_of = %v", emptyPayload["as_of"])
	}
	if firstBond, ok := emptyPayload["first_bond_date"].(string); !ok || firstBond != "" {
		t.Fatalf("empty portfolio first_bond_date = %v", emptyPayload["first_bond_date"])
	}
	if series, ok := emptyPayload["series"].([]any); !ok || len(series) != 0 {
		t.Fatalf("empty portfolio series = %v", emptyPayload["series"])
	}
	if cpiSeries, ok := emptyPayload["cpi_series"].([]any); !ok || len(cpiSeries) != 0 {
		t.Fatalf("empty portfolio cpi_series = %v", emptyPayload["cpi_series"])
	}
}

func TestBondsTOSPurchaseDetailSeriesJSON(t *testing.T) {
	t.Parallel()
	env := newBondsTestEnv(t)

	rec := env.post(t, "/bonds/purchases", tosPurchaseForm(), bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "create TOS purchase HTMX")
	// pin-kvja: /bonds overview shows only the per-series summary (no lot
	// dump); the lot itself lives in /transactions/bonds and /bonds/1.
	assertContains(t, rec, "Holdings by Series", "10 655,29 PLN", "10 909,00 PLN",
		"/transactions/bonds?series=TOS&amp;as_of=2026-04-15")
	assertNotContains(t, rec, "<!DOCTYPE html>", "TOS1027")

	detail := env.get("/bonds/1?as_of=2026-04-15", nil)
	assertStatus(t, detail, http.StatusOK, "detail")
	assertContains(t, detail, "Valuation Waterfall", "10 655,29 PLN", "153,71 PLN", "11 533,33 PLN",
		`data-series-url="/bonds/1/series.json?as_of=2026-04-15"`)

	// HTMX detail -> full page (Python parity, pin-7tux).
	detailHTMX := env.get("/bonds/1?as_of=2026-04-15", map[string]string{"HX-Request": "true"})
	assertStatus(t, detailHTMX, http.StatusOK, "detail htmx")
	assertContains(t, detailHTMX, "Valuation Waterfall", "<!DOCTYPE html>")

	seriesRes := env.get("/bonds/1/series.json?as_of=2026-04-15", nil)
	assertStatus(t, seriesRes, http.StatusOK, "lot series")
	var data struct {
		LotID        int64  `json:"lot_id"`
		EmissionCode string `json:"emission_code"`
		SeriesType   string `json:"series_type"`
		AsOf         string `json:"as_of"`
		NetValue     []struct {
			Time  string  `json:"time"`
			Value float64 `json:"value"`
		} `json:"net_value"`
		GrossValue []struct {
			Time  string  `json:"time"`
			Value float64 `json:"value"`
		} `json:"gross_value"`
	}
	if err := json.Unmarshal(seriesRes.Body.Bytes(), &data); err != nil {
		t.Fatalf("series json: %v body %s", err, seriesRes.Body.String())
	}
	if data.LotID != 1 || data.EmissionCode != "TOS1027" || data.SeriesType != "TOS" || data.AsOf != "2026-04-15" {
		t.Fatalf("series meta = %+v", data)
	}
	if len(data.NetValue) == 0 || data.NetValue[0].Time != "2024-10-15" || math.Abs(data.NetValue[0].Value-10000.0) > 1e-9 {
		t.Fatalf("series first = %+v", data.NetValue[0])
	}
	last := data.NetValue[len(data.NetValue)-1]
	if last.Time != "2026-04-15" || math.Abs(last.Value-10655.29) > 1e-9 {
		t.Fatalf("series last net = %+v", last)
	}
	lastGross := data.GrossValue[len(data.GrossValue)-1]
	if math.Abs(lastGross.Value-10909.0) > 1e-9 {
		t.Fatalf("series last gross = %+v", lastGross)
	}

	// Missing lot detail / series -> 404 JSON.
	for _, path := range []string{"/bonds/999?as_of=2026-04-15", "/bonds/999/series.json?as_of=2026-04-15"} {
		rec := env.get(path, nil)
		assertStatus(t, rec, http.StatusNotFound, path)
		assertContains(t, rec, "Bond lot not found")
	}
}

func TestBondsEDOMissingCPIAndCPICRUD(t *testing.T) {
	t.Parallel()
	env := newBondsTestEnv(t)

	buy := url.Values{
		"as_of": {"2027-09-15"}, "emission_code": {"EDO0334"}, "series_type": {"EDO"},
		"purchase_date": {"2024-03-15"}, "quantity": {"80"}, "purchase_price": {"100.00"},
		"tax_wrapper": {"STANDARD"}, "first_period_rate": {"6.80"}, "margin": {"2.00"},
		"early_redemption_fee": {""},
	}
	res := env.post(t, "/bonds/purchases", buy, bondsHTMXHeaders)
	assertStatus(t, res, http.StatusOK, "create EDO")
	assertContains(t, res, "CPI missing", "2025-01")

	for ym, pct := range map[string]string{"2025-01": "4.90", "2026-01": "3.40", "2027-01": "2.80"} {
		cpiRes := env.post(t, "/bonds/cpi", url.Values{
			"as_of": {"2027-09-15"}, "year_month": {ym}, "yoy_pct": {pct},
		}, bondsHTMXHeaders)
		assertStatus(t, cpiRes, http.StatusOK, "save CPI "+ym)
	}

	overview := env.get("/bonds?as_of=2027-09-15", nil)
	assertStatus(t, overview, http.StatusOK, "overview after CPI")
	assertContains(t, overview, "9 376,35 PLN", "9 859,20 PLN")
	assertNotContains(t, overview, "CPI missing")

	// Bad CPI month -> 422 overview with validation error.
	bad := env.post(t, "/bonds/cpi", url.Values{
		"as_of": {"2027-09-15"}, "year_month": {"2027-13"}, "yoy_pct": {"2.80"},
	}, bondsHTMXHeaders)
	assertStatus(t, bad, http.StatusUnprocessableEntity, "bad CPI month")
	assertContains(t, bad, "Month must be in YYYY-MM format (e.g. 2025-01).")

	// DELETE CPI (overview HTMX) -> missing badge returns for 2027-01.
	delRes := env.del("/bonds/cpi/2027-01?as_of=2027-09-15", bondsHTMXHeaders)
	assertStatus(t, delRes, http.StatusOK, "delete CPI")
	assertContains(t, delRes, "CPI missing", "2027-01")

	// POST delete variant for another CPI entry, then 404 on re-delete.
	delPost := env.post(t, "/bonds/cpi/2026-01/delete?as_of=2027-09-15", url.Values{}, bondsHTMXHeaders)
	assertStatus(t, delPost, http.StatusOK, "delete CPI via POST")
	missing := env.del("/bonds/cpi/2026-01?as_of=2027-09-15", bondsHTMXHeaders)
	assertStatus(t, missing, http.StatusNotFound, "delete missing CPI")
	assertContains(t, missing, "CPI entry not found")
}

func TestBondsRedemptionsAndDeleteCycles(t *testing.T) {
	t.Parallel()
	env := newBondsTestEnv(t)

	buy := url.Values{
		"as_of": {"2025-07-15"}, "emission_code": {"OTS0725"}, "series_type": {"OTS"},
		"purchase_date": {"2025-04-15"}, "quantity": {"50"}, "purchase_price": {"100.00"},
		"tax_wrapper": {"STANDARD"}, "first_period_rate": {"3.00"},
	}
	res := env.post(t, "/bonds/purchases", buy, bondsHTMXHeaders)
	assertStatus(t, res, http.StatusOK, "create OTS")
	assertContains(t, res, "5 030,37 PLN")

	r1 := env.post(t, "/bonds/purchases/1/redemptions", url.Values{
		"as_of": {"2025-07-15"}, "redemption_date": {"2025-06-01"}, "redemption_type": {"EARLY"},
		"quantity": {"20"}, "payout_net": {""}, "notes": {"Partial exit"},
	}, bondsHTMXHeaders)
	assertStatus(t, r1, http.StatusOK, "partial redemption")
	assertContains(t, r1, "30 of 50 bonds", "2 000,00 PLN")
	assertNotContains(t, r1, "<!DOCTYPE html>")

	bad := env.post(t, "/bonds/purchases/1/redemptions", url.Values{
		"as_of": {"2025-07-15"}, "redemption_date": {"2025-07-15"}, "redemption_type": {"MATURITY"},
		"quantity": {"31"},
	}, bondsHTMXHeaders)
	assertStatus(t, bad, http.StatusUnprocessableEntity, "over-redemption")
	assertContains(t, bad, "exceeds remaining quantity")

	r2 := env.post(t, "/bonds/purchases/1/redemptions", url.Values{
		"as_of": {"2025-07-15"}, "redemption_date": {"2025-07-15"}, "redemption_type": {"MATURITY"},
		"quantity": {"30"},
	}, bondsHTMXHeaders)
	assertStatus(t, r2, http.StatusOK, "full redemption")
	assertContains(t, r2, "0 of 50 bonds", "fully redeemed")

	delR := env.del("/bonds/redemptions/1?as_of=2025-07-15", bondsHTMXHeaders)
	assertStatus(t, delR, http.StatusOK, "delete redemption")
	assertContains(t, delR, "20 of 50 bonds")

	// POST delete variant for redemption 2, then 404 for missing redemption.
	delR2 := env.post(t, "/bonds/redemptions/2/delete?as_of=2025-07-15", url.Values{}, bondsHTMXHeaders)
	assertStatus(t, delR2, http.StatusOK, "delete redemption via POST")
	assertContains(t, delR2, "50 of 50 bonds")
	missingRed := env.del("/bonds/redemptions/999?as_of=2025-07-15", bondsHTMXHeaders)
	assertStatus(t, missingRed, http.StatusNotFound, "delete missing redemption")
	assertContains(t, missingRed, "Bond redemption not found")

	// Redemption for missing lot -> 404.
	missingLot := env.post(t, "/bonds/purchases/999/redemptions", url.Values{
		"as_of": {"2025-07-15"}, "redemption_date": {"2025-07-15"}, "quantity": {"1"},
	}, bondsHTMXHeaders)
	assertStatus(t, missingLot, http.StatusNotFound, "redemption missing lot")

	// Delete purchase lot (POST variant in a fresh env would reuse id 1) -> empty state.
	delLot := env.post(t, "/bonds/purchases/1/delete?as_of=2025-07-15", url.Values{}, bondsHTMXHeaders)
	assertStatus(t, delLot, http.StatusOK, "delete lot via POST")
	assertContains(t, delLot, "No bond lots recorded yet")

	missingLotDel := env.del("/bonds/purchases/999?as_of=2025-07-15", bondsHTMXHeaders)
	assertStatus(t, missingLotDel, http.StatusNotFound, "delete missing lot")
	assertContains(t, missingLotDel, "Bond lot not found")
}

func TestBondsCRUDHTMXEndToEnd(t *testing.T) {
	t.Parallel()
	env := newBondsTestEnv(t)

	// 1. Invalid TOS purchase -> 422 workspace, purchase panel open, margin hidden.
	badTOS := url.Values{
		"as_of": {"2026-04-15"}, "view": {"crud"}, "emission_code": {"TOS1027"}, "series_type": {"TOS"},
		"purchase_date": {"2024-10-15"}, "quantity": {"0"}, "first_period_rate": {"5.95"},
	}
	badRes := env.post(t, "/bonds/purchases", badTOS, bondsCRUDHTMXHeaders)
	assertStatus(t, badRes, http.StatusUnprocessableEntity, "crud invalid purchase")
	assertContains(t, badRes, `id="crud-workspace"`, "Quantity must be greater than 0.")
	assertNotContains(t, badRes, "<!DOCTYPE html>")
	body := badRes.Body.String()
	purchaseStart := strings.Index(body, `id="bond-add-purchase-panel"`)
	if purchaseStart < 0 || !strings.Contains(body[purchaseStart:purchaseStart+160], "open") {
		t.Fatalf("purchase panel not open after 422:\n%s", body[purchaseStart:purchaseStart+160])
	}
	marginStart := strings.Index(body, "data-bond-margin-field")
	if marginStart < 0 || !strings.Contains(body[marginStart:marginStart+80], "hidden") {
		t.Fatalf("margin field not hidden for TOS:\n%s", body[marginStart:marginStart+80])
	}

	// Non-HTMX CRUD validation renders the full CRUD page with 422.
	badFull := env.post(t, "/bonds/purchases", badTOS, bondsHeaders(nil))
	assertStatus(t, badFull, http.StatusUnprocessableEntity, "crud invalid purchase full page")
	assertContains(t, badFull, "<!DOCTYPE html>", `id="crud-workspace"`, "Quantity must be greater than 0.")

	// 2. Valid EDO purchase via CRUD HTMX.
	edo := url.Values{
		"as_of": {"2027-09-15"}, "view": {"crud"}, "emission_code": {"EDO0334"}, "series_type": {"EDO"},
		"purchase_date": {"2024-03-15"}, "quantity": {"80"}, "purchase_price": {"100.00"},
		"tax_wrapper": {"STANDARD"}, "first_period_rate": {"6.80"}, "margin": {"2.00"},
	}
	createRes := env.post(t, "/bonds/purchases", edo, bondsCRUDHTMXHeaders)
	assertStatus(t, createRes, http.StatusOK, "crud create EDO")
	assertContains(t, createRes, `id="crud-workspace"`, "EDO0334", "Bond lot added", "CPI missing")
	assertNotContains(t, createRes, "<!DOCTYPE html>")

	// 3. CPI add + delete via CRUD HTMX keeps CPI panel open.
	cpiRes := env.post(t, "/bonds/cpi", url.Values{
		"as_of": {"2027-09-15"}, "view": {"crud"}, "year_month": {"2025-01"}, "yoy_pct": {"4.90"}, "notes": {"GUS"},
	}, bondsCRUDHTMXHeaders)
	assertStatus(t, cpiRes, http.StatusOK, "crud save CPI")
	assertContains(t, cpiRes, `id="crud-workspace"`, "CPI saved", "4,90%")
	cpiStart := strings.Index(cpiRes.Body.String(), `id="bond-cpi-panel"`)
	if cpiStart < 0 || !strings.Contains(cpiRes.Body.String()[cpiStart:cpiStart+160], "open") {
		t.Fatalf("CPI panel not open after save")
	}

	delCPI := env.del("/bonds/cpi/2025-01?as_of=2027-09-15&view=crud", bondsCRUDHTMXHeaders)
	assertStatus(t, delCPI, http.StatusOK, "crud delete CPI")
	assertContains(t, delCPI, "CPI deleted")
	assertNotContains(t, delCPI, "4,90%")

	// 4. Unified CRUD redemption endpoint.
	redRes := env.post(t, "/bonds/redemptions", url.Values{
		"as_of": {"2027-09-15"}, "view": {"crud"}, "lot_id": {"1"}, "redemption_date": {"2025-01-10"},
		"redemption_type": {"EARLY"}, "quantity": {"10"}, "payout_net": {"1025.00"}, "notes": {"Partial exit from CRUD"},
	}, bondsCRUDHTMXHeaders)
	assertStatus(t, redRes, http.StatusOK, "crud unified redemption")
	assertContains(t, redRes, `id="crud-workspace"`, "Redemption recorded", "70 / 80", "1 025,00 PLN")

	// Unified endpoint validation: no lot selected -> 422 workspace.
	noLot := env.post(t, "/bonds/redemptions", url.Values{
		"as_of": {"2027-09-15"}, "view": {"crud"}, "redemption_date": {"2025-01-10"}, "quantity": {"1"},
	}, bondsCRUDHTMXHeaders)
	assertStatus(t, noLot, http.StatusUnprocessableEntity, "crud redemption no lot")
	assertContains(t, noLot, "Please select a bond lot to redeem.")

	// 5. Per-lot redemption endpoint targeting CRUD workspace.
	red2 := env.post(t, "/bonds/purchases/1/redemptions", url.Values{
		"as_of": {"2027-09-15"}, "view": {"crud"}, "redemption_date": {"2025-02-10"},
		"redemption_type": {"EARLY"}, "quantity": {"5"}, "payout_net": {"515.00"},
	}, bondsCRUDHTMXHeaders)
	assertStatus(t, red2, http.StatusOK, "crud per-lot redemption")
	assertContains(t, red2, `id="crud-workspace"`, "65 / 80")

	// 6. Delete redemption via CRUD HTMX.
	delRed := env.del("/bonds/redemptions/1?as_of=2027-09-15&view=crud", bondsCRUDHTMXHeaders)
	assertStatus(t, delRed, http.StatusOK, "crud delete redemption")
	assertContains(t, delRed, `id="crud-workspace"`, "Redemption deleted", "75 / 80")

	// 7. Delete purchase lot via CRUD HTMX.
	delLot := env.del("/bonds/purchases/1?as_of=2027-09-15&view=crud", bondsCRUDHTMXHeaders)
	assertStatus(t, delLot, http.StatusOK, "crud delete lot")
	assertContains(t, delLot, `id="crud-workspace"`, "Bond lot deleted", "No bond lots recorded yet")
}

func TestBondsNonHTMXRedirects(t *testing.T) {
	t.Parallel()
	env := newBondsTestEnv(t)

	// CRUD purchase non-HTMX -> 303 to Transactions/Bonds tab.
	payload := url.Values{
		"as_of": {"2026-04-15"}, "view": {"crud"}, "emission_code": {"TOS1027"}, "series_type": {"TOS"},
		"purchase_date": {"2024-10-15"}, "quantity": {"10"}, "first_period_rate": {"5.95"},
	}
	rec := env.post(t, "/bonds/purchases", payload, bondsHeaders(nil))
	assertStatus(t, rec, http.StatusSeeOther, "crud purchase redirect")
	if loc := rec.Header().Get("Location"); loc != "/transactions/bonds?as_of=2026-04-15" {
		t.Fatalf("crud purchase Location = %q", loc)
	}

	// Overview purchase non-HTMX -> 303 to /bonds.
	payload2 := url.Values{
		"as_of": {"2026-04-15"}, "emission_code": {"OTS0725"}, "series_type": {"OTS"},
		"purchase_date": {"2025-04-15"}, "quantity": {"5"}, "first_period_rate": {"3.00"},
	}
	rec = env.post(t, "/bonds/purchases", payload2, bondsHeaders(nil))
	assertStatus(t, rec, http.StatusSeeOther, "overview purchase redirect")
	if loc := rec.Header().Get("Location"); loc != "/bonds?as_of=2026-04-15" {
		t.Fatalf("overview purchase Location = %q", loc)
	}

	// Redemption from detail non-HTMX -> 303 to detail.
	rec = env.post(t, "/bonds/purchases/1/redemptions", url.Values{
		"as_of": {"2026-04-15"}, "redemption_date": {"2026-01-10"}, "quantity": {"2"}, "payout_net": {"205.00"},
	}, bondsHeaders(nil))
	assertStatus(t, rec, http.StatusSeeOther, "detail redemption redirect")
	if loc := rec.Header().Get("Location"); loc != "/bonds/1?as_of=2026-04-15" {
		t.Fatalf("detail redemption Location = %q", loc)
	}

	// CPI non-HTMX -> 303 to /bonds.
	rec = env.post(t, "/bonds/cpi", url.Values{
		"as_of": {"2026-04-15"}, "year_month": {"2025-01"}, "yoy_pct": {"4.90"},
	}, bondsHeaders(nil))
	assertStatus(t, rec, http.StatusSeeOther, "cpi redirect")
	if loc := rec.Header().Get("Location"); loc != "/bonds?as_of=2026-04-15" {
		t.Fatalf("cpi Location = %q", loc)
	}

	// Delete lot non-HTMX -> 303 to /bonds.
	rec = env.post(t, "/bonds/purchases/2/delete?as_of=2026-04-15", url.Values{}, bondsHeaders(nil))
	assertStatus(t, rec, http.StatusSeeOther, "delete lot redirect")
	if loc := rec.Header().Get("Location"); loc != "/bonds?as_of=2026-04-15" {
		t.Fatalf("delete lot Location = %q", loc)
	}
}

func TestBondsEditPurchase(t *testing.T) {
	t.Parallel()
	env := newBondsTestEnv(t)

	rec := env.post(t, "/bonds/purchases", tosPurchaseForm(), bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "seed TOS")

	// Record a redemption so quantity-below-redeemed validation can trigger.
	rec = env.post(t, "/bonds/purchases/1/redemptions", url.Values{
		"as_of": {"2026-04-15"}, "redemption_date": {"2026-01-10"}, "quantity": {"30"}, "payout_net": {"3050.00"},
	}, bondsHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "seed redemption")

	// Edit below redeemed quantity -> 422 detail page.
	editForm := tosPurchaseForm()
	editForm.Set("quantity", "20")
	rec = env.post(t, "/bonds/purchases/1/edit", editForm, bondsHeaders(nil))
	assertStatus(t, rec, http.StatusUnprocessableEntity, "edit below redeemed")
	assertContains(t, rec, "Quantity (20) cannot be less than already redeemed (30).", "Valuation Waterfall")

	// Invalid series -> 422 detail page.
	editForm = tosPurchaseForm()
	editForm.Set("series_type", "BOGUS")
	rec = env.post(t, "/bonds/purchases/1/edit", editForm, bondsHeaders(nil))
	assertStatus(t, rec, http.StatusUnprocessableEntity, "edit bad series")
	assertContains(t, rec, "Series type must be one of EDO, TOS, or OTS.")

	// Valid edit -> 303 to detail; detail reflects new quantity/emission.
	editForm = tosPurchaseForm()
	editForm.Set("quantity", "90")
	editForm.Set("emission_code", "tos1027")
	rec = env.post(t, "/bonds/purchases/1/edit", editForm, bondsHeaders(nil))
	assertStatus(t, rec, http.StatusSeeOther, "valid edit redirect")
	if loc := rec.Header().Get("Location"); loc != "/bonds/1?as_of=2026-04-15" {
		t.Fatalf("edit Location = %q", loc)
	}
	detail := env.get("/bonds/1?as_of=2026-04-15", nil)
	assertContains(t, detail, "60 of 90 bonds")

	// Edit missing lot -> 404.
	rec = env.post(t, "/bonds/purchases/999/edit", tosPurchaseForm(), bondsHeaders(nil))
	assertStatus(t, rec, http.StatusNotFound, "edit missing lot")
	assertContains(t, rec, "Bond lot not found")
}

func TestBondsPortfolioSeriesJSON(t *testing.T) {
	t.Parallel()
	env := newBondsTestEnv(t)

	for _, payload := range []url.Values{
		{
			"as_of": {"2026-04-15"}, "view": {"crud"}, "emission_code": {"TOS1027"}, "series_type": {"TOS"},
			"purchase_date": {"2024-10-15"}, "quantity": {"100"}, "purchase_price": {"100.00"},
			"tax_wrapper": {"STANDARD"}, "first_period_rate": {"5.95"},
		},
		{
			"as_of": {"2026-04-15"}, "view": {"crud"}, "emission_code": {"OTS0725"}, "series_type": {"OTS"},
			"purchase_date": {"2025-04-15"}, "quantity": {"50"}, "purchase_price": {"100.00"},
			"tax_wrapper": {"IKE"}, "first_period_rate": {"3.00"},
		},
	} {
		rec := env.post(t, "/bonds/purchases", payload, bondsCRUDHTMXHeaders)
		assertStatus(t, rec, http.StatusOK, "seed portfolio lot")
	}
	for ym, pct := range map[string]string{"2025-01": "4.90", "2025-02": "4.70"} {
		rec := env.post(t, "/bonds/cpi", url.Values{
			"as_of": {"2026-04-15"}, "view": {"crud"}, "year_month": {ym}, "yoy_pct": {pct},
		}, bondsCRUDHTMXHeaders)
		assertStatus(t, rec, http.StatusOK, "seed CPI "+ym)
	}

	overview := env.get("/bonds?as_of=2026-04-15", nil)
	assertStatus(t, overview, http.StatusOK, "populated overview")
	assertContains(t, overview, `class="summary-strip"`, "Active Lots",
		`class="data-table data-table--sticky-first data-table--sticky-last"`,
		`class="view-lots-link"`, `class="view-lots-arrow" aria-hidden="true"`,
		`aria-label="View lots: TOS"`, `aria-label="View lots: OTS"`,
		"Holdings by Series",
		"/transactions/bonds?series=TOS&amp;as_of=2026-04-15",
		"/transactions/bonds?series=OTS&amp;as_of=2026-04-15",
		"2025-02 (4,70%)",
		"/static/js/table-tools.js", "data-sortable", "data-table-search",
		`data-sort-key="series"`, `data-sort-key="weight"`, `class="sort-btn"`,
		`data-search-text="TOS TOS (3Y fixed)"`, `placeholder="Search this table"`)
	// pin-o8zm: sticky-last (app.css) pins the View lots column on the
	// right with opaque thead/tbody/tfoot backgrounds; the pill styling
	// (bonds.css) keeps the action single-line with a focus ring.
	for path, wants := range map[string][]string{
		filepath.Join("static", "css", "app.css"): {
			".data-table--sticky-last th:last-child",
			".data-table--sticky-last td:last-child",
			"position: sticky;",
			"right: 0;",
			".data-table--sticky-last thead th:last-child",
			".data-table--sticky-last tbody tr:hover td:last-child",
			"box-shadow: inset 1px 0 0 var(--color-border-subtle);",
			"background-color: var(--color-bg-canvas);",
		},
		filepath.Join("static", "css", "bonds.css"): {
			".view-lots-link {",
			"white-space: nowrap;",
			"border-radius: 999px;",
			".view-lots-link:hover",
			".view-lots-link:focus-visible",
			"var(--color-accent-primary)",
		},
	} {
		css, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		for _, want := range wants {
			if !strings.Contains(string(css), want) {
				t.Errorf("%s missing %q", path, want)
			}
		}
	}
	// pin-kvja: no per-lot dump on /bonds — emissions/wrappers/dates are
	// managed via /transactions/bonds?series=… and /bonds/{id} detail.
	assertNotContains(t, overview, `action="/bonds/purchases"`, `action="/bonds/cpi"`, ">Delete<",
		"TOS1027", "OTS0725", "/bonds/1?as_of=", "/bonds/2?as_of=")

	rec := env.get("/bonds/portfolio-series.json?as_of=2026-04-15", nil)
	assertStatus(t, rec, http.StatusOK, "portfolio series")
	var payload struct {
		AsOf          string `json:"as_of"`
		FirstBondDate string `json:"first_bond_date"`
		Series        []struct {
			Time       string  `json:"time"`
			NetValue   float64 `json:"net_value"`
			GrossValue float64 `json:"gross_value"`
			CostBasis  float64 `json:"cost_basis"`
			NetProfit  float64 `json:"net_profit"`
		} `json:"series"`
		CPISeries []struct {
			Time      string  `json:"time"`
			YearMonth string  `json:"year_month"`
			Value     float64 `json:"value"`
		} `json:"cpi_series"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("portfolio json: %v body %s", err, rec.Body.String())
	}
	if payload.AsOf != "2026-04-15" || len(payload.Series) == 0 {
		t.Fatalf("portfolio payload = %+v", payload)
	}
	if payload.FirstBondDate != "2024-10-15" {
		t.Errorf("first_bond_date = %q, want 2024-10-15 (earliest lot)", payload.FirstBondDate)
	}
	if payload.Series[0].Time != "2024-10-15" || math.Abs(payload.Series[0].CostBasis-10000.0) > 1e-9 {
		t.Fatalf("portfolio first = %+v", payload.Series[0])
	}
	last := payload.Series[len(payload.Series)-1]
	if last.Time != "2026-04-15" || math.Abs(last.CostBasis-15000.0) > 1e-9 || !(last.NetValue > 15000.0) {
		t.Fatalf("portfolio last = %+v", last)
	}
	wantCPI := []struct {
		time, ym string
		value    float64
	}{{"2025-01-01", "2025-01", 4.9}, {"2025-02-01", "2025-02", 4.7}}
	if len(payload.CPISeries) != len(wantCPI) {
		t.Fatalf("cpi_series = %+v", payload.CPISeries)
	}
	for i, want := range wantCPI {
		got := payload.CPISeries[i]
		if got.Time != want.time || got.YearMonth != want.ym || math.Abs(got.Value-want.value) > 1e-9 {
			t.Errorf("cpi_series[%d] = %+v, want %+v", i, got, want)
		}
	}
}

// pin-6n1y: the CPI range selector needs the earliest purchase date even
// when the overview is filtered; derive it from all lots, clamped to as_of.
func TestBondsEarliestBondDate(t *testing.T) {
	t.Parallel()
	d := func(y int, m time.Month, day int) time.Time {
		return time.Date(y, m, day, 0, 0, 0, 0, time.UTC)
	}
	asOf := d(2026, time.April, 15)
	lots := []bondsPkg.BondLot{
		{PurchaseDate: d(2025, time.April, 15)},
		{PurchaseDate: d(2024, time.October, 15)},
		{PurchaseDate: d(2024, time.March, 8)},   // earliest despite insertion order
		{PurchaseDate: d(2027, time.January, 1)}, // after as_of: not held yet
	}
	if got := bondsEarliestBondDate(lots, asOf); got != "2024-03-08" {
		t.Errorf("bondsEarliestBondDate = %q, want 2024-03-08", got)
	}
	if got := bondsEarliestBondDate(nil, asOf); got != "" {
		t.Errorf("bondsEarliestBondDate(no lots) = %q, want empty", got)
	}
	if got := bondsEarliestBondDate(lots[3:], asOf); got != "" {
		t.Errorf("bondsEarliestBondDate(future lots) = %q, want empty", got)
	}
}

// pin-kvja: per-series summary aggregation. Active lots are those with
// RemainingQuantity > 0 (fully redeemed excluded from count/qty; matured
// lots with remaining qty still count); money sums the same valuation
// fields as the hero/footer totals; weight is series net / total net.
func TestBondsSeriesSummariesAggregation(t *testing.T) {
	t.Parallel()
	mkRow := func(series string, remaining, cost, gross, net int64) bondRowView {
		return bondRowView{
			Lot:       bondsPkg.BondLot{SeriesType: bondsPkg.SeriesType(series)},
			Valuation: bondsPkg.BondValuation{RemainingQuantity: remaining, CostBasisMinor: cost, GrossValueMinor: gross, EarlyRedemptionNetValueMinor: net},
		}
	}
	rows := []bondRowView{
		mkRow("TOS", 5, 50_000, 52_000, 51_000),
		mkRow("EDO", 10, 100_000, 110_000, 105_000),
		mkRow("EDO", 0, 0, 0, 0), // fully redeemed: values at zero, not active
	}
	summaries := bondsSeriesSummaries(rows, "2026-04-15", 156_000)
	if len(summaries) != 2 {
		t.Fatalf("summaries = %+v, want EDO+TOS only", summaries)
	}
	edo, tos := summaries[0], summaries[1]
	if edo.Series != "EDO" || tos.Series != "TOS" {
		t.Fatalf("order = %q, %q; want EDO, TOS", edo.Series, tos.Series)
	}
	if edo.ActiveLots != 1 || edo.RemainingQuantity != 10 {
		t.Errorf("EDO active/qty = %d/%d, want 1/10", edo.ActiveLots, edo.RemainingQuantity)
	}
	if edo.NetProfitMinor != 5_000 || edo.NetProfitFmt != "+50,00 PLN" || edo.ReturnPctFmt != "+5,00%" {
		t.Errorf("EDO profit = %d %q %q, want 5000 +50,00 PLN +5,00%%", edo.NetProfitMinor, edo.NetProfitFmt, edo.ReturnPctFmt)
	}
	if edo.WeightPctFmt != "67,31%" || tos.WeightPctFmt != "32,69%" {
		t.Errorf("weights = %q, %q; want 67,31%%, 32,69%% (series net / total net)", edo.WeightPctFmt, tos.WeightPctFmt)
	}
	if tos.ActiveLots != 1 || tos.ReturnPctFmt != "+2,00%" {
		t.Errorf("TOS = active %d return %q, want 1 +2,00%%", tos.ActiveLots, tos.ReturnPctFmt)
	}
	if edo.TransactionsURL != "/transactions/bonds?series=EDO&as_of=2026-04-15" {
		t.Errorf("EDO URL = %q", edo.TransactionsURL)
	}
	if got := bondsFormatWeightPct(100, 0); got != "—" {
		t.Errorf("weight with zero total = %q, want —", got)
	}
	if got := bondsFormatWeightPct(156_000, 156_000); got != "100,00%" {
		t.Errorf("total weight = %q, want 100,00%%", got)
	}
}

func TestBondsPurchaseValidationErrors(t *testing.T) {
	t.Parallel()
	env := newBondsTestEnv(t)

	cases := []struct {
		name   string
		mutate func(url.Values)
		want   string
	}{
		{"missing emission", func(f url.Values) { f.Set("emission_code", "") }, "Emission code is required (e.g. EDO0334, TOS1027, OTS0725)."},
		{"bad series", func(f url.Values) { f.Set("series_type", "BOGUS") }, "Series type must be one of EDO, TOS, or OTS."},
		{"bad date", func(f url.Values) { f.Set("purchase_date", "15/10/2024") }, "Purchase date must be a valid YYYY-MM-DD date."},
		{"bad quantity text", func(f url.Values) { f.Set("quantity", "abc") }, "Quantity must be a positive integer."},
		{"zero wrapper", func(f url.Values) { f.Set("tax_wrapper", "BOGUS") }, "Tax wrapper must be STANDARD, IKE, IKZE, or OKI."},
		{"missing first rate", func(f url.Values) { f.Set("first_period_rate", "") }, "First period rate (%) is required."},
		{"negative first rate", func(f url.Values) { f.Set("first_period_rate", "-1.00") }, "First period rate cannot be negative."},
	}
	for _, tc := range cases {
		form := tosPurchaseForm()
		tc.mutate(form)
		rec := env.post(t, "/bonds/purchases", form, bondsHTMXHeaders)
		assertStatus(t, rec, http.StatusUnprocessableEntity, tc.name)
		assertContains(t, rec, tc.want)
		assertNotContains(t, rec, "<!DOCTYPE html>")
	}
}
