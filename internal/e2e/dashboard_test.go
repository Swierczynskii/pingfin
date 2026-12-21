package e2e

import (
	"math"
	"net/http"
	"net/url"
	"testing"
)

// TestDashboardRendersSeededNetWorth covers the core dashboard journey:
// the snapshot page renders every asset pillar from the seeded ledger and
// its history JSON agrees with the headline total.
func TestDashboardRendersSeededNetWorth(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	page := e.mustGet("/?as_of=" + asOf)
	for _, want := range []string{
		"PingFin — Overview",
		"Net Worth",
		"Portfolio Allocation",
		"Treasury Bonds",
		"Cash &amp; Deposits",
		"Inflation (CPI)",
		"PKN",
		"EDO, TOS, OTS",
	} {
		e.assertContains(page, want)
	}

	hist := e.history("PLN", asOf)
	if hist.Currency != "PLN" || hist.AsOf != asOf {
		t.Fatalf("history meta = %s/%s, want PLN/%s", hist.Currency, hist.AsOf, asOf)
	}
	if len(hist.CPIMonthly) != 18 {
		t.Errorf("cpi_monthly entries = %d, want 18", len(hist.CPIMonthly))
	}
	last := hist.lastPoint(t)
	if last.Time != asOf {
		t.Errorf("last history point = %s, want %s", last.Time, asOf)
	}
	for name, v := range map[string]float64{"total": last.Total, "cash": last.Cash, "investments": last.Investments, "bonds": last.Bonds, "cost basis": last.CostBasis} {
		if v <= 0 {
			t.Errorf("%s component = %v, want > 0", name, v)
		}
	}
	sum := last.Cash + last.Investments + last.Bonds
	if math.Abs(sum-last.Total) > 0.01 {
		t.Errorf("total %v != cash+investments+bonds %v", last.Total, sum)
	}
}

// TestDashboardCurrencySwitchAndCPIContract covers PLN/USD switching and
// the inflation toggle contract (the CPI readings the chart needs).
func TestDashboardCurrencySwitchAndCPIContract(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	pln := e.history("PLN", asOf)
	usdPage := e.mustGet("/?currency=USD&as_of=" + asOf)
	e.assertContains(usdPage, "Net Worth (USD)")
	usd := e.history("USD", asOf)
	if usd.Currency != "USD" {
		t.Fatalf("history currency = %q, want USD", usd.Currency)
	}

	plnTotal, usdTotal := pln.lastPoint(t).Total, usd.lastPoint(t).Total
	// The seeded 2024-06-30 NBP mid for USD is 4.05 PLN; both reports
	// convert the other side through that same rate, so the totals must
	// be reciprocal up to rounding.
	got := plnTotal / usdTotal
	if math.Abs(got-4.05) > 0.005 {
		t.Errorf("PLN/USD total ratio = %.4f, want 4.05", got)
	}

	if len(pln.CPIMonthly) == 0 || len(usd.CPIMonthly) == 0 {
		t.Fatalf("cpi_monthly must be present for the inflation toggle in both currencies")
	}
	if pln.CPIMonthly["2024-06"] != 260 {
		t.Errorf("2024-06 CPI = %d bps, want 260", pln.CPIMonthly["2024-06"])
	}
}

// TestDashboardLanguageSwitch covers the EN/PL i18n journey end to end:
// save the language in settings, then observe the dashboard render in it.
func TestDashboardLanguageSwitch(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	e.assertContains(e.mustGet("/"), "PingFin — Overview")
	e.assertContains(e.mustGet("/"), "Net Worth")

	form := url.Values{
		"ui_language":          {"pl"},
		"market_data_provider": {"yfinance"},
		"reporting_currency":   {"PLN"},
		"stooq_base_url":       {"https://stooq.com/q/d/l/?s={symbol}&i=d"},
	}
	e.mustPostForm("/settings/market-data", form)
	e.assertContains(e.mustGet("/"), "Pulpit")
	e.assertContains(e.mustGet("/"), "Wartość netto")

	form.Set("ui_language", "en")
	e.mustPostForm("/settings/market-data", form)
	e.assertContains(e.mustGet("/"), "PingFin — Overview")
}

// TestDashboardHistoryValidation verifies user-facing input handling on
// the history endpoint (bad currency falls back, bad date is a 400).
func TestDashboardHistoryValidation(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	fallback := e.history("GBP", asOf)
	if fallback.Currency != "PLN" {
		t.Errorf("unsupported currency fell back to %q, want PLN", fallback.Currency)
	}
	resp := e.get("/dashboard/history.json?currency=PLN&as_of=2024-13-40")
	e.mustStatus(resp, http.StatusBadRequest)
	e.assertContains(resp, "Invalid as_of date")
}
