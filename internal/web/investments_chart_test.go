package web

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"pingfin/internal/db"
)

func almostEqualFloat(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func TestPositionChartJSONAndSplitAdjustment(t *testing.T) {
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

	accStd, err := db.CreateAccount(ctx, q, db.AccountInput{
		Name: "XTB USD", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "USD",
	})
	if err != nil {
		t.Fatalf("CreateAccount STD: %v", err)
	}
	accIKE, err := db.CreateAccount(ctx, q, db.AccountInput{
		Name: "BOSSA IKE", Broker: "BOSSA", AccountType: "BROKERAGE", TaxWrapper: "IKE", Currency: "PLN",
	})
	if err != nil {
		t.Fatalf("CreateAccount IKE: %v", err)
	}

	isinAAPL := "US0378331005"
	aapl, err := db.CreateInstrument(ctx, q, db.InstrumentInput{
		ISIN: &isinAAPL, ExchangeMIC: "XNAS", Ticker: "AAPL", Name: "Apple Inc.", AssetClass: "EQUITY", Currency: "USD",
	})
	if err != nil {
		t.Fatalf("CreateInstrument AAPL: %v", err)
	}
	isinEmpty := "PL0000000001"
	emptyInst, err := db.CreateInstrument(ctx, q, db.InstrumentInput{
		ISIN: &isinEmpty, ExchangeMIC: "XWAR", Ticker: "NOPX", Name: "No Price ETF", AssetClass: "ETF", Currency: "PLN",
	})
	if err != nil {
		t.Fatalf("CreateInstrument NOPX: %v", err)
	}

	if _, err := db.CreateTransaction(ctx, q, db.TransactionInput{
		AccountID: accStd.ID, InstrumentID: &aapl.ID, TxType: "BUY", TradeDate: "2024-06-01",
		Quantity: invDec(t, "2"), Price: invDec(t, "800"), GrossAmount: invDec(t, "1600"), Fee: invDec(t, "0"), Currency: "USD",
	}); err != nil {
		t.Fatalf("CreateTransaction BUY: %v", err)
	}
	if _, err := db.CreateTransaction(ctx, q, db.TransactionInput{
		AccountID: accStd.ID, InstrumentID: &aapl.ID, TxType: "SELL", TradeDate: "2024-09-15",
		Quantity: invDec(t, "2"), Price: invDec(t, "220"), GrossAmount: invDec(t, "440"), Fee: invDec(t, "0"), Currency: "USD",
	}); err != nil {
		t.Fatalf("CreateTransaction SELL: %v", err)
	}

	mustExec("INSERT INTO fx_rates (rate_date, currency, rate_e6, table_no, source) VALUES ('2024-06-01', 'USD', 4000000, '001/A/NBP', 'NBP')")
	mustExec("INSERT INTO fx_rates (rate_date, currency, rate_e6, table_no, source) VALUES ('2024-12-31', 'USD', 4000000, '002/A/NBP', 'NBP')")
	mustExec("INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source) VALUES (?, '2024-06-01', 800000000, 'USD', 'YFINANCE')", aapl.ID)
	mustExec("INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source) VALUES (?, '2024-08-31', 210000000, 'USD', 'YFINANCE')", aapl.ID)
	mustExec("INSERT INTO market_prices (instrument_id, price_date, close_micros, currency, source) VALUES (?, '2024-09-15', 220000000, 'USD', 'YFINANCE')", aapl.ID)
	mustExec("INSERT INTO market_splits (instrument_id, split_date, ratio_e6, source) VALUES (?, '2024-08-31', 4000000, 'YFINANCE')", aapl.ID)
	if _, err := db.CreateManualPrice(ctx, q, db.ManualPriceInput{
		InstrumentID: aapl.ID, PriceDate: "2024-09-15", Price: invDec(t, "225"), Currency: "USD",
	}); err != nil {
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

	code, body := invGet(t, h, fmt.Sprintf("/investments/positions/%d/chart.json?as_of=2024-12-31&currency=PLN", aapl.ID), false)
	if code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", code, body)
	}
	var payload invPositionChartPayload
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload.InstrumentID != aapl.ID {
		t.Fatalf("instrument_id = %d, want %d", payload.InstrumentID, aapl.ID)
	}
	if payload.Currency != "USD" {
		t.Fatalf("currency = %q, want USD", payload.Currency)
	}
	if payload.Ticker != "AAPL" {
		t.Fatalf("ticker = %q, want AAPL", payload.Ticker)
	}
	if len(payload.Prices) != 3 {
		t.Fatalf("len(prices) = %d, want 3: %+v", len(payload.Prices), payload.Prices)
	}
	if payload.Prices[0].Time != "2024-06-01" || !almostEqualFloat(payload.Prices[0].Value, 200, 1e-6) {
		t.Fatalf("pre-split price = %+v, want 2024-06-01 @ 200", payload.Prices[0])
	}
	if payload.Prices[1].Time != "2024-08-31" || !almostEqualFloat(payload.Prices[1].Value, 210, 1e-6) {
		t.Fatalf("split-day price = %+v, want 2024-08-31 @ 210", payload.Prices[1])
	}
	if payload.Prices[2].Time != "2024-09-15" || !almostEqualFloat(payload.Prices[2].Value, 225, 1e-6) {
		t.Fatalf("manual override price = %+v, want 2024-09-15 @ 225", payload.Prices[2])
	}
	if len(payload.Markers) != 2 {
		t.Fatalf("len(markers) = %d, want 2: %+v", len(payload.Markers), payload.Markers)
	}
	if payload.Markers[0].Type != "BUY" || !almostEqualFloat(payload.Markers[0].Price, 200, 1e-6) || payload.Markers[0].Quantity != "2" || payload.Markers[0].Account != "XTB USD" {
		t.Fatalf("marker[0] = %+v", payload.Markers[0])
	}
	if payload.Markers[1].Type != "SELL" || !almostEqualFloat(payload.Markers[1].Price, 220, 1e-6) || payload.Markers[1].Quantity != "2" {
		t.Fatalf("marker[1] = %+v", payload.Markers[1])
	}
	if payload.AvgCost == nil || !almostEqualFloat(*payload.AvgCost, 200, 1e-6) {
		t.Fatalf("avg_cost = %v, want 200", payload.AvgCost)
	}

	codePre, bodyPre := invGet(t, h, fmt.Sprintf("/investments/positions/%d/chart.json?as_of=2024-08-01", aapl.ID), false)
	if codePre != http.StatusOK {
		t.Fatalf("pre-split expected 200, got %d: %s", codePre, bodyPre)
	}
	var prePayload invPositionChartPayload
	if err := json.Unmarshal([]byte(bodyPre), &prePayload); err != nil {
		t.Fatalf("unmarshal pre payload: %v", err)
	}
	if len(prePayload.Prices) != 1 || !almostEqualFloat(prePayload.Prices[0].Value, 800, 1e-6) {
		t.Fatalf("pre-split as_of prices = %+v, want single 800", prePayload.Prices)
	}
	if prePayload.AvgCost == nil || !almostEqualFloat(*prePayload.AvgCost, 800, 1e-6) {
		t.Fatalf("pre-split as_of avg_cost = %v, want 800", prePayload.AvgCost)
	}

	codeFilt, bodyFilt := invGet(t, h, fmt.Sprintf("/investments/positions/%d/chart.json?account_id=%d&tax_wrapper=IKE", aapl.ID, accIKE.ID), false)
	if codeFilt != http.StatusOK {
		t.Fatalf("filtered expected 200, got %d: %s", codeFilt, bodyFilt)
	}
	var filtPayload invPositionChartPayload
	if err := json.Unmarshal([]byte(bodyFilt), &filtPayload); err != nil {
		t.Fatalf("unmarshal filtered payload: %v", err)
	}
	if len(filtPayload.Markers) != 0 {
		t.Fatalf("filtered markers = %+v, want empty", filtPayload.Markers)
	}
	if filtPayload.AvgCost != nil {
		t.Fatalf("filtered avg_cost = %v, want nil", *filtPayload.AvgCost)
	}

	codeEmpty, bodyEmpty := invGet(t, h, fmt.Sprintf("/investments/positions/%d/chart.json", emptyInst.ID), false)
	if codeEmpty != http.StatusOK {
		t.Fatalf("empty expected 200, got %d: %s", codeEmpty, bodyEmpty)
	}
	var emptyPayload invPositionChartPayload
	if err := json.Unmarshal([]byte(bodyEmpty), &emptyPayload); err != nil {
		t.Fatalf("unmarshal empty payload: %v", err)
	}
	if len(emptyPayload.Prices) != 0 {
		t.Fatalf("empty prices = %+v, want []", emptyPayload.Prices)
	}

	if code404, _ := invGet(t, h, "/investments/positions/999999/chart.json", false); code404 != http.StatusNotFound {
		t.Fatalf("unknown instrument expected 404, got %d", code404)
	}
	if code404, _ := invGet(t, h, "/investments/positions/not-a-number/chart.json", false); code404 != http.StatusNotFound {
		t.Fatalf("bad instrument id expected 404, got %d", code404)
	}
	if code400, _ := invGet(t, h, fmt.Sprintf("/investments/positions/%d/chart.json?as_of=bad-date", aapl.ID), false); code400 != http.StatusBadRequest {
		t.Fatalf("bad as_of expected 400, got %d", code400)
	}
	if code400, _ := invGet(t, h, fmt.Sprintf("/investments/positions/%d/chart.json?account_id=abc", aapl.ID), false); code400 != http.StatusBadRequest {
		t.Fatalf("bad account_id expected 400, got %d", code400)
	}

	codePage, htmlBody := invGet(t, h, fmt.Sprintf("/investments/positions/%d?as_of=2024-12-31&currency=USD", aapl.ID), false)
	if codePage != http.StatusOK {
		t.Fatalf("position detail page expected 200, got %d", codePage)
	}
	wantSubstr := []string{
		"/static/vendor/lightweight-charts.standalone.production.js",
		"/static/js/charts.js",
		"/static/js/position-chart.js",
		`id="position-price-chart"`,
		`data-chart-hover`,
		`class="chart-controls-row"`,
		`class="control-cluster"`,
		`class="chart-control-group"`,
		fmt.Sprintf(`/investments/positions/%d/chart.json?currency=USD&amp;as_of=2024-12-31`, aapl.ID),
		`data-price-range="1M" data-range="1M" aria-pressed="false"`,
		`data-price-range="3M" data-range="3M" aria-pressed="false"`,
		`data-price-range="YTD" data-range="YTD" aria-pressed="false"`,
		`data-price-range="1Y" data-range="1Y" aria-pressed="false"`,
		`data-price-range="3Y" data-range="3Y" aria-pressed="false"`,
		`data-price-range="5Y" data-range="5Y" aria-pressed="false"`,
		`data-price-range="ALL" data-range="ALL" aria-pressed="true"`,
	}
	for _, s := range wantSubstr {
		if !strings.Contains(htmlBody, s) {
			t.Errorf("position detail HTML missing %q", s)
		}
	}
	rangeOrder := []string{"1M", "3M", "YTD", "1Y", "3Y", "5Y", "ALL"}
	prevIdx := -1
	for _, key := range rangeOrder {
		needle := fmt.Sprintf(`data-price-range="%s"`, key)
		idx := strings.Index(htmlBody, needle)
		if idx <= prevIdx {
			t.Errorf("range button %s out of order (idx=%d prev=%d)", key, idx, prevIdx)
		}
		prevIdx = idx
	}
	if strings.Contains(htmlBody, "unpkg.com") || strings.Contains(htmlBody, "cdn.jsdelivr.net") {
		t.Errorf("position detail HTML must not reference external CDNs")
	}
}
