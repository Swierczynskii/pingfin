package e2e

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var (
	privacyInvestmentPctCell = regexp.MustCompile(`<td class="num">[+-]?\d+\.\d{2}%</td>`)
	privacyBondPctCell       = regexp.MustCompile(`<td class="num">[+-]?\d+,\d{2}%</td>`)
)

func assertPrivacyShell(t *testing.T, path, html, label string) {
	t.Helper()
	if got := strings.Count(html, `class="btn btn-sm privacy-toggle"`); got != 2 {
		t.Errorf("%s: privacy toggle buttons = %d, want 2", path, got)
	}
	if got := strings.Count(html, "<span>"+label+"</span>"); got != 2 {
		t.Errorf("%s: localized privacy labels = %d, want 2", path, got)
	}
	for _, want := range []string{
		"localStorage.getItem('pingfin_privacy')==='1'",
		`document.documentElement.dataset.privacy='on'`,
		`aria-label="` + label + `"`,
		`aria-pressed="false"`,
		"data-privacy-toggle",
		`class="mobile-header-actions"`,
		`class="sidebar-footer-actions"`,
		"privacy-icon-eye",
		"privacy-icon-eye-off",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("%s: page missing %q", path, want)
		}
	}
	scriptIdx := strings.Index(html, "localStorage.getItem('pingfin_privacy')==='1'")
	cssIdx := strings.Index(html, `href="/static/css/app.css`)
	if scriptIdx < 0 || cssIdx < 0 || scriptIdx > cssIdx {
		t.Errorf("%s: pre-paint privacy script must precede stylesheet (script=%d css=%d)", path, scriptIdx, cssIdx)
	}
}

func TestPrivacyModeToggleAndMaskMarkup(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	cases := []struct {
		path      string
		required  []string
		unmasked  []string
		pctRegexp *regexp.Regexp
	}{
		{
			path: "/?as_of=" + asOf,
			required: []string{
				`class="hero-value privacy-mask"`,
				`class="treemap-tile-value privacy-mask"`,
				`class="donut-center-value mono privacy-mask"`,
				`class="donut-legend-value mono privacy-mask"`,
				`class="num privacy-mask"`,
				`class="form-input mono privacy-mask"`,
				`<span class="privacy-mask">`,
			},
			unmasked:  []string{"Portfolio Allocation", "Inflation (CPI)"},
			pctRegexp: privacyInvestmentPctCell,
		},
		{
			path: "/investments?as_of=" + asOf,
			required: []string{
				`class="hero-value privacy-mask"`,
				`class="summary-value privacy-mask"`,
				`class="num privacy-mask"`,
				"PKN",
				"VWCE",
			},
			unmasked:  []string{"PKN", "VWCE", "Open Positions"},
			pctRegexp: privacyInvestmentPctCell,
		},
		{
			path: "/investments/positions/1?as_of=" + asOf,
			required: []string{
				`class="summary-value privacy-mask"`,
				`class="num privacy-mask"`,
				"PKN",
				"PKN Orlen",
			},
			unmasked: []string{"PKN", "PKN Orlen", "Open FIFO Lots"},
		},
		{
			path: "/bonds?as_of=" + asOf,
			required: []string{
				`class="hero-value privacy-mask"`,
				`class="summary-value privacy-mask"`,
				`class="num privacy-mask"`,
				"EDO",
				"TOS",
				"OTS",
			},
			unmasked:  []string{"EDO", "TOS", "OTS", "CPI"},
			pctRegexp: privacyBondPctCell,
		},
		{
			path: "/bonds/1?as_of=" + asOf,
			required: []string{
				`class="hero-value privacy-mask"`,
				`class="waterfall-label"`,
				`class="num privacy-mask"`,
				"EDO0134",
			},
			unmasked: []string{"EDO0134", "Early Redemption Net Value"},
		},
	}

	for _, tc := range cases {
		page := e.mustGet(tc.path)
		html := page.text()
		assertPrivacyShell(t, tc.path, html, "Privacy")
		for _, want := range tc.required {
			if !strings.Contains(html, want) {
				t.Errorf("%s: page missing %q", tc.path, want)
			}
		}
		for _, want := range tc.unmasked {
			if !strings.Contains(html, want) {
				t.Errorf("%s: page missing unmasked text %q", tc.path, want)
			}
		}
		if tc.pctRegexp != nil && !tc.pctRegexp.MatchString(html) {
			t.Errorf("%s: expected unmasked percentage cell matching %s", tc.path, tc.pctRegexp)
		}
		if tc.path == "/investments?as_of="+asOf && strings.Count(html, "privacy-mask") < 20 {
			t.Errorf("%s: too few privacy-mask occurrences", tc.path)
		}
		if tc.path == "/investments/positions/1?as_of="+asOf && strings.Count(html, "privacy-mask") < 10 {
			t.Errorf("%s: too few privacy-mask occurrences", tc.path)
		}
		if tc.path == "/bonds/1?as_of="+asOf && strings.Count(html, "privacy-mask") < 10 {
			t.Errorf("%s: too few privacy-mask occurrences", tc.path)
		}
	}
}

