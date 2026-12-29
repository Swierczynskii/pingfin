package web

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"pingfin/internal/db"
)

func TestCRUDPhysicalGoldPresetAndQuantityUnit(t *testing.T) {
	env := newCrudTestEnv(t)

	page := env.get("/instruments", nil)
	assertStatus(t, page, http.StatusOK, "GET /instruments")
	assertContains(t, page,
		`data-prefill-instrument`,
		`data-prefill-ticker="XAU"`,
		`data-prefill-asset-class="GOLD"`,
		`data-prefill-exchange-mic="XXXX"`,
		`data-prefill-yfinance-symbol="GC=F"`,
		`data-prefill-quantity-unit="GRAM"`,
		`data-prefill-currency="USD"`,
		`data-prefill-preferred-provider="AUTO"`,
		"Physical Gold (g)",
		`name="quantity_unit"`,
		`<option value="UNIT" selected>Unit</option>`,
		`<option value="GRAM">Gram (g)</option>`,
		`<option value="TROY_OZ">Troy ounce (oz)</option>`,
		`<option value="GOLD">`,
	)

	goldForm := func(unit string) url.Values {
		return url.Values{
			"ticker": {"XAU"}, "exchange_mic": {"XXXX"}, "isin": {""},
			"name": {"Physical Gold (g)"}, "asset_class": {"GOLD"}, "currency": {"USD"},
			"quantity_unit": {unit}, "yfinance_symbol": {"GC=F"}, "preferred_provider": {"AUTO"},
		}
	}
	rec := env.post(t, "/instruments", goldForm("GRAM"), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "create physical gold")
	assertContains(t, rec, "Instrument saved", "Physical Gold (g)", "yf:GC=F", "GOLD")

	rows, err := db.ListInstruments(context.Background(), env.mgr.Queries())
	if err != nil {
		t.Fatal(err)
	}
	var gold db.Instrument
	for _, r := range rows {
		if r.Ticker == "XAU" {
			gold = r
		}
	}
	if gold.ID == 0 || gold.AssetClass != "GOLD" || gold.QuantityUnit != "GRAM" ||
		gold.ExchangeMIC != "XXXX" || gold.Currency != "USD" {
		t.Fatalf("persisted gold instrument = %+v", gold)
	}

	edit := env.get("/instruments/"+strconv.FormatInt(gold.ID, 10)+"/edit", bondsHTMXHeaders)
	assertStatus(t, edit, http.StatusOK, "GET gold edit")
	assertContains(t, edit, `<option value="GOLD" selected>GOLD</option>`, `<option value="GRAM" selected>Gram (g)</option>`)

	rec = env.post(t, "/instruments", goldForm("BAR"), bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusUnprocessableEntity, "invalid quantity unit")
	assertContains(t, rec, "quantity_unit must be one of UNIT, GRAM, TROY_OZ.")

	update := goldForm("TROY_OZ")
	update.Set("name", "Physical Gold (oz)")
	rec = env.post(t, "/instruments/"+strconv.FormatInt(gold.ID, 10), update, bondsCRUDHTMXHeaders)
	assertStatus(t, rec, http.StatusOK, "update gold unit")
	updated, err := db.GetInstrument(context.Background(), env.mgr.Queries(), gold.ID)
	if err != nil || updated == nil {
		t.Fatalf("GetInstrument: %v", err)
	}
	if updated.QuantityUnit != "TROY_OZ" || updated.Name != "Physical Gold (oz)" {
		t.Fatalf("updated gold = %+v", updated)
	}
}

