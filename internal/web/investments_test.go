package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shopspring/decimal"

	"pingfin/internal/db"
)

type invSeedIDs struct {
	accIKE  int64
	accStd  int64
	vwceID  int64
	aaplID  int64
	dbPath  string
	handler http.Handler
}

func invDec(t *testing.T, s string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(s)
	if err != nil {
		t.Fatalf("decimal %q: %v", s, err)
	}
	return d
}

func invSeedServer(t *testing.T) (*invSeedIDs, *db.DBManager) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "pingfin.db")
	mgr, _, err := db.OpenInitialized(dbPath)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	ctx := context.Background()
	q := mgr.Queries()

	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := mgr.DB().ExecContext(ctx, sql, args...); err != nil {
			t.Fatalf("seed %s: %v", sql, err)
		}
	}
	accIKE, err := db.CreateAccount(ctx, q, db.AccountInput{Name: "BOSSA IKE", Broker: "BOSSA", AccountType: "BROKERAGE", TaxWrapper: "IKE", Currency: "PLN"})
	if err != nil {
		t.Fatalf("CreateAccount IKE: %v", err)
	}
	accStd, err := db.CreateAccount(ctx, q, db.AccountInput{Name: "XTB Standard", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "USD"})
	if err != nil {
		t.Fatalf("CreateAccount STD: %v", err)
	}
	isinVWCE := "IE00BK5BQT80"
	vwce, err := db.CreateInstrument(ctx, q, db.InstrumentInput{ISIN: &isinVWCE, ExchangeMIC: "XWAR", Ticker: "VWCE", Name: "Vanguard FTSE All-World", AssetClass: "ETF", Currency: "PLN"})
	if err != nil {
		t.Fatalf("CreateInstrument VWCE: %v", err)
	}
	isinAAPL := "US0378331005"
	aapl, err := db.CreateInstrument(ctx, q, db.InstrumentInput{ISIN: &isinAAPL, ExchangeMIC: "XNAS", Ticker: "AAPL", Name: "Apple Inc.", AssetClass: "EQUITY", Currency: "USD"})
	if err != nil {
		t.Fatalf("CreateInstrument AAPL: %v", err)
	}
	if _, err := db.CreateTransaction(ctx, q, db.TransactionInput{
		AccountID: accIKE.ID, InstrumentID: &vwce.ID, TxType: "BUY", TradeDate: "2025-01-15",
		Quantity: invDec(t, "10"), Price: invDec(t, "400"), GrossAmount: invDec(t, "4000"), Fee: invDec(t, "10"), Currency: "PLN",
	}); err != nil {
		t.Fatalf("CreateTransaction VWCE: %v", err)
	}
	if _, err := db.CreateTransaction(ctx, q, db.TransactionInput{
		AccountID: accStd.ID, InstrumentID: &aapl.ID, TxType: "BUY", TradeDate: "2025-02-01",
		Quantity: invDec(t, "5"), Price: invDec(t, "200"), GrossAmount: invDec(t, "1000"), Fee: invDec(t, "5"), Currency: "USD",
	}); err != nil {
		t.Fatalf("CreateTransaction AAPL: %v", err)
	}
	if _, err := db.CreateManualPrice(ctx, q, db.ManualPriceInput{
		InstrumentID: vwce.ID, PriceDate: "2025-12-31", Price: invDec(t, "460"), Currency: "PLN",
	}); err != nil {
		t.Fatalf("CreateManualPrice: %v", err)
	}
	mustExec("INSERT INTO fx_rates (rate_date, currency, rate_e6, table_no, source) VALUES ('2025-01-15', 'USD', 4000000, '001/A/NBP', 'NBP')")
	mustExec("INSERT INTO fx_rates (rate_date, currency, rate_e6, table_no, source) VALUES ('2025-12-31', 'USD', 4000000, '002/A/NBP', 'NBP')")
	mustExec("INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source) VALUES (?, '2025-01-15', 400000000, 'PLN', 'YFINANCE')", vwce.ID)
	mustExec("INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source) VALUES (?, '2025-12-31', 220000000, 'USD', 'YFINANCE')", aapl.ID)
	mustExec("INSERT INTO benchmark_prices (benchmark_key, price_date, close_micros, currency, source) VALUES ('wig20', '2025-01-02', 1000000000, 'PLN', 'YFINANCE')")
	mustExec("INSERT INTO benchmark_prices (benchmark_key, price_date, close_micros, currency, source) VALUES ('wig20', '2025-01-15', 1100000000, 'PLN', 'YFINANCE')")
	mustExec("INSERT INTO benchmark_prices (benchmark_key, price_date, close_micros, currency, source) VALUES ('wig20', '2025-12-31', 1320000000, 'PLN', 'YFINANCE')")

	srv, err := NewServer(testConfig(dbPath), Options{
		AppVersion: "test-version",
		RegisterRoutes: func(s *Server) {
			RegisterInvestmentsRoutes(s, mgr)
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ids := &invSeedIDs{accIKE: accIKE.ID, accStd: accStd.ID, vwceID: vwce.ID, aaplID: aapl.ID, dbPath: dbPath, handler: srv.Handler()}
	return ids, mgr
}

func invGet(t *testing.T, h http.Handler, target string, htmx bool) (int, string) {
	t.Helper()
	headers := map[string]string{}
	if htmx {
		headers["HX-Request"] = "true"
	}
	rec := doRequest(h, http.MethodGet, target, headers, nil)
	return rec.Code, rec.Body.String()
}

func TestInvestmentsPageFullAndHTMX(t *testing.T) {
	ids, _ := invSeedServer(t)

	code, body := invGet(t, ids.handler, "/investments?as_of=2025-12-31", false)
	if code != http.StatusOK {
		t.Fatalf("full status = %d body=%s", code, body)
	}
	for _, want := range []string{
		"<!DOCTYPE html>",
		`<a href="/transactions" class="btn btn-sm">Manage Investments</a>`,
		"VWCE", "AAPL", "Manual", "Yahoo Finance",
		"9 000.00 PLN", "/investments/performance.json",
		"/static/css/investments.css", "data-table--sticky-first",
		`id="investments-workspace"`, `hx-target="#investments-workspace"`,
		fmt.Sprintf("/investments/positions/%d?", ids.vwceID),

		fmt.Sprintf("/investments/positions/%d?currency=PLN&amp;group_by=position", ids.vwceID),
		"position-link", "position-ticker", "delta-gain",
		`data-sortable`, `data-table-search`, `/static/js/table-tools.js`,
		`data-sort-key="market_value"`, `data-sort-type="number" aria-sort="none"`,
		`class="sort-btn"`, `data-sort-value="4600"`,
		`data-search-text="VWCE Vanguard FTSE All-World"`,
		`placeholder="Search this table"`, `aria-label="Filter table rows"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("full body missing %q", want)
		}
	}
	tableToolsJS, err := os.ReadFile(filepath.Join("static", "js", "table-tools.js"))
	if err != nil {
		t.Fatalf("read table-tools.js: %v", err)
	}
	for _, want := range []string{"htmx:afterSwap", "sortValue", "searchText", "aria-sort", "data-table-search"} {
		if !strings.Contains(string(tableToolsJS), want) {
			t.Errorf("table-tools.js missing %q", want)
		}
	}
	if strings.Contains(body, "%3d") || strings.Contains(body, "%26group_by") {
		t.Errorf("position hrefs must not be query-escaped: %s", body)
	}

	if strings.Contains(body, ">Realized</th>") {
		t.Errorf("positions table must not have a Realized column: %s", body)
	}
	if !strings.Contains(body, "Realized P") {
		t.Errorf("summary strip must keep portfolio Realized P&L: %s", body)
	}

	code, body = invGet(t, ids.handler, "/investments?currency=USD&as_of=2025-12-31", true)
	if code != http.StatusOK {
		t.Fatalf("htmx USD status = %d body=%s", code, body)
	}
	if strings.Contains(body, "<!DOCTYPE html>") {
		t.Errorf("HTMX body must not be a full page")
	}
	if !strings.Contains(body, "2 250.00 USD") {
		t.Errorf("HTMX USD body missing 2 250.00 USD: %s", body)
	}
	if !strings.Contains(body, `id="filter-currency-input" value="USD"`) {
		t.Errorf("HTMX USD currency input not USD")
	}
}

func TestInvestmentsFiltersAndGrouping(t *testing.T) {
	ids, _ := invSeedServer(t)

	code, body := invGet(t, ids.handler, "/investments?tax_wrapper=IKE&as_of=2025-12-31", false)
	if code != http.StatusOK || !strings.Contains(body, "VWCE") || strings.Contains(body, "AAPL") || !strings.Contains(body, "4 600.00 PLN") {
		t.Fatalf("tax_wrapper=IKE code=%d body=%s", code, body)
	}

	code, body = invGet(t, ids.handler, fmt.Sprintf("/investments?account_id=%d&as_of=2025-12-31", ids.accStd), false)
	if code != http.StatusOK || !strings.Contains(body, "AAPL") || strings.Contains(body, "VWCE") || !strings.Contains(body, "4 400.00 PLN") {
		t.Fatalf("account_id filter code=%d body=%s", code, body)
	}

	code, body = invGet(t, ids.handler, "/investments?group_by=account&as_of=2025-12-31", false)
	if code != http.StatusOK || !strings.Contains(body, "Positions by Account") || !strings.Contains(body, "BOSSA IKE") || !strings.Contains(body, "XTB Standard") {
		t.Fatalf("group_by=account code=%d body=%s", code, body)
	}

	code, body = invGet(t, ids.handler, "/investments?group_by=tax_wrapper&as_of=2025-12-31", false)
	if code != http.StatusOK || !strings.Contains(body, "Positions by Tax Wrapper") || !strings.Contains(body, "Tax-exempt wrapper") || !strings.Contains(body, "Taxable wrapper") {
		t.Fatalf("group_by=tax_wrapper code=%d body=%s", code, body)
	}

	code, body = invGet(t, ids.handler, "/investments?group_by=asset_class&as_of=2025-12-31", false)
	if code != http.StatusOK {
		t.Fatalf("group_by=asset_class code=%d body=%s", code, body)
	}
	for _, want := range []string{
		"Positions by Asset Class",
		`<details class="group-block" open data-group-key="asset_class-ETF">`,
		`<details class="group-block" open data-group-key="asset_class-EQUITY">`,
		"ETFs", "Equities", "data-groups-expand", "data-groups-collapse",
		"Expand all", "Collapse all", "1 position",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("group_by=asset_class body missing %q", want)
		}
	}
}

func TestInvestmentsFullAndHTMXAllModes(t *testing.T) {
	ids, _ := invSeedServer(t)
	for _, groupBy := range []string{"position", "asset_class", "account", "tax_wrapper"} {
		for _, ccy := range []string{"PLN", "USD"} {
			target := fmt.Sprintf("/investments?currency=%s&group_by=%s&as_of=2025-12-31", ccy, groupBy)
			for _, htmx := range []bool{false, true} {
				code, body := invGet(t, ids.handler, target, htmx)
				if code != http.StatusOK {
					t.Fatalf("%s htmx=%v status=%d body=%s", target, htmx, code, body)
				}
				if htmx && strings.Contains(body, "<!DOCTYPE html>") {
					t.Errorf("%s htmx must be partial", target)
				}
				if !htmx && !strings.Contains(body, "<!DOCTYPE html>") {
					t.Errorf("%s full must contain doctype", target)
				}
				wantMoney := "9 000.00 PLN"
				if ccy == "USD" {
					wantMoney = "2 250.00 USD"
				}
				if !strings.Contains(body, wantMoney) {
					t.Errorf("%s htmx=%v missing %s", target, htmx, wantMoney)
				}
				if !strings.Contains(body, `name="group_by"`) || !strings.Contains(body, "investments-filters") {
					t.Errorf("%s htmx=%v missing filters", target, htmx)
				}

				if strings.Contains(body, ">Realized</th>") {
					t.Errorf("%s htmx=%v must not have a Realized column", target, htmx)
				}
				if !strings.Contains(body, "Realized P") {
					t.Errorf("%s htmx=%v summary strip missing Realized P&L", target, htmx)
				}
			}
		}
	}

	code, _ := invGet(t, ids.handler, "/investments?as_of=not-a-date", false)
	if code != http.StatusBadRequest {
		t.Errorf("invalid as_of status=%d want 400", code)
	}
	code, _ = invGet(t, ids.handler, "/investments?account_id=abc", false)
	if code != http.StatusBadRequest {
		t.Errorf("invalid account_id status=%d want 400", code)
	}
}

type invPerfPayload struct {
	Currency string `json:"currency"`
	AsOf     string `json:"as_of"`
	Series   []struct {
		Time      string  `json:"time"`
		Value     float64 `json:"value"`
		CostBasis float64 `json:"cost_basis"`
		TwrPct    float64 `json:"twr_pct"`
	} `json:"series"`
}

func TestInvestmentsPerformanceJSON(t *testing.T) {
	ids, _ := invSeedServer(t)

	rec := doRequest(ids.handler, http.MethodGet, "/investments/performance.json?currency=PLN&as_of=2025-12-31", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("performance.json status=%d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Errorf("performance.json content-type=%q", ct)
	}
	var payload invPerfPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode performance.json: %v body=%s", err, rec.Body.String())
	}
	if payload.Currency != "PLN" || payload.AsOf != "2025-12-31" {
		t.Fatalf("payload header = %+v", payload)
	}
	if len(payload.Series) < 2 {
		t.Fatalf("series len=%d want >=2: %+v", len(payload.Series), payload.Series)
	}
	last := payload.Series[len(payload.Series)-1]
	if last.Time != "2025-12-31" || last.Value != 9000.0 || last.CostBasis != 8030.0 {
		t.Fatalf("last point = %+v want time=2025-12-31 value=9000 cost=8030", last)
	}

	rec = doRequest(ids.handler, http.MethodGet, "/investments/performance.json?currency=USD&tax_wrapper=IKE&as_of=2025-12-31", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("IKE USD status=%d body=%s", rec.Code, rec.Body.String())
	}
	var ike invPerfPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &ike); err != nil {
		t.Fatalf("decode IKE: %v", err)
	}
	if ike.Currency != "USD" || len(ike.Series) == 0 || ike.Series[len(ike.Series)-1].Value != 1150.0 {
		t.Fatalf("IKE USD payload = %+v", ike)
	}

	rec = doRequest(ids.handler, http.MethodGet, "/investments/performance.json?as_of=bogus", nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("invalid as_of performance status=%d want 400", rec.Code)
	}
}

func TestInvestmentsPositionDetailAnd404(t *testing.T) {
	ids, _ := invSeedServer(t)

	code, body := invGet(t, ids.handler, fmt.Sprintf("/investments/positions/%d?currency=PLN&as_of=2025-12-31", ids.vwceID), false)
	if code != http.StatusOK {
		t.Fatalf("detail status=%d body=%s", code, body)
	}
	for _, want := range []string{
		"<!DOCTYPE html>", "VWCE", "Open FIFO Lots", "Transaction Ledger",
		"Price: Manual", "4 600.00 PLN", "4 010.00 PLN",
		"/investments?currency=PLN", "ISIN IE00BK5BQT80",
		"Buy", "2025-01-15", "BOSSA IKE", "/static/css/investments.css",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("detail body missing %q", want)
		}
	}

	code, body = invGet(t, ids.handler, "/investments/positions/99999", false)
	if code != http.StatusNotFound {
		t.Fatalf("unknown position status=%d want 404 body=%s", code, body)
	}
	code, _ = invGet(t, ids.handler, "/investments/positions/not-a-number", false)
	if code != http.StatusNotFound {
		t.Errorf("non-numeric position status=%d want 404", code)
	}
}

func TestInvestmentsClosedPositionsToggleAndLink(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "pingfin.db")
	mgr, _, err := db.OpenInitialized(dbPath)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	ctx := context.Background()
	q := mgr.Queries()

	accStd, err := db.CreateAccount(ctx, q, db.AccountInput{Name: "XTB Standard", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "PLN"})
	if err != nil {
		t.Fatalf("CreateAccount STD: %v", err)
	}
	accIKE, err := db.CreateAccount(ctx, q, db.AccountInput{Name: "BOSSA IKE", Broker: "BOSSA", AccountType: "BROKERAGE", TaxWrapper: "IKE", Currency: "PLN"})
	if err != nil {
		t.Fatalf("CreateAccount IKE: %v", err)
	}
	pzu, err := db.CreateInstrument(ctx, q, db.InstrumentInput{ExchangeMIC: "XWAR", Ticker: "PZU", Name: "PZU SA", AssetClass: "EQUITY", Currency: "PLN"})
	if err != nil {
		t.Fatalf("CreateInstrument PZU: %v", err)
	}
	pkn, err := db.CreateInstrument(ctx, q, db.InstrumentInput{ExchangeMIC: "XWAR", Ticker: "PKN", Name: "PKN Orlen", AssetClass: "EQUITY", Currency: "PLN"})
	if err != nil {
		t.Fatalf("CreateInstrument PKN: %v", err)
	}
	for _, in := range []db.TransactionInput{
		{AccountID: accStd.ID, InstrumentID: &pzu.ID, TxType: "BUY", TradeDate: "2025-01-01", Quantity: invDec(t, "10"), Price: invDec(t, "100"), GrossAmount: invDec(t, "1000"), Fee: invDec(t, "10"), Currency: "PLN"},
		{AccountID: accStd.ID, InstrumentID: &pzu.ID, TxType: "SELL", TradeDate: "2025-06-01", Quantity: invDec(t, "10"), Price: invDec(t, "150"), GrossAmount: invDec(t, "1500"), Fee: invDec(t, "15"), Currency: "PLN"},
		{AccountID: accStd.ID, InstrumentID: &pzu.ID, TxType: "DIVIDEND", TradeDate: "2025-07-01", GrossAmount: invDec(t, "100"), Tax: invDec(t, "19"), Currency: "PLN"},
		{AccountID: accStd.ID, InstrumentID: &pzu.ID, TxType: "FEE", TradeDate: "2025-07-02", Fee: invDec(t, "20"), Currency: "PLN"},
		{AccountID: accIKE.ID, InstrumentID: &pkn.ID, TxType: "BUY", TradeDate: "2025-01-15", Quantity: invDec(t, "10"), Price: invDec(t, "50"), GrossAmount: invDec(t, "500"), Fee: invDec(t, "5"), Currency: "PLN"},
	} {
		if _, err := db.CreateTransaction(ctx, q, in); err != nil {
			t.Fatalf("CreateTransaction(%s): %v", in.TxType, err)
		}
	}
	if _, err := db.CreateManualPrice(ctx, q, db.ManualPriceInput{InstrumentID: pkn.ID, PriceDate: "2025-12-31", Price: invDec(t, "60"), Currency: "PLN"}); err != nil {
		t.Fatalf("CreateManualPrice: %v", err)
	}

	srv, err := NewServer(testConfig(dbPath), Options{
		AppVersion: "test-version",
		RegisterRoutes: func(s *Server) {
			RegisterInvestmentsRoutes(s, mgr)
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	h := srv.Handler()

	code, body := invGet(t, h, "/investments?as_of=2025-12-31", false)
	if code != http.StatusOK {
		t.Fatalf("full status = %d body=%s", code, body)
	}
	for _, want := range []string{
		"Closed Positions", "1 closed position", "PKN", "PZU SA",
		"1 010.00 PLN", "&#43;475.00 PLN", "81.00 PLN", "45.00 PLN", "&#43;536.00 PLN", "&#43;53.07%",
		"<details class=\"closed-positions\">",
		fmt.Sprintf("/investments/positions/%d?currency=PLN&amp;group_by=position&amp;as_of=2025-12-31", pzu.ID),
	} {
		if !strings.Contains(body, want) {
			t.Errorf("full body missing %q", want)
		}
	}
	if strings.Contains(body, "<details class=\"closed-positions\" open") {
		t.Errorf("closed positions section must default to collapsed")
	}

	code, body = invGet(t, h, fmt.Sprintf("/investments?account_id=%d&as_of=2025-12-31", accStd.ID), true)
	if code != http.StatusOK {
		t.Fatalf("htmx account filter status = %d body=%s", code, body)
	}
	for _, want := range []string{"Closed Positions", "1 closed position", "PZU SA"} {
		if !strings.Contains(body, want) {
			t.Errorf("htmx account filter missing %q", want)
		}
	}
	if strings.Contains(body, "PKN Orlen") {
		t.Errorf("account filter leaked the other account's open position")
	}

	code, body = invGet(t, h, "/investments?tax_wrapper=IKE&as_of=2025-12-31", false)
	if code != http.StatusOK {
		t.Fatalf("wrapper filter status = %d body=%s", code, body)
	}
	if strings.Contains(body, "Closed Positions") || !strings.Contains(body, "PKN") {
		t.Errorf("wrapper filter must hide the STANDARD closed position and keep PKN")
	}

	code, detail := invGet(t, h, fmt.Sprintf("/investments/positions/%d?currency=PLN&group_by=position&as_of=2025-12-31", pzu.ID), false)
	if code != http.StatusOK {
		t.Fatalf("closed position detail status = %d body=%s", code, detail)
	}
	for _, want := range []string{"PZU SA", "SELL", "Realized"} {
		if !strings.Contains(detail, want) {
			t.Errorf("closed position detail missing %q", want)
		}
	}
}

func TestInvestmentsEmptyState(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "empty.db")
	mgr, _, err := db.OpenInitialized(dbPath)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	defer func() { _ = mgr.Close() }()
	srv, err := NewServer(testConfig(dbPath), Options{
		AppVersion: "test-version",
		RegisterRoutes: func(s *Server) {
			RegisterInvestmentsRoutes(s, mgr)
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	code, body := invGet(t, srv.Handler(), "/investments", false)
	if code != http.StatusOK || !strings.Contains(body, "No open positions") || !strings.Contains(body, `<a href="/transactions" class="btn btn-sm">Manage Investments</a>`) {
		t.Fatalf("empty state code=%d body=%s", code, body)
	}

	rec := doRequest(srv.Handler(), http.MethodGet, "/investments/performance.json?currency=PLN&as_of=2025-12-31", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"series":[]`) {
		t.Fatalf("empty performance code=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(body, "heatmap-table") {
		t.Fatalf("empty state should not render heatmap table")
	}
}

func TestInvestmentsMonthlyReturnsHeatmap(t *testing.T) {
	ids, mgr := invSeedServer(t)
	code, body := invGet(t, ids.handler, "/investments?currency=PLN&as_of=2025-12-31", false)
	if code != http.StatusOK {
		t.Fatalf("GET /investments status=%d body=%s", code, body)
	}
	for _, want := range []string{
		`class="table-wrap"`,
		`class="heatmap-table"`,
		"Monthly &amp; Yearly Returns",
		"<th>Jan</th>",
		"<th>Dec</th>",
		`<th class="heatmap-ytd-col">YTD</th>`,
		`<td class="heatmap-year-col">2025</td>`,
		"heatmap-cell--empty",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("EN investments page missing %q", want)
		}
	}

	if _, err := db.SaveUILanguage(context.Background(), mgr, db.UILanguagePL); err != nil {
		t.Fatalf("SaveUILanguage PL: %v", err)
	}

	code, plBody := invGet(t, ids.handler, "/investments?currency=PLN&as_of=2025-12-31", false)
	if code != http.StatusOK {
		t.Fatalf("GET /investments PL status=%d body=%s", code, plBody)
	}
	for _, want := range []string{
		"Miesięczne i roczne stopy zwrotu",
		"<th>Sty</th>",
		"<th>Gru</th>",
		`<th class="heatmap-ytd-col">YTD</th>`,
	} {
		if !strings.Contains(plBody, want) {
			t.Errorf("PL investments page missing %q", want)
		}
	}
}

func TestInvestmentsHeatmapOrderAndPositionsPaginationMarkup(t *testing.T) {
	ids, mgr := invSeedServer(t)

	for _, tc := range []struct {
		name   string
		target string
	}{
		{"flat", "/investments?currency=PLN&group_by=position&as_of=2025-12-31"},
		{"grouped_account", "/investments?currency=PLN&group_by=account&as_of=2025-12-31"},
		{"grouped_asset_class", "/investments?currency=PLN&group_by=asset_class&as_of=2025-12-31"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, body := invGet(t, ids.handler, tc.target, false)
			if code != http.StatusOK {
				t.Fatalf("GET %s status=%d", tc.target, code)
			}
			perfIdx := strings.Index(body, `id="investments-performance-chart"`)
			heatmapIdx := strings.Index(body, `class="heatmap-table"`)
			posIdx := strings.Index(body, `aria-label="Positions"`)
			if perfIdx < 0 || heatmapIdx < 0 || posIdx < 0 {
				t.Fatalf("missing sections: perf=%d heatmap=%d pos=%d", perfIdx, heatmapIdx, posIdx)
			}
			if perfIdx >= heatmapIdx || heatmapIdx >= posIdx {
				t.Errorf("expected performance (%d) < heatmap (%d) < positions (%d)", perfIdx, heatmapIdx, posIdx)
			}
			for _, want := range []string{
				`data-paginate="10"`,
				`data-currency="PLN"`,
				`data-i18n-showing="Showing __FROM__–__TO__ of __TOTAL__"`,
				`data-i18n-page-of="Page __PAGE__ / __TOTAL_PAGES__"`,
				`data-i18n-page-subtotal="Page (__FROM__–__TO__)"`,
				`data-page-subtotal-row`,
				`data-total-row`,
				`data-label-paginated="Total"`,
				`data-table-pagination`,
				`data-page-size="10" aria-pressed="true"`,
				`data-page-size="25" aria-pressed="false"`,
				`data-page-size="50" aria-pressed="false"`,
				`data-page-prev`,
				`data-page-next`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("%s missing %q", tc.name, want)
				}
			}
			if strings.Contains(body, `data-page-size="all"`) || strings.Contains(body, `data-page-size="0"`) {
				t.Errorf("%s must not include an All page size option", tc.name)
			}
		})
	}

	if _, err := db.SaveUILanguage(context.Background(), mgr, db.UILanguagePL); err != nil {
		t.Fatalf("SaveUILanguage PL: %v", err)
	}
	code, plBody := invGet(t, ids.handler, "/investments?currency=PLN&as_of=2025-12-31", false)
	if code != http.StatusOK {
		t.Fatalf("GET PL status=%d", code)
	}
	for _, want := range []string{
		`data-i18n-showing="Wyświetlono __FROM__–__TO__ z __TOTAL__"`,
		`data-i18n-page-of="Strona __PAGE__ / __TOTAL_PAGES__"`,
		`data-i18n-page-subtotal="Strona (__FROM__–__TO__)"`,
		`data-label-paginated="Suma całości"`,
	} {
		if !strings.Contains(plBody, want) {
			t.Errorf("PL body missing %q", want)
		}
	}
}

