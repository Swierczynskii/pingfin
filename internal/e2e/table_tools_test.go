package e2e

import (
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var (
	thSortableRE    = regexp.MustCompile(`(?s)<th[^>]*data-sort-key="[^"]+"[^>]*>\s*<button type="button" class="sort-btn"`)
	thSortableTagRE = regexp.MustCompile(`<th[^>]*data-sort-key="[^"]+"[^>]*>`)
	sortableTableRE = regexp.MustCompile(`(?s)<table[^>]*data-sortable[^>]*>(.*?)</table>`)
	sectionRE       = regexp.MustCompile(`(?s)<tbody>(.*?)</tbody>`)
	footRE          = regexp.MustCompile(`(?s)<tfoot>(.*?)</tfoot>`)
	searchRowRE     = regexp.MustCompile(`(?s)<tr data-search-text="([^"]*)">(.*?)</tr>`)
	sortValueRE     = regexp.MustCompile(`data-sort-value="([^"]*)"`)
)

func tableSection(t *testing.T, body string, re *regexp.Regexp, label string) string {
	t.Helper()
	match := re.FindStringSubmatch(body)
	if match == nil {
		t.Fatalf("page missing %s section", label)
	}
	return match[1]
}

func assertContainsAll(t *testing.T, resp *response, wants ...string) {
	t.Helper()
	body := resp.text()
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("response (%d) does not contain %q", resp.status, want)
		}
	}
}

func assertContainsNone(t *testing.T, resp *response, unwanted ...string) {
	t.Helper()
	body := resp.text()
	for _, item := range unwanted {
		if strings.Contains(body, item) {
			t.Errorf("response (%d) unexpectedly contains %q", resp.status, item)
		}
	}
}

func assertRawNumber(t *testing.T, raw, label string) {
	t.Helper()
	if raw == "" {
		return
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		t.Errorf("%s sort value %q is not a raw finite number", label, raw)
	}
}