func TestInvestmentsGoldUnitSuffixAndLabel(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "pingfin.db")
	mgr, _, err := db.OpenInitialized(dbPath)
	if err != nil {
		t.Fatalf("OpenInitialized: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	ctx := context.Background()
	q := mgr.Queries()

	acc, err := db.CreateAccount(ctx, q, db.AccountInput{Name: "Metals Broker", Broker: "XTB", AccountType: "BROKERAGE", TaxWrapper: "STANDARD", Currency: "PLN"})
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	gram, err := db.CreateInstrument(ctx, q, db.InstrumentInput{ExchangeMIC: "XXXX", Ticker: "XAU", Name: "Physical Gold (g)", AssetClass: "GOLD", Currency: "PLN", QuantityUnit: "GRAM"})
	if err != nil {
		t.Fatalf("CreateInstrument gram: %v", err)
	}
	oz, err := db.CreateInstrument(ctx, q, db.InstrumentInput{ExchangeMIC: "XXXX", Ticker: "XAUOZ", Name: "Physical Gold (oz)", AssetClass: "GOLD", Currency: "PLN", QuantityUnit: "TROY_OZ"})
	if err != nil {
		t.Fatalf("CreateInstrument oz: %v", err)
	}
	for _, in := range []db.TransactionInput{
		{AccountID: acc.ID, InstrumentID: &gram.ID, TxType: "BUY", TradeDate: "2025-01-15", Quantity: invDec(t, "10"), Price: invDec(t, "100"), GrossAmount: invDec(t, "1000"), Currency: "PLN"},
		{AccountID: acc.ID, InstrumentID: &oz.ID, TxType: "BUY", TradeDate: "2025-02-01", Quantity: invDec(t, "2"), Price: invDec(t, "200"), GrossAmount: invDec(t, "400"), Currency: "PLN"},
	} {
		if _, err := db.CreateTransaction(ctx, q, in); err != nil {
			t.Fatalf("CreateTransaction: %v", err)
		}
	}
	if _, err := db.CreateManualPrice(ctx, q, db.ManualPriceInput{InstrumentID: gram.ID, PriceDate: "2025-12-31", Price: invDec(t, "120"), Currency: "PLN"}); err != nil {
		t.Fatalf("manual price gram: %v", err)
	}
	if _, err := db.CreateManualPrice(ctx, q, db.ManualPriceInput{InstrumentID: oz.ID, PriceDate: "2025-12-31", Price: invDec(t, "250"), Currency: "PLN"}); err != nil {
		t.Fatalf("manual price oz: %v", err)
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

	code, body := invGet(t, h, "/investments?currency=PLN&as_of=2025-12-31", false)
	if code != http.StatusOK {
		t.Fatalf("GET /investments status=%d body=%s", code, body)
	}
	for _, want := range []string{
		`data-sort-value="10">10 g</td>`,
		`data-sort-value="2">2 oz</td>`,
		"XAU", "Physical Gold (g)", "XAUOZ", "Physical Gold (oz)",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("position table missing %q", want)
		}
	}

	code, body = invGet(t, h, "/investments?currency=PLN&group_by=asset_class&as_of=2025-12-31", false)
	if code != http.StatusOK {
		t.Fatalf("GET /investments grouped status=%d body=%s", code, body)
	}
	for _, want := range []string{`data-group-key="asset_class-GOLD"`, `<span class="group-label">Gold</span>`, "2 positions"} {
		if !strings.Contains(body, want) {
			t.Errorf("gold group missing %q", want)
		}
	}

	for _, tc := range []struct {
		id      int64
		summary string
		cell    string
	}{
		{gram.ID, `<span class="summary-value">10 g</span>`, `<td class="num">10 g</td>`},
		{oz.ID, `<span class="summary-value">2 oz</span>`, `<td class="num">2 oz</td>`},
	} {
		code, detail := invGet(t, h, "/investments/positions/"+strconv.FormatInt(tc.id, 10)+"?currency=PLN&as_of=2025-12-31", false)
		if code != http.StatusOK {
			t.Fatalf("detail %d status=%d body=%s", tc.id, code, detail)
		}
		if !strings.Contains(detail, tc.summary) {
			t.Errorf("detail %d missing summary %q", tc.id, tc.summary)
		}
		if got := strings.Count(detail, tc.cell); got < 3 {
			t.Errorf("detail %d unit suffix cell count = %d, want >= 3", tc.id, got)
		}
	}
}