func TestInvReturnCellClass(t *testing.T) {
	cases := []struct {
		val  string
		want string
	}{
		{"0.00", "heatmap-cell--flat"},
		{"0.001", "heatmap-cell--flat"},
		{"0.50", "heatmap-cell--pos-1"},
		{"2.00", "heatmap-cell--pos-2"},
		{"4.99", "heatmap-cell--pos-2"},
		{"5.00", "heatmap-cell--pos-3"},
		{"-0.50", "heatmap-cell--neg-1"},
		{"-2.00", "heatmap-cell--neg-2"},
		{"-5.00", "heatmap-cell--neg-3"},
	}
	if got := invReturnCellClass(nil); got != "heatmap-cell--empty" {
		t.Fatalf("nil: got %q, want heatmap-cell--empty", got)
	}
	for _, tc := range cases {
		d := invDec(t, tc.val)
		if got := invReturnCellClass(&d); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.val, got, tc.want)
		}
	}
}

func TestInvestmentsRangePillsAndTwrPill(t *testing.T) {
	ids, _ := invSeedServer(t)
	code, body := invGet(t, ids.handler, "/investments?currency=PLN&as_of=2025-12-31", false)
	if code != http.StatusOK {
		t.Fatalf("GET /investments code=%d", code)
	}
	for _, rKey := range []string{"1M", "3M", "YTD", "1Y", "3Y", "5Y", "ALL"} {
		needle := fmt.Sprintf(`data-range="%s"`, rKey)
		if !strings.Contains(body, needle) {
			t.Errorf("missing investments range pill %s", needle)
		}
	}
	for _, want := range []string{
		`class="chart-mode-btn is-active" data-range="ALL" aria-pressed="true"`,
		`id="investments-range-twr-pill"`,
		"/static/js/investments-chart.js",
		"/static/js/investments-groups.js",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("investments missing %q", want)
		}
	}

	code, partial := invGet(t, ids.handler, "/investments?currency=USD&as_of=2025-12-31", true)
	if code != http.StatusOK {
		t.Fatalf("HTMX GET /investments code=%d", code)
	}
	if !strings.Contains(partial, `data-range="YTD"`) || !strings.Contains(partial, `id="investments-range-twr-pill"`) {
		t.Errorf("HTMX investments partial missing range pills or TWR pill")
	}
}

