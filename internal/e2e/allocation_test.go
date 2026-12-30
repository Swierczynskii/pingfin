package e2e

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func panelHTML(t *testing.T, body, mode string) string {
	t.Helper()
	marker := `data-allocation-mode-panel="` + mode + `"`
	start := strings.Index(body, marker)
	if start < 0 {
		t.Fatalf("allocation panel %q not found", mode)
	}
	rest := body[start+len(marker):]
	next := strings.Index(rest, `data-allocation-mode-panel="`)
	if next < 0 {
		next = strings.Index(rest, `<section class="section" aria-labelledby="history-heading">`)
	}
	if next >= 0 {
		rest = rest[:next]
	}
	return rest
}

func TestDashboardAllocationBreakdownModesE2E(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	for _, ccy := range []string{"PLN", "USD"} {
		page := e.mustGet("/?currency=" + ccy + "&as_of=" + asOf)
		for _, want := range []string{
			`data-allocation-mode="assets"`,
			`data-allocation-mode="pillars"`,
			`data-allocation-mode="currency"`,
			`data-allocation-mode="wrapper"`,
			"Assets", "Pillars", "Currency Exposure", "Tax Wrapper",
			"/static/js/dashboard-allocation.js",
		} {
			e.assertContains(page, want)
		}
		currencyPanel := panelHTML(t, page.text(), "currency")
		for _, want := range []string{"PLN", "USD", "EUR", "fill: var(--color-series-"} {
			if !strings.Contains(currencyPanel, want) {
				t.Errorf("%s currency panel missing %q", ccy, want)
			}
		}
		wrapperPanel := panelHTML(t, page.text(), "wrapper")
		for _, want := range []string{"STANDARD", "IKE", "IKZE", "OKI", "fill: var(--color-series-"} {
			if !strings.Contains(wrapperPanel, want) {
				t.Errorf("%s wrapper panel missing %q", ccy, want)
			}
		}
		currencyTokens := []string{
			"--color-series-ochre", "--color-series-indigo", "--color-series-celadon",
		}
		for _, token := range currencyTokens {
			if !strings.Contains(currencyPanel, token) {
				t.Errorf("%s currency panel missing token %q", ccy, token)
			}
		}
		wrapperTokens := []string{
			"--color-series-indigo", "--color-series-celadon", "--color-series-ochre", "--color-series-plum",
		}
		for _, token := range wrapperTokens {
			if !strings.Contains(wrapperPanel, token) {
				t.Errorf("%s wrapper panel missing token %q", ccy, token)
			}
		}
		if !strings.Contains(currencyPanel, "data-donut-slice=") || !strings.Contains(wrapperPanel, "data-donut-slice=") {
			t.Errorf("%s breakdown panels missing donut slices", ccy)
		}
		assetsPanel := panelHTML(t, page.text(), "assets")
		for _, want := range []string{
			"heatmap-tier--",
			`data-allocation-legend="treemap"`,
			`data-allocation-legend="donut"`,
		} {
			if !strings.Contains(assetsPanel, want) {
				t.Errorf("%s assets panel missing %q", ccy, want)
			}
		}
	}

	allocJS := e.mustGet("/static/js/dashboard-allocation.js?v=e2e")
	for _, want := range []string{"applyAllocationMode", "pingfin.allocationMode", "data-allocation-legend"} {
		e.assertContains(allocJS, want)
	}

	htmx := e.do(http.MethodGet, "/?currency=USD&as_of="+asOf, map[string]string{"HX-Request": "true"}, nil)
	e.mustStatus(htmx, http.StatusOK)
	if strings.Contains(htmx.text(), "<!DOCTYPE html>") {
		t.Fatalf("htmx allocation response must be a partial")
	}
	for _, want := range []string{
		`data-allocation-mode="currency"`,
		`data-allocation-mode="wrapper"`,
		"Currency Exposure",
		"Tax Wrapper",
	} {
		e.assertContains(htmx, want)
	}

	form := url.Values{
		"ui_language":          {"pl"},
		"market_data_provider": {"yfinance"},
		"reporting_currency":   {"PLN"},
	}
	e.mustPostForm("/settings/market-data", form)
	pl := e.mustGet("/?currency=PLN&as_of=" + asOf)
	for _, want := range []string{
		"Aktywa", "Filary", "Waluty", "Opakowania",
		"Ekspozycja walutowa", "Opakowanie podatkowe",
		`data-allocation-mode="currency"`,
		`data-allocation-mode="wrapper"`,
	} {
		e.assertContains(pl, want)
	}
	plCurrency := panelHTML(t, pl.text(), "currency")
	if !strings.Contains(plCurrency, "Ekspozycja walutowa") || !strings.Contains(plCurrency, "PLN") {
		t.Errorf("PL currency panel missing localized content")
	}
	plWrapper := panelHTML(t, pl.text(), "wrapper")
	if !strings.Contains(plWrapper, "Opakowanie podatkowe") || !strings.Contains(plWrapper, "IKZE") {
		t.Errorf("PL wrapper panel missing localized content")
	}
}
