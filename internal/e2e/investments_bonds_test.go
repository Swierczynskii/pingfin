package e2e

import (
	"math"
	"net/http"
	"net/url"
	"testing"
)

type performancePoint struct {
	Time      string  `json:"time"`
	Value     float64 `json:"value"`
	CostBasis float64 `json:"cost_basis"`
	TwrPct    float64 `json:"twr_pct"`
}

type performancePayload struct {
	Currency string             `json:"currency"`
	AsOf     string             `json:"as_of"`
	Series   []performancePoint `json:"series"`
}

func (e *env) performance(query string) performancePayload {
	e.t.Helper()
	var payload performancePayload
	e.mustGet("/investments/performance.json?"+query).json(e.t, &payload)
	return payload
}

func lastValue(t *testing.T, p performancePayload) float64 {
	t.Helper()
	if len(p.Series) == 0 {
		t.Fatal("performance series is empty")
	}
	return p.Series[len(p.Series)-1].Value
}

// TestInvestmentsOverviewAndFilters covers the investments workspace plus
// its account/tax-wrapper/currency filtering.
func TestInvestmentsOverviewAndFilters(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	page := e.mustGet("/investments?as_of=" + asOf)
	for _, want := range []string{"Investments", "PKN", "VWCE", "CSPX", "AAPL", "MSFT", "TLT", "GLD"} {
		e.assertContains(page, want)
	}
	for _, want := range []string{"data-sortable", "data-table-search", "/static/js/table-tools.js", `data-sort-key="market_value"`, `data-sort-value=`} {
		e.assertContains(page, want)
	}

	all := e.performance("currency=PLN&as_of=" + asOf)
	allValue := lastValue(t, all)
	if allValue <= 0 {
		t.Fatalf("unfiltered investment value = %v, want > 0", allValue)
	}

	// Account filter: only IBKR (USD account, id 4) holdings.
	ibkrPage := e.mustGet("/investments?as_of=" + asOf + "&account_id=4")
	e.assertContains(ibkrPage, "AAPL")
	e.assertNotContains(ibkrPage, "VWCE")
	e.assertNotContains(ibkrPage, "OBL1027")

	// Tax-wrapper filter: IKZE (account 5) holds only CSPX and VWCE.
	ikzePage := e.mustGet("/investments?as_of=" + asOf + "&tax_wrapper=IKZE")
	e.assertContains(ikzePage, "CSPX")
	e.assertNotContains(ikzePage, "AAPL")

	ikze := e.performance("currency=PLN&as_of=" + asOf + "&tax_wrapper=IKZE")
	ikzeValue := lastValue(t, ikze)
	if ikzeValue <= 0 || ikzeValue >= allValue {
		t.Errorf("IKZE value = %v, want 0 < v < %v", ikzeValue, allValue)
	}

	// Grouping modes render.
	e.assertContains(e.mustGet("/investments?as_of="+asOf+"&group_by=account"), "IBKR USA")
	e.assertContains(e.mustGet("/investments?as_of="+asOf+"&group_by=tax_wrapper"), "IKZE")

	// Currency switch keeps the reciprocal FX ratio.
	usd := e.performance("currency=USD&as_of=" + asOf)
	if usd.Currency != "USD" {
		t.Errorf("performance currency = %q, want USD", usd.Currency)
	}
	if ratio := allValue / lastValue(t, usd); math.Abs(ratio-4.05) > 0.01 {
		t.Errorf("PLN/USD investment ratio = %.4f, want 4.05", ratio)
	}

	// Position drill-down.
	detail := e.mustGet("/investments/positions/1?as_of=" + asOf)
	e.assertContains(detail, "PKN")
	e.assertContains(detail, "PKN Orlen")

	// Unknown positions and bad filters surface as 404/400.
	e.mustStatus(e.get("/investments/positions/99999"), http.StatusNotFound)
	e.mustStatus(e.get("/investments?account_id=not-a-number"), http.StatusBadRequest)
}

