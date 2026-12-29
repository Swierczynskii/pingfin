package web

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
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
		"flex-direction: column;",
		".chart-hover-panel {",
		"order: -1;",
		".chart-hover-panel[hidden]",
		"visibility: hidden;",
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

func TestPositionChartRangeControlsJS(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	script := `
const assert = require("assert");
const fs = require("fs");
const vm = require("vm");

const chartsCode = fs.readFileSync("static/js/charts.js", "utf8");
const posCode = fs.readFileSync("static/js/position-chart.js", "utf8");

function makeButton(key) {
  const attrs = { "aria-pressed": key === "ALL" ? "true" : "false" };
  const classes = new Set(key === "ALL" ? ["chart-mode-btn", "is-active"] : ["chart-mode-btn"]);
  return {
    dataset: { priceRange: key, range: key },
    disabled: false,
    onclick: null,
    setAttribute(k, v) { attrs[k] = String(v); },
    getAttribute(k) { return Object.prototype.hasOwnProperty.call(attrs, k) ? attrs[k] : null; },
    classList: {
      toggle(c, on) { if (on) classes.add(c); else classes.delete(c); },
      contains(c) { return classes.has(c); },
    },
  };
}

function makeSandbox(fetchImpl) {
  const buttons = ["1M", "3M", "YTD", "1Y", "3Y", "5Y", "ALL"].map(makeButton);
  const hoverPanel = { hidden: true, textContent: "", setAttribute() {}, appendChild() {} };
  const container = {
    id: "position-price-chart",
    dataset: { chartUrl: "/investments/positions/1/chart.json" },
    clientWidth: 800,
    clientHeight: 340,
    textContent: "",
    children: [],
    parentElement: { querySelector: () => hoverPanel, appendChild() {} },
    appendChild(el) { this.children.push(el); },
  };
  const avgLegend = { id: "position-avg-cost-legend", hidden: false };
  const i18nEl = {
    textContent: JSON.stringify({
      empty: "No price history",
      error: "Unable to load",
      priceLabel: "Price (__CCY__)",
      avgCost: "Avg Cost",
      vsAvg: "vs avg cost",
      buy: "BUY",
      sell: "SELL",
    }),
  };
  const listeners = {};
  const renders = [];
  const LightweightCharts = {
    AreaSeries: "AreaSeries",
    LineStyle: { Dashed: 2 },
    createChart() {
      const rec = { data: null, priceLines: [], markers: [], removed: false };
      renders.push(rec);
      return {
        addSeries() {
          return {
            setData(d) { rec.data = d; },
            createPriceLine(pl) { rec.priceLines.push(pl); },
          };
        },
        subscribeCrosshairMove() {},
        timeScale() { return { fitContent() {} }; },
        applyOptions() {},
        remove() { rec.removed = true; },
      };
    },
    createSeriesMarkers(_series, markers) {
      renders[renders.length - 1].markers = markers;
    },
  };
  const sandbox = {
    console,
    Map,
    Set,
    Array,
    Date,
    Math,
    Number,
    Object,
    String,
    Boolean,
    JSON,
    Promise,
    Error,
    LightweightCharts,
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    fetch: fetchImpl,
    document: {
      documentElement: {},
      getElementById(id) {
        if (id === "position-price-chart") return container;
        if (id === "position-avg-cost-legend") return avgLegend;
        if (id === "position-chart-i18n") return i18nEl;
        return null;
      },
      querySelectorAll(sel) {
        if (sel === "[data-price-range]") return buttons;
        return [];
      },
      createElement(tag) {
        return { tag, className: "", textContent: "", setAttribute() {}, appendChild() {} };
      },
      addEventListener(ev, fn) { listeners[ev] = fn; },
    },
    window: {
      addEventListener() {},
      removeEventListener() {},
    },
  };
  sandbox.window.window = sandbox.window;
  vm.createContext(sandbox);
  vm.runInContext(chartsCode, sandbox);
  sandbox.PingFinCharts = sandbox.window.PingFinCharts;
  vm.runInContext(posCode, sandbox);
  return { sandbox, buttons, container, avgLegend, renders, triggerLoad: () => listeners.DOMContentLoaded() };
}

(async () => {
  const env = makeSandbox(async () => ({ ok: true, json: async () => ({}) }));
  const C = env.sandbox.PingFinCharts;

  const ytdJan2 = [{ time: "2026-01-02", value: 10 }, { time: "2026-06-15", value: 12 }];
  assert.strictEqual(C.isRangeAvailable(ytdJan2, "YTD"), true);
  assert.strictEqual(C.isRangeAvailable(ytdJan2, "3M"), true);
  assert.strictEqual(C.isRangeAvailable(ytdJan2, "1Y"), false);

  const ytdJan4 = [{ time: "2027-01-04", value: 10 }, { time: "2027-06-15", value: 12 }];
  assert.strictEqual(C.isRangeAvailable(ytdJan4, "YTD"), true);

  const ytdMarch = [{ time: "2026-03-15", value: 10 }, { time: "2026-06-15", value: 12 }];
  assert.strictEqual(C.isRangeAvailable(ytdMarch, "YTD"), false);
  assert.strictEqual(C.isRangeAvailable(ytdMarch, "3M"), true);

  const short45 = [{ time: "2026-05-01", value: 10 }, { time: "2026-06-15", value: 12 }];
  assert.strictEqual(C.isRangeAvailable(short45, "1M"), true);
  assert.strictEqual(C.isRangeAvailable(short45, "3M"), false);
  assert.strictEqual(C.isRangeAvailable(short45, "YTD"), false);
  assert.strictEqual(C.isRangeAvailable(short45, "5Y"), false);
  assert.strictEqual(C.isRangeAvailable(short45, "ALL"), true);

  const fourYear = [{ time: "2022-06-15", value: 10 }, { time: "2026-06-15", value: 20 }];
  assert.strictEqual(C.isRangeAvailable(fourYear, "3Y"), true);
  assert.strictEqual(C.isRangeAvailable(fourYear, "5Y"), false);

  const fullPayload = {
    currency: "USD",
    avg_cost: 150,
    prices: [
      { time: "2020-06-01", value: 100 },
      { time: "2021-06-15", value: 120 },
      { time: "2023-06-15", value: 140 },
      { time: "2025-06-15", value: 160 },
      { time: "2026-01-02", value: 170 },
      { time: "2026-03-17", value: 175 },
      { time: "2026-05-16", value: 180 },
      { time: "2026-06-15", value: 190 },
    ],
    markers: [
      { time: "2020-06-01", type: "BUY", quantity: "5" },
      { time: "2026-01-02", type: "BUY", quantity: "2" },
      { time: "2026-05-16", type: "SELL", quantity: "1" },
    ],
  };

  const fullEnv = makeSandbox(async () => ({ ok: true, json: async () => fullPayload }));
  fullEnv.triggerLoad();
  await new Promise((r) => setImmediate(r));

  assert.strictEqual(fullEnv.renders.length, 1);
  assert.strictEqual(fullEnv.renders[0].data.length, 8);
  assert.strictEqual(fullEnv.renders[0].markers.length, 3);
  assert.strictEqual(fullEnv.renders[0].priceLines.length, 1);
  assert.strictEqual(fullEnv.renders[0].priceLines[0].price, 150);
  fullEnv.buttons.forEach((b) => assert.strictEqual(b.disabled, false));

  const btnByKey = Object.fromEntries(fullEnv.buttons.map((b) => [b.dataset.range, b]));
  btnByKey.YTD.onclick();
  assert.strictEqual(btnByKey.YTD.classList.contains("is-active"), true);
  assert.strictEqual(btnByKey.YTD.getAttribute("aria-pressed"), "true");
  assert.strictEqual(btnByKey.ALL.getAttribute("aria-pressed"), "false");
  assert.strictEqual(fullEnv.renders[fullEnv.renders.length - 1].data[0].time, "2026-01-02");
  assert.strictEqual(fullEnv.renders[fullEnv.renders.length - 1].data.length, 4);
  assert.strictEqual(fullEnv.renders[fullEnv.renders.length - 1].markers.length, 2);
  assert.strictEqual(fullEnv.renders[fullEnv.renders.length - 1].priceLines[0].price, 150);

  btnByKey["5Y"].onclick();
  assert.strictEqual(fullEnv.renders[fullEnv.renders.length - 1].data[0].time, "2021-06-15");
  assert.strictEqual(fullEnv.renders[fullEnv.renders.length - 1].data.length, 7);

  btnByKey["1M"].onclick();
  assert.strictEqual(fullEnv.renders[fullEnv.renders.length - 1].data[0].time, "2026-05-16");
  assert.strictEqual(fullEnv.renders[fullEnv.renders.length - 1].data.length, 2);
  assert.strictEqual(fullEnv.renders[fullEnv.renders.length - 1].markers.length, 1);
  assert.strictEqual(fullEnv.renders[fullEnv.renders.length - 1].markers[0].time, "2026-05-16");

  const shortPayload = {
    currency: "PLN",
    avg_cost: 50,
    prices: [
      { time: "2026-05-01", value: 48 },
      { time: "2026-05-20", value: 52 },
      { time: "2026-06-15", value: 55 },
    ],
    markers: [{ time: "2026-05-01", type: "BUY", quantity: "10" }],
  };
  const shortEnv = makeSandbox(async () => ({ ok: true, json: async () => shortPayload }));
  shortEnv.triggerLoad();
  await new Promise((r) => setImmediate(r));
  const shortBtn = Object.fromEntries(shortEnv.buttons.map((b) => [b.dataset.range, b]));
  assert.strictEqual(shortBtn["1M"].disabled, false);
  assert.strictEqual(shortBtn["ALL"].disabled, false);
  assert.strictEqual(shortBtn["ALL"].classList.contains("is-active"), true);
  ["3M", "YTD", "1Y", "3Y", "5Y"].forEach((k) => {
    assert.strictEqual(shortBtn[k].disabled, true);
    assert.strictEqual(shortBtn[k].getAttribute("aria-disabled"), "true");
  });
  const countBeforeDisabledClick = shortEnv.renders.length;
  shortBtn["5Y"].onclick();
  assert.strictEqual(shortEnv.renders.length, countBeforeDisabledClick);

  const errEnv = makeSandbox(async () => ({ ok: false, status: 500 }));
  errEnv.triggerLoad();
  await new Promise((r) => setImmediate(r));
  errEnv.buttons.forEach((b) => {
    assert.strictEqual(b.disabled, true);
    assert.strictEqual(b.getAttribute("aria-disabled"), "true");
  });
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	cmd := exec.Command("node", "-e", script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node position-chart range test failed: %v\n%s", err, string(out))
	}
}