func TestInvestmentsAndBondsTableToolsEndToEnd(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	investments := e.mustGet("/investments?as_of=" + asOf)
	assertContainsAll(t, investments, `<script src="/static/js/table-tools.js?v=e2e"></script>`)
	assertContainsAll(t, investments, "data-table-tools", "data-table-search",
		`placeholder="Search this table"`, `aria-label="Filter table rows"`,
		"No matching rows.", "data-sortable", `data-sort-key="market_value"`,
		`data-sort-key="weight"`, "Subtotal")

	invBody := investments.text()
	if got := len(thSortableRE.FindAllString(invBody, -1)); got != 11 {
		t.Fatalf("investments sortable header buttons = %d, want 11", got)
	}
	for _, th := range thSortableTagRE.FindAllString(invBody, -1) {
		if !strings.Contains(th, `aria-sort="none"`) {
			t.Errorf("investments sortable header missing aria-sort=none: %s", th)
		}
	}
	invTable := tableSection(t, invBody, sortableTableRE, "investments sortable table")
	invRows := searchRowRE.FindAllStringSubmatch(tableSection(t, invTable, sectionRE, "investments tbody"), -1)
	if len(invRows) == 0 {
		t.Fatal("investments table has no searchable rows")
	}
	var sawVWCE bool
	for _, row := range invRows {
		values := sortValueRE.FindAllStringSubmatch(row[2], -1)
		if len(values) != 11 {
			t.Fatalf("investments row %q has %d sort values, want 11", row[1], len(values))
		}
		if strings.TrimSpace(row[1]) == "" {
			t.Errorf("investments row %q has empty search text", row[0])
		}
		for i := 2; i < len(values); i++ {
			assertRawNumber(t, values[i][1], "investments row "+row[1])
		}
		if strings.HasPrefix(row[1], "VWCE ") {
			sawVWCE = true
			if row[1] != "VWCE Vanguard FTSE All-World UCITS ETF" {
				t.Errorf("VWCE search text = %q", row[1])
			}
			if values[0][1] != "vwce" {
				t.Errorf("VWCE instrument sort value = %q, want lowercase ticker", values[0][1])
			}
		}
	}
	if !sawVWCE {
		t.Error("investments table missing VWCE searchable row")
	}
	invFoot := tableSection(t, invTable, footRE, "investments tfoot")
	if strings.Contains(invFoot, "data-sort-value") || strings.Contains(invFoot, "data-search-text") {
		t.Error("investments tfoot must remain unannotated")
	}

	partial := e.do(http.MethodGet, "/investments?currency=USD&as_of="+asOf, map[string]string{"HX-Request": "true"}, nil)
	e.mustStatus(partial, http.StatusOK)
	e.assertNotContains(partial, "<!DOCTYPE html>")
	assertContainsAll(t, partial, "data-table-search", "data-sortable",
		`data-sort-key="market_value"`, `data-sort-value=`, `data-search-text=`)

	bonds := e.mustGet("/bonds?as_of=" + asOf)
	assertContainsAll(t, bonds, `<script src="/static/js/table-tools.js?v=e2e"></script>`)
	assertContainsAll(t, bonds, "data-table-tools", "data-table-search",
		`placeholder="Search this table"`, `aria-label="Filter table rows"`,
		"No matching rows.", "data-sortable", `data-sort-key="series"`,
		`data-sort-key="weight"`, `data-search-text="EDO EDO (10Y CPI`,
		`data-search-text="TOS TOS (3Y fixed)"`, `data-search-text="OTS OTS (3M fixed)"`,
		`data-sort-value="edo"`, ">Total<")

	bondBody := bonds.text()
	if got := len(thSortableRE.FindAllString(bondBody, -1)); got != 9 {
		t.Fatalf("bonds sortable header buttons = %d, want 9", got)
	}
	if got := len(thSortableTagRE.FindAllString(bondBody, -1)); got != 9 {
		t.Fatalf("bonds sortable th elements = %d, want 9", got)
	}
	for _, th := range thSortableTagRE.FindAllString(bondBody, -1) {
		if !strings.Contains(th, `aria-sort="none"`) {
			t.Errorf("bonds sortable header missing aria-sort=none: %s", th)
		}
	}
	bondRows := searchRowRE.FindAllStringSubmatch(tableSection(t, bondBody, sectionRE, "bonds tbody"), -1)
	if len(bondRows) != 3 {
		t.Fatalf("bonds searchable rows = %d, want 3", len(bondRows))
	}
	for _, row := range bondRows {
		values := sortValueRE.FindAllStringSubmatch(row[2], -1)
		if len(values) != 9 {
			t.Fatalf("bonds row %q has %d sort values, want 9", row[1], len(values))
		}
		for i := 1; i < len(values); i++ {
			assertRawNumber(t, values[i][1], "bonds row "+row[1])
		}
	}
	bondFoot := tableSection(t, bondBody, footRE, "bonds tfoot")
	if strings.Contains(bondFoot, "data-sort-value") || strings.Contains(bondFoot, "data-search-text") {
		t.Error("bonds tfoot must remain unannotated")
	}
}

func TestTableToolsLocaleAndStaticAsset(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	js := e.mustGet("/static/js/table-tools.js?v=e2e")
	assertContainsAll(t, js, "htmx:afterSwap", "aria-sort", "data-sortable",
		"data-table-search", "dataset.sortValue", "dataset.searchText")
	if ct := js.header.Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("table-tools.js content-type = %q, want javascript", ct)
	}

	form := url.Values{
		"ui_language":          {"pl"},
		"market_data_provider": {"yfinance"},
		"reporting_currency":   {"PLN"},
	}
	e.mustPostForm("/settings/market-data", form)
	for _, path := range []string{"/investments?as_of=" + asOf, "/bonds?as_of=" + asOf} {
		page := e.mustGet(path)
		assertContainsAll(t, page, "Szukaj w tabeli", "Filtruj wiersze tabeli",
			"Brak pasujących wierszy.", "Sortuj według")
		assertContainsNone(t, page, "Search this table", "Filter table rows")
	}
}