func TestInvestmentsClosedPositionsFlow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	e.assertContains(e.mustPostForm("/accounts", url.Values{
		"name": {"E2E Closed Broker"}, "broker": {"E2E Bank"}, "account_type": {"BROKERAGE"},
		"tax_wrapper": {"STANDARD"}, "currency": {"PLN"}, "notes": {"e2e closed"}, "active": {"true"},
	}), "Account saved")
	var accountID int64
	if err := e.mgr.DB().QueryRow("SELECT id FROM accounts WHERE name = 'E2E Closed Broker'").Scan(&accountID); err != nil {
		t.Fatalf("created account not persisted: %v", err)
	}
	e.assertContains(e.mustPostForm("/instruments", url.Values{
		"exchange_mic": {"XWAR"}, "ticker": {"E2CLS"}, "name": {"E2E Closed SA"},
		"asset_class": {"EQUITY"}, "currency": {"PLN"}, "preferred_provider": {"AUTO"},
	}), "Instrument saved")
	var instrumentID int64
	if err := e.mgr.DB().QueryRow("SELECT id FROM instruments WHERE ticker = 'E2CLS'").Scan(&instrumentID); err != nil {
		t.Fatalf("created instrument not persisted: %v", err)
	}

	buy := url.Values{
		"account_id": {id(accountID)}, "instrument_id": {id(instrumentID)}, "tx_type": {"BUY"},
		"trade_date": {"2024-01-10"}, "quantity": {"10"}, "price": {"100"},
		"gross_amount": {"1000.00"}, "fee": {"10.00"}, "tax": {"0"}, "currency": {"PLN"}, "notes": {"e2e buy"},
	}
	e.assertContains(e.mustPostForm("/transactions", buy), "Transaction saved")
	e.assertContains(e.mustGet("/investments?as_of="+asOf), "E2CLS")
	e.assertNotContains(e.mustGet("/investments?as_of="+asOf), "Closed Positions")

	e.assertContains(e.mustPostForm("/transactions", url.Values{
		"account_id": {id(accountID)}, "instrument_id": {id(instrumentID)}, "tx_type": {"SELL"},
		"trade_date": {"2024-05-01"}, "quantity": {"10"}, "price": {"150"},
		"gross_amount": {"1500.00"}, "fee": {"15.00"}, "tax": {"0"}, "currency": {"PLN"}, "notes": {"e2e sell"},
	}), "Transaction saved")
	e.assertContains(e.mustPostForm("/transactions", url.Values{
		"account_id": {id(accountID)}, "instrument_id": {id(instrumentID)}, "tx_type": {"DIVIDEND"},
		"trade_date": {"2024-05-15"}, "quantity": {"0"}, "price": {"0"},
		"gross_amount": {"100.00"}, "fee": {"0"}, "tax": {"19.00"}, "currency": {"PLN"}, "notes": {"e2e div"},
	}), "Transaction saved")
	e.assertContains(e.mustPostForm("/transactions", url.Values{
		"account_id": {id(accountID)}, "instrument_id": {id(instrumentID)}, "tx_type": {"FEE"},
		"trade_date": {"2024-05-20"}, "quantity": {"0"}, "price": {"0"},
		"gross_amount": {"0"}, "fee": {"20.00"}, "tax": {"0"}, "currency": {"PLN"}, "notes": {"e2e fee"},
	}), "Transaction saved")

	page := e.mustGet("/investments?as_of=" + asOf)
	e.assertContains(page, "Closed Positions")
	e.assertContains(page, "1 closed position")
	e.assertContains(page, "E2E Closed SA")
	e.assertContains(page, "1 010.00 PLN")
	e.assertContains(page, "&#43;475.00 PLN")
	e.assertContains(page, "81.00 PLN")
	e.assertContains(page, "45.00 PLN")
	e.assertContains(page, "&#43;536.00 PLN")
	e.assertContains(page, "&#43;53.07%")
	e.assertContains(page, "<details class=\"closed-positions\">")
	e.assertContains(page, `href="/investments/positions/`+id(instrumentID)+`?currency=PLN&amp;group_by=position&amp;as_of=`+asOf+`"`)

	e.assertContains(e.mustGet("/investments?as_of="+asOf+"&account_id="+id(accountID)), "Closed Positions")
	otherAccount := e.mustGet("/investments?as_of=" + asOf + "&account_id=4")
	e.assertContains(otherAccount, "AAPL")
	e.assertNotContains(otherAccount, "E2CLS")
	e.assertNotContains(otherAccount, "Closed Positions")
	ikze := e.mustGet("/investments?as_of=" + asOf + "&tax_wrapper=IKZE")
	e.assertContains(ikze, "CSPX")
	e.assertNotContains(ikze, "E2CLS")
	e.assertNotContains(ikze, "Closed Positions")

	detail := e.mustGet("/investments/positions/" + id(instrumentID) + "?as_of=" + asOf)
	for _, want := range []string{"E2CLS", "E2E Closed SA", "SELL", "2024-05-01", "Realized P&amp;L", "DIVIDEND", "FEE", "Back to Investments"} {
		e.assertContains(detail, want)
	}
}