func TestInvestmentsChartReadoutAndDynamicLegend(t *testing.T) {
	ids, mgr := invSeedServer(t)
	code, body := invGet(t, ids.handler, "/investments?currency=PLN&as_of=2025-12-31", false)
	if code != http.StatusOK {
		t.Fatalf("GET /investments code=%d", code)
	}
	for _, want := range []string{
		`id="investments-chart-summary"`,
		`id="investments-period-default"`,
		`data-chart-hover`,
		`data-legend-series="value"`,
		`data-legend-series="cost"`,
		`data-legend-series="twr"`,
		"/static/js/investments-chart.js",
		"/static/js/investments-groups.js",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("investments chart HTML missing %q", want)
		}
	}
	chartJS, err := os.ReadFile(filepath.Join("static", "js", "investments-chart.js"))
	if err != nil {
		t.Fatalf("read investments-chart.js: %v", err)
	}
	for _, want := range []string{"AreaSeries", "bindHoverOverlay", "syncChartLegend"} {
		if !strings.Contains(string(chartJS), want) {
			t.Errorf("investments-chart.js missing %q", want)
		}
	}
	groupsJS, err := os.ReadFile(filepath.Join("static", "js", "investments-groups.js"))
	if err != nil {
		t.Fatalf("read investments-groups.js: %v", err)
	}
	if !strings.Contains(string(groupsJS), "initCollapsibleGroups") {
		t.Error("investments-groups.js missing initCollapsibleGroups")
	}

	if _, err := db.SaveUILanguage(context.Background(), mgr, db.UILanguagePL); err != nil {
		t.Fatalf("SaveUILanguage PL: %v", err)
	}
	code, plBody := invGet(t, ids.handler, "/investments?group_by=asset_class&as_of=2025-12-31", false)
	if code != http.StatusOK {
		t.Fatalf("GET /investments PL asset_class code=%d", code)
	}
	for _, want := range []string{
		"Pozycje według klasy aktywów",
		"Fundusze ETF",
		"Akcje",
		"Rozwiń wszystko",
		"Zwiń wszystko",
	} {
		if !strings.Contains(plBody, want) {
			t.Errorf("PL asset_class body missing %q", want)
		}
	}
}

