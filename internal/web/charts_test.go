package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func readChartAsset(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(data)
}

func TestChartsLeftPriceScaleAndSharedHoverOverlay(t *testing.T) {
	chartsJS := readChartAsset(t, filepath.Join("static", "js", "charts.js"))
	for _, want := range []string{
		"leftPriceScale:",
		"visible: true,",
		"rightPriceScale:",
		"visible: false,",
		"labelVisible: false,",
		"lastValueVisible: false,",
		"priceLineVisible: false,",
		"bindHoverOverlay",
		"hideHoverOverlay",
		"data-chart-hover",
		"chart-hover-panel",
		"privacy-mask",
	} {
		if !strings.Contains(chartsJS, want) {
			t.Errorf("charts.js missing %q", want)
		}
	}

	appCSS := readChartAsset(t, filepath.Join("static", "css", "app.css"))
	for _, want := range []string{
		".chart-frame {",
		"position: relative;",
		".chart-hover-panel {",
		"position: absolute;",
		"pointer-events: none;",
		".chart-hover-panel[hidden]",
	} {
		if !strings.Contains(appCSS, want) {
			t.Errorf("app.css missing %q", want)
		}
	}

	chartFiles := []string{
		"dashboard.js",
		"investments-chart.js",
		"position-chart.js",
		"bonds-overview.js",
		"bond-detail.js",
	}
	totalSeries := 0
	totalLeft := 0
	for _, name := range chartFiles {
		content := readChartAsset(t, filepath.Join("static", "js", name))
		totalSeries += strings.Count(content, ".addSeries(")
		totalLeft += strings.Count(content, `priceScaleId: "left"`)
		if strings.Contains(content, `priceScaleId: "right"`) {
			t.Errorf("%s binds a series to the right price scale", name)
		}
		if lines := strings.Count(content, "\n"); lines > 500 {
			t.Errorf("%s has %d lines, want <= 500", name, lines)
		}
	}
	if totalSeries == 0 || totalSeries != totalLeft {
		t.Errorf("addSeries calls = %d, left price scale bindings = %d", totalSeries, totalLeft)
	}
}

func TestDashboardChartI18nConfigRendersValidJSON(t *testing.T) {
	ids := dashSeedServer(t)
	code, body := dashGet(t, ids.handler, "/?currency=PLN&as_of=2026-06-15", false)
	if code != http.StatusOK {
		t.Fatalf("GET / code=%d", code)
	}
	re := regexp.MustCompile(`(?s)<script id="dashboard-i18n" type="application/json">\s*(\{.*?\})\s*</script>`)
	match := re.FindStringSubmatch(body)
	if len(match) != 2 {
		t.Fatalf("dashboard i18n JSON script missing")
	}
	var cfg map[string]string
	if err := json.Unmarshal([]byte(match[1]), &cfg); err != nil {
		t.Fatalf("dashboard i18n JSON invalid: %v\n%s", err, match[1])
	}
	for _, key := range []string{"empty", "error", "netWorth", "costBasis", "realCostBasis"} {
		if strings.TrimSpace(cfg[key]) == "" {
			t.Errorf("dashboard i18n missing %q", key)
		}
	}
}

func TestChartTemplatesIncludeHoverPanel(t *testing.T) {
	cases := []struct {
		path  string
		count int
	}{
		{filepath.Join("templates", "partials", "dashboard_content.html"), 1},
		{filepath.Join("templates", "investments", "partials", "workspace.html"), 1},
		{filepath.Join("templates", "investments", "position_detail.html"), 1},
		{filepath.Join("templates", "bonds", "partials", "overview_content.html"), 2},
		{filepath.Join("templates", "bonds", "partials", "detail_content.html"), 1},
	}
	for _, tc := range cases {
		content := readChartAsset(t, tc.path)
		if got := strings.Count(content, "data-chart-hover"); got != tc.count {
			t.Errorf("%s data-chart-hover count = %d, want %d", tc.path, got, tc.count)
		}
		if got := strings.Count(content, "chart-frame"); got != tc.count {
			t.Errorf("%s chart-frame count = %d, want %d", tc.path, got, tc.count)
		}
	}
	for _, rel := range []string{
		filepath.Join("templates", "index.html"),
		filepath.Join("templates", "investments", "index.html"),
		filepath.Join("templates", "investments", "position_detail.html"),
		filepath.Join("templates", "bonds", "index.html"),
		filepath.Join("templates", "bonds", "detail.html"),
	} {
		content := readChartAsset(t, rel)
		if lines := strings.Count(content, "\n"); lines > 500 {
			t.Errorf("%s has %d lines, want <= 500", rel, lines)
		}
	}
}
