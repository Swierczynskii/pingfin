package e2e

import (
	"net/http"
	"net/url"
	"testing"
)

func TestTargetAllocationRebalanceFlow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	page := e.mustGet("/?as_of=" + asOf)
	e.assertContains(page, "Target Allocation &amp; Rebalancing")
	e.assertContains(page, `<details id="rebalance-panel" class="rebalance-panel" open>`)
	e.assertContains(page, `<summary class="rebalance-summary">`)
	e.assertContains(page, `name="investments_pct"`)
	e.assertContains(page, `name="bonds_pct"`)
	e.assertContains(page, `name="cash_pct"`)
	e.assertContains(page, `name="new_cash"`)
	e.assertContains(page, "privacy-mask")
	e.assertContains(page, `class="form-input mono privacy-mask"`)

	badSum := e.postForm("/dashboard/rebalance-targets", url.Values{
		"investments_pct": {"50"},
		"bonds_pct":       {"20"},
		"cash_pct":        {"20"},
		"currency":        {"PLN"},
		"as_of":           {asOf},
	})
	e.mustStatus(badSum, http.StatusUnprocessableEntity)
	e.assertContains(badSum, "Target percentages must sum to 100%")
	e.assertContains(badSum, "current sum: 90%")
	if n := e.scalar("SELECT COUNT(*) FROM app_settings WHERE key IN ('investments_pct','bonds_pct','cash_pct')"); n != 0 {
		t.Fatalf("invalid target sum persisted %d rows, want 0", n)
	}

	badValue := e.postForm("/dashboard/rebalance-targets", url.Values{
		"investments_pct": {"abc"},
		"bonds_pct":       {"20"},
		"cash_pct":        {"80"},
		"currency":        {"PLN"},
		"as_of":           {asOf},
	})
	e.mustStatus(badValue, http.StatusUnprocessableEntity)
	e.assertContains(badValue, "Enter valid percentages for all pillars.")

	saved := e.postForm("/dashboard/rebalance-targets", url.Values{
		"investments_pct": {"63"},
		"bonds_pct":       {"4"},
		"cash_pct":        {"33"},
		"currency":        {"PLN"},
		"as_of":           {asOf},
	})
	e.mustStatus(saved, http.StatusOK)
	e.assertContains(saved, "Target allocation saved.")
	if got := e.settingValue("investments_pct"); got != "63" {
		t.Errorf("investments_pct = %q, want 63", got)
	}
	if got := e.settingValue("bonds_pct"); got != "4" {
		t.Errorf("bonds_pct = %q, want 4", got)
	}
	if got := e.settingValue("cash_pct"); got != "33" {
		t.Errorf("cash_pct = %q, want 33", got)
	}

	dashboard := e.mustGet("/?as_of=" + asOf)
	e.assertContains(dashboard, "62.98%")
	e.assertContains(dashboard, "3.53%")
	e.assertContains(dashboard, "33.48%")
	e.assertContains(dashboard, "-0.02 pp")
	e.assertContains(dashboard, "-0.47 pp")
	e.assertContains(dashboard, "0.48 pp")
	e.assertContains(dashboard, `value="63"`)

	preview := e.postForm("/dashboard/rebalance-preview", url.Values{
		"new_cash": {"1000"},
		"currency": {"PLN"},
		"as_of":    {asOf},
	})
	e.mustStatus(preview, http.StatusOK)
	e.assertContains(preview, `data-rebalance-suggested="investments">250.18 PLN</span>`)
	e.assertContains(preview, `data-rebalance-suggested="bonds">749.82 PLN</span>`)
	e.assertContains(preview, `data-rebalance-suggested="cash">0.00 PLN</span>`)
	e.assertContains(preview, `data-rebalance-total-suggested>1 000.00 PLN</span>`)
	e.assertContains(preview, `class="privacy-mask" data-rebalance-suggested="investments"`)
	e.assertContains(preview, `class="num privacy-mask" data-rebalance-value="investments"`)
	e.assertContains(preview, `class="form-input mono privacy-mask"`)
	e.assertContains(preview, `value="1000"`)

	htmxPreview := e.postFormWithHeaders("/dashboard/rebalance-preview", url.Values{
		"new_cash": {"1000"},
		"currency": {"PLN"},
		"as_of":    {asOf},
	}, map[string]string{"HX-Request": "true"})
	e.mustStatus(htmxPreview, http.StatusOK)
	e.assertNotContains(htmxPreview, "<html")
	e.assertContains(htmxPreview, `id="rebalance-panel"`)
	e.assertContains(htmxPreview, `data-rebalance-suggested="bonds">749.82 PLN</span>`)

	getPreview := e.mustStatus(e.do(http.MethodGet, "/dashboard/rebalance-preview?new_cash=1000&currency=PLN&as_of="+asOf, map[string]string{"HX-Request": "true"}, nil), http.StatusOK)
	e.assertNotContains(getPreview, "<html")
	e.assertContains(getPreview, `<details id="rebalance-panel" class="rebalance-panel" open>`)
	e.assertContains(getPreview, `data-rebalance-suggested="investments">250.18 PLN</span>`)
	e.assertContains(getPreview, `data-rebalance-suggested="bonds">749.82 PLN</span>`)
	e.assertContains(getPreview, `data-rebalance-suggested="cash">0.00 PLN</span>`)

	badCash := e.postForm("/dashboard/rebalance-preview", url.Values{
		"new_cash": {"-5"},
		"currency": {"PLN"},
		"as_of":    {asOf},
	})
	e.mustStatus(badCash, http.StatusUnprocessableEntity)
	e.assertContains(badCash, "Enter a valid non-negative amount for new cash.")

	plForm := url.Values{
		"ui_language":          {"pl"},
		"market_data_provider": {"yfinance"},
		"reporting_currency":   {"PLN"},
		"stooq_base_url":       {"https://stooq.com/q/d/l/?s={symbol}&i=d"},
	}
	e.mustPostForm("/settings/market-data", plForm)
	plPage := e.mustGet("/?as_of=" + asOf)
	e.assertContains(plPage, "Docelowa alokacja i rebalansowanie")
	e.assertContains(plPage, "p.p.")
	e.assertContains(plPage, "Zapisz cele")

	plBadSum := e.postForm("/dashboard/rebalance-targets", url.Values{
		"investments_pct": {"50"},
		"bonds_pct":       {"20"},
		"cash_pct":        {"20"},
		"currency":        {"PLN"},
		"as_of":           {asOf},
	})
	e.mustStatus(plBadSum, http.StatusUnprocessableEntity)
	e.assertContains(plBadSum, "Docelowe udziały muszą sumować się do 100%")
	e.assertContains(plBadSum, "obecna suma: 90%")
	if got := e.settingValue("investments_pct"); got != "63" {
		t.Errorf("localized invalid sum overwrote investments_pct = %q, want 63", got)
	}
}