func TestInvAssetClassLabelAndGroupPluralization(t *testing.T) {
	tr := mustTranslator(t)

	enCases := map[string]string{
		"EQUITY":    "Equities",
		"ETF":       "ETFs",
		"BOND_ETF":  "Bond ETFs",
		"REIT":      "REITs",
		"COMMODITY": "Commodities",
		"GOLD":      "Gold",
		"CRYPTO":    "Cryptocurrencies",
		"OTHER":     "Other",
	}
	for code, want := range enCases {
		if got := invAssetClassLabel(code, tr, "en"); got != want {
			t.Errorf("invAssetClassLabel(%q, en) = %q, want %q", code, got, want)
		}
	}

	plCases := map[string]string{
		"EQUITY":    "Akcje",
		"ETF":       "Fundusze ETF",
		"BOND_ETF":  "ETF obligacyjne",
		"REIT":      "REIT",
		"COMMODITY": "Surowce",
		"GOLD":      "Złoto",
		"CRYPTO":    "Kryptowaluty",
		"OTHER":     "Pozostałe",
		"CUSTOM":    "CUSTOM",
	}
	for code, want := range plCases {
		if got := invAssetClassLabel(code, tr, "pl"); got != want {
			t.Errorf("invAssetClassLabel(%q, pl) = %q, want %q", code, got, want)
		}
	}

	if got := invAssetClassLabel("EQUITY", nil, "en"); got != "EQUITY" {
		t.Errorf("invAssetClassLabel(nil tr) = %q, want EQUITY", got)
	}

	plPluralCases := []struct {
		count int
		want  string
	}{
		{0, "0 pozycji"},
		{1, "1 pozycja"},
		{2, "2 pozycje"},
		{3, "3 pozycje"},
		{4, "4 pozycje"},
		{5, "5 pozycji"},
		{12, "12 pozycji"},
		{14, "14 pozycji"},
		{22, "22 pozycje"},
		{25, "25 pozycji"},
	}
	for _, tc := range plPluralCases {
		if got := invGroupPositionsLabel(tc.count, tr, "pl"); got != tc.want {
			t.Errorf("invGroupPositionsLabel(%d, pl) = %q, want %q", tc.count, got, tc.want)
		}
	}

	enPluralCases := []struct {
		count int
		want  string
	}{
		{0, "0 positions"},
		{1, "1 position"},
		{2, "2 positions"},
		{5, "5 positions"},
	}
	for _, tc := range enPluralCases {
		if got := invGroupPositionsLabel(tc.count, tr, "en"); got != tc.want {
			t.Errorf("invGroupPositionsLabel(%d, en) = %q, want %q", tc.count, got, tc.want)
		}
	}
	if got := invGroupPositionsLabel(1, nil, "en"); got != "1 position" {
		t.Errorf("invGroupPositionsLabel(1, nil) = %q, want 1 position", got)
	}
	if got := invGroupPositionsLabel(3, nil, "en"); got != "3 positions" {
		t.Errorf("invGroupPositionsLabel(3, nil) = %q, want 3 positions", got)
	}
}