type bondsPortfolioResponse struct {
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

// TestBondsOverviewSeriesAndDetail covers the bonds overview, CPI
// chart/table data, and per-lot detail.
func TestBondsOverviewSeriesAndDetail(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	page := e.mustGet("/bonds?as_of=" + asOf)
	for _, want := range []string{"Polish retail treasury bonds overview", "EDO", "TOS", "OTS", "CPI"} {
		e.assertContains(page, want)
	}
	for _, want := range []string{"data-sortable", "data-table-search", "/static/js/table-tools.js", `data-sort-key="series"`, `data-sort-value=`} {
		e.assertContains(page, want)
	}
	// Per-lot emission codes live on the Bonds tab of the CRUD workspace.
	for _, want := range []string{"EDO0134", "TOS0326", "OTS1025"} {
		e.assertContains(e.mustGet("/transactions/bonds?as_of="+asOf), want)
	}

	var payload bondsPortfolioResponse
	e.mustGet("/bonds/portfolio-series.json?as_of="+asOf).json(t, &payload)
	if payload.AsOf != asOf {
		t.Errorf("bonds as_of = %q, want %q", payload.AsOf, asOf)
	}
	if payload.FirstBondDate != "2022-03-01" {
		t.Errorf("first_bond_date = %q, want 2022-03-01", payload.FirstBondDate)
	}
	if len(payload.Series) == 0 {
		t.Fatal("bond portfolio series is empty")
	}
	last := payload.Series[len(payload.Series)-1]
	if last.NetValue <= 0 || last.GrossValue <= 0 || last.CostBasis <= 0 {
		t.Errorf("bond series totals = net %v gross %v cost %v, want all > 0", last.NetValue, last.GrossValue, last.CostBasis)
	}
	if last.NetValue > last.GrossValue {
		t.Errorf("early-redemption net %v exceeds gross %v", last.NetValue, last.GrossValue)
	}
	if len(payload.CPISeries) != 18 {
		t.Errorf("cpi_series points = %d, want 18", len(payload.CPISeries))
	}
	if len(payload.CPISeries) > 0 && payload.CPISeries[len(payload.CPISeries)-1].YearMonth != "2024-06" {
		t.Errorf("last CPI month = %q, want 2024-06", payload.CPISeries[len(payload.CPISeries)-1].YearMonth)
	}

	e.assertContains(e.mustGet("/bonds/1?as_of="+asOf), "EDO0134")
	e.mustStatus(e.get("/bonds/999999"), http.StatusNotFound)
}

// TestBondsCRUDFlows covers purchase -> redemption -> CPI override ->
// deletes, verifying the overview and persisted rows at each step.
func TestBondsCRUDFlows(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	purchase := url.Values{
		"emission_code":        {"E2EDO"},
		"series_type":          {"EDO"},
		"purchase_date":        {"2024-03-01"},
		"quantity":             {"10"},
		"purchase_price":       {"100"},
		"tax_wrapper":          {"STANDARD"},
		"first_period_rate":    {"6.00"},
		"margin":               {"1.50"},
		"early_redemption_fee": {"0"},
		"notes":                {"e2e lot"},
		"as_of":                {asOf},
	}
	e.mustPostForm("/bonds/purchases", purchase)
	e.assertContains(e.mustGet("/transactions/bonds?as_of="+asOf), "E2EDO")

	var lotID int64
	if err := e.mgr.DB().QueryRow("SELECT id FROM bond_purchases WHERE emission_code = 'E2EDO'").Scan(&lotID); err != nil {
		t.Fatalf("created bond lot not persisted: %v", err)
	}
	e.assertContains(e.mustGet("/transactions/bonds?as_of="+asOf), "E2EDO")

	// Partial early redemption with an explicit net payout.
	redemption := url.Values{
		"redemption_date": {"2024-06-01"},
		"redemption_type": {"EARLY"},
		"quantity":        {"4"},
		"payout_net":      {"404.00"},
		"notes":           {"e2e partial"},
		"as_of":           {asOf},
	}
	e.mustPostForm("/bonds/purchases/"+id(lotID)+"/redemptions", redemption)
	var redemptionID int64
	if err := e.mgr.DB().QueryRow("SELECT id FROM bond_redemptions WHERE lot_id = ?", lotID).Scan(&redemptionID); err != nil {
		t.Fatalf("redemption not persisted: %v", err)
	}
	if got := e.scalar("SELECT quantity FROM bond_redemptions WHERE id = ?", redemptionID); got != 4 {
		t.Errorf("redemption quantity = %d, want 4", got)
	}

	// CPI override upsert is visible in the CPI table and the JSON series.
	e.mustPostForm("/bonds/cpi", url.Values{
		"year_month": {"2024-07"},
		"yoy_pct":    {"4.50"},
		"notes":      {"e2e cpi"},
		"as_of":      {asOf},
	})
	if got := e.scalar("SELECT yoy_bps FROM cpi_monthly WHERE year_month = '2024-07'"); got != 450 {
		t.Errorf("2024-07 CPI = %d bps, want 450", got)
	}

	// Invalid series type is rejected with a 422 and no row.
	bad := url.Values{
		"emission_code":     {"BADLOT"},
		"series_type":       {"XYZ"},
		"purchase_date":     {"2024-03-01"},
		"quantity":          {"1"},
		"first_period_rate": {"1.00"},
		"as_of":             {asOf},
	}
	e.mustStatus(e.postForm("/bonds/purchases", bad), http.StatusUnprocessableEntity)
	if n := e.scalar("SELECT COUNT(*) FROM bond_purchases WHERE emission_code = 'BADLOT'"); n != 0 {
		t.Errorf("invalid bond lot was persisted")
	}

	// Cleanup round-trip: delete redemption, lot, and the CPI override.
	e.mustPostForm("/bonds/redemptions/"+id(redemptionID)+"/delete", nil)
	if n := e.scalar("SELECT COUNT(*) FROM bond_redemptions WHERE lot_id = ?", lotID); n != 0 {
		t.Errorf("redemption still present after delete")
	}
	e.mustPostForm("/bonds/purchases/"+id(lotID)+"/delete", nil)
	if n := e.scalar("SELECT COUNT(*) FROM bond_purchases WHERE id = ?", lotID); n != 0 {
		t.Errorf("bond lot still present after delete")
	}
	e.mustPostForm("/bonds/cpi/2024-07/delete", nil)
	if n := e.scalar("SELECT COUNT(*) FROM cpi_monthly WHERE year_month = '2024-07'"); n != 0 {
		t.Errorf("CPI override still present after delete")
	}
}