func TestTargetAllocationUpdateAndAllUnderweightSplit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	initial := e.postForm("/dashboard/rebalance-targets", url.Values{
		"investments_pct": {"63"},
		"bonds_pct":       {"4"},
		"cash_pct":        {"33"},
		"currency":        {"PLN"},
		"as_of":           {asOf},
	})
	e.mustStatus(initial, http.StatusOK)

	badUpdate := e.postForm("/dashboard/rebalance-targets", url.Values{
		"investments_pct": {"50"},
		"bonds_pct":       {"25"},
		"cash_pct":        {"20"},
		"currency":        {"PLN"},
		"as_of":           {asOf},
	})
	e.mustStatus(badUpdate, http.StatusUnprocessableEntity)
	e.assertContains(badUpdate, "current sum: 95%")
	if got := e.settingValue("investments_pct"); got != "63" {
		t.Errorf("invalid update overwrote investments_pct = %q, want 63", got)
	}
	if got := e.settingValue("cash_pct"); got != "33" {
		t.Errorf("invalid update overwrote cash_pct = %q, want 33", got)
	}

	updated := e.postFormWithHeaders("/dashboard/rebalance-targets", url.Values{
		"investments_pct": {"50"},
		"bonds_pct":       {"25"},
		"cash_pct":        {"25"},
		"currency":        {"PLN"},
		"as_of":           {asOf},
	}, map[string]string{"HX-Request": "true"})
	e.mustStatus(updated, http.StatusOK)
	e.assertNotContains(updated, "<html")
	e.assertContains(updated, `id="rebalance-panel"`)
	e.assertContains(updated, "Target allocation saved.")
	e.assertContains(updated, `value="50"`)
	if got := e.settingValue("investments_pct"); got != "50" {
		t.Errorf("investments_pct after update = %q, want 50", got)
	}
	if got := e.settingValue("bonds_pct"); got != "25" {
		t.Errorf("bonds_pct after update = %q, want 25", got)
	}
	if got := e.settingValue("cash_pct"); got != "25" {
		t.Errorf("cash_pct after update = %q, want 25", got)
	}

	dashboard := e.mustGet("/?as_of=" + asOf)
	e.assertContains(dashboard, "12.98 pp")
	e.assertContains(dashboard, "21.47 pp")
	e.assertContains(dashboard, "8.48 pp")
	e.assertContains(dashboard, `value="50"`)
	e.assertContains(dashboard, `value="25"`)

	allUnderweight := e.postForm("/dashboard/rebalance-preview", url.Values{
		"new_cash": {"100000"},
		"currency": {"PLN"},
		"as_of":    {asOf},
	})
	e.mustStatus(allUnderweight, http.StatusOK)
	e.assertContains(allUnderweight, `data-rebalance-suggested="investments">18 469.43 PLN</span>`)
	e.assertContains(allUnderweight, `data-rebalance-suggested="bonds">77 132.24 PLN</span>`)
	e.assertContains(allUnderweight, `data-rebalance-suggested="cash">4 398.33 PLN</span>`)
	e.assertContains(allUnderweight, `data-rebalance-total-suggested>100 000.00 PLN</span>`)

	zeroCash := e.postForm("/dashboard/rebalance-preview", url.Values{
		"new_cash": {"0"},
		"currency": {"PLN"},
		"as_of":    {asOf},
	})
	e.mustStatus(zeroCash, http.StatusOK)
	e.assertContains(zeroCash, `data-rebalance-suggested="investments">0.00 PLN</span>`)
	e.assertContains(zeroCash, `data-rebalance-suggested="bonds">0.00 PLN</span>`)
	e.assertContains(zeroCash, `data-rebalance-suggested="cash">0.00 PLN</span>`)

	usdPreview := e.postForm("/dashboard/rebalance-preview", url.Values{
		"new_cash": {"1000"},
		"currency": {"USD"},
		"as_of":    {asOf},
	})
	e.mustStatus(usdPreview, http.StatusOK)
	e.assertContains(usdPreview, `name="currency" value="USD"`)
	e.assertContains(usdPreview, `data-rebalance-total-suggested>1 000.00 USD</span>`)
	e.assertContains(usdPreview, `data-rebalance-suggested="investments">`)
	e.assertContains(usdPreview, "USD</span>")

	usdPage := e.mustGet("/?currency=USD&as_of=" + asOf)
	e.assertContains(usdPage, "Target Allocation &amp; Rebalancing")
	e.assertContains(usdPage, `value="USD"`)
}