func TestInvestmentsAssetClassEmptyStateGroupedSearchAndPositionDetailChart(t *testing.T) {
	emptyPath := filepath.Join(t.TempDir(), "empty_ac.db")
	emptyMgr, _, err := db.OpenInitialized(emptyPath)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	t.Cleanup(func() { _ = emptyMgr.Close() })
	emptySrv, err := NewServer(testConfig(emptyPath), Options{
		AppVersion: "test-version",
		RegisterRoutes: func(s *Server) {
			RegisterInvestmentsRoutes(s, emptyMgr)
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	code, emptyBody := invGet(t, emptySrv.Handler(), "/investments?group_by=asset_class", false)
	if code != http.StatusOK || !strings.Contains(emptyBody, "No grouped positions") {
		t.Fatalf("empty asset_class code=%d body=%s", code, emptyBody)
	}

	ids, _ := invSeedServer(t)
	code, groupedBody := invGet(t, ids.handler, "/investments?group_by=asset_class&as_of=2025-12-31", false)
	if code != http.StatusOK {
		t.Fatalf("grouped asset_class code=%d", code)
	}
	for _, want := range []string{"data-groups-tools", "data-groups-search", "data-groups-empty"} {
		if !strings.Contains(groupedBody, want) {
			t.Errorf("grouped asset_class body missing %q", want)
		}
	}
	if strings.Contains(groupedBody, "data-table-tools") {
		t.Errorf("grouped view must not duplicate per-group data-table-tools")
	}
	if strings.Contains(groupedBody, `<span class="badge">EQUITY</span>`) || strings.Contains(groupedBody, `<span class="badge">ETF</span>`) {
		t.Errorf("grouped asset_class view must not render raw enum badge")
	}

	code, detailBody := invGet(t, ids.handler, fmt.Sprintf("/investments/positions/%d?currency=PLN&as_of=2025-12-31", ids.vwceID), false)
	if code != http.StatusOK {
		t.Fatalf("position detail code=%d", code)
	}
	for _, want := range []string{
		`data-chart-hover`,
		`id="position-avg-cost-legend"`,
		"/static/js/position-chart.js",
	} {
		if !strings.Contains(detailBody, want) {
			t.Errorf("position detail HTML missing %q", want)
		}
	}
}