func TestPrivacyHTMXPartialsKeepMaskMarkup(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	cases := []struct {
		path     string
		required []string
	}{
		{
			path: "/?as_of=" + asOf,
			required: []string{
				`class="hero-value privacy-mask"`,
				`class="treemap-tile-value privacy-mask"`,
				`class="num privacy-mask"`,
			},
		},
		{
			path: "/investments?as_of=" + asOf,
			required: []string{
				`class="hero-value privacy-mask"`,
				`class="summary-value privacy-mask"`,
				`class="num privacy-mask"`,
				"PKN",
			},
		},
	}

	for _, tc := range cases {
		resp := e.mustStatus(e.do(http.MethodGet, tc.path, map[string]string{"HX-Request": "true"}, nil), http.StatusOK)
		html := resp.text()
		if strings.Contains(html, "<html") {
			t.Errorf("%s: HTMX partial unexpectedly contains full html shell", tc.path)
		}
		if strings.Contains(html, "data-privacy-toggle") {
			t.Errorf("%s: HTMX partial unexpectedly contains shell toggle", tc.path)
		}
		for _, want := range tc.required {
			if !strings.Contains(html, want) {
				t.Errorf("%s: HTMX partial missing %q", tc.path, want)
			}
		}
	}
}

func TestPrivacyStylesheetDefinesMaskRule(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	resp := e.mustGet("/static/css/app.css?v=e2e")
	css := resp.text()
	for _, want := range []string{
		`html[data-privacy="on"] .privacy-mask`,
		"filter: blur(6px)",
		"user-select: none",
		".privacy-toggle",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css missing %q", want)
		}
	}
}

func TestPrivacyToggleLocalizedPolish(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	form := url.Values{
		"ui_language":          {"pl"},
		"market_data_provider": {"yfinance"},
		"reporting_currency":   {"PLN"},
		"stooq_base_url":       {"https://stooq.com/q/d/l/?s={symbol}&i=d"},
	}
	e.mustPostForm("/settings/market-data", form)

	for _, path := range []string{
		"/?as_of=" + asOf,
		"/investments?as_of=" + asOf,
		"/investments/positions/1?as_of=" + asOf,
		"/bonds?as_of=" + asOf,
	} {
		page := e.mustGet(path)
		html := page.text()
		assertPrivacyShell(t, path, html, "Prywatność")
		if strings.Contains(html, `aria-label="Privacy"`) {
			t.Errorf("%s: Polish page still contains English privacy label", path)
		}
		if !strings.Contains(html, "privacy-mask") {
			t.Errorf("%s: Polish page missing privacy-mask markup", path)
		}
	}
}