func TestTargetAllocationHTMXValidationErrors(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	page := e.mustGet("/?as_of=" + asOf)
	e.assertContains(page, `evt.detail.xhr.status === 422`)
	e.assertContains(page, `evt.detail.shouldSwap = true`)
	e.assertContains(page, `evt.detail.isError = false`)
	e.assertContains(page, `class="form-input mono privacy-mask"`)

	badSum := e.postFormWithHeaders("/dashboard/rebalance-targets", url.Values{
		"investments_pct": {"50"},
		"bonds_pct":       {"20"},
		"cash_pct":        {"20"},
		"currency":        {"PLN"},
		"as_of":           {asOf},
	}, map[string]string{"HX-Request": "true"})
	e.mustStatus(badSum, http.StatusUnprocessableEntity)
	e.assertNotContains(badSum, "<html")
	e.assertContains(badSum, `id="rebalance-panel"`)
	e.assertContains(badSum, `<div class="banner banner-error" role="alert">`)
	e.assertContains(badSum, "Target percentages must sum to 100%")
	e.assertContains(badSum, "current sum: 90%")
	e.assertContains(badSum, `value="50"`)

	badCash := e.postFormWithHeaders("/dashboard/rebalance-preview", url.Values{
		"new_cash": {"-5"},
		"currency": {"PLN"},
		"as_of":    {asOf},
	}, map[string]string{"HX-Request": "true"})
	e.mustStatus(badCash, http.StatusUnprocessableEntity)
	e.assertNotContains(badCash, "<html")
	e.assertContains(badCash, `id="rebalance-panel"`)
	e.assertContains(badCash, `<div class="banner banner-error" role="alert">`)
	e.assertContains(badCash, "Enter a valid non-negative amount for new cash.")
	e.assertContains(badCash, `value="-5"`)

	plForm := url.Values{
		"ui_language":          {"pl"},
		"market_data_provider": {"yfinance"},
		"reporting_currency":   {"PLN"},
		"stooq_base_url":       {"https://stooq.com/q/d/l/?s={symbol}&i=d"},
	}
	e.mustPostForm("/settings/market-data", plForm)

	plBadSum := e.postFormWithHeaders("/dashboard/rebalance-targets", url.Values{
		"investments_pct": {"50"},
		"bonds_pct":       {"20"},
		"cash_pct":        {"20"},
		"currency":        {"PLN"},
		"as_of":           {asOf},
	}, map[string]string{"HX-Request": "true"})
	e.mustStatus(plBadSum, http.StatusUnprocessableEntity)
	e.assertNotContains(plBadSum, "<html")
	e.assertContains(plBadSum, `<div class="banner banner-error" role="alert">`)
	e.assertContains(plBadSum, "Docelowe udziały muszą sumować się do 100%")
	e.assertContains(plBadSum, "obecna suma: 90%")

	plBadCash := e.postFormWithHeaders("/dashboard/rebalance-preview", url.Values{
		"new_cash": {"-5"},
		"currency": {"PLN"},
		"as_of":    {asOf},
	}, map[string]string{"HX-Request": "true"})
	e.mustStatus(plBadCash, http.StatusUnprocessableEntity)
	e.assertNotContains(plBadCash, "<html")
	e.assertContains(plBadCash, `<div class="banner banner-error" role="alert">`)
	e.assertContains(plBadCash, "Podaj poprawną, nieujemną kwotę nowej gotówki.")
}
