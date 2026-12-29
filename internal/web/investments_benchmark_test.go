package web

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
)

type invPerfBenchmarkPayload struct {
	Currency  string `json:"currency"`
	AsOf      string `json:"as_of"`
	Benchmark string `json:"benchmark"`
	Series    []struct {
		Time      string  `json:"time"`
		Value     float64 `json:"value"`
		CostBasis float64 `json:"cost_basis"`
		TwrPct    float64 `json:"twr_pct"`
	} `json:"series"`
	BenchmarkSeries []struct {
		Time  string  `json:"time"`
		Value float64 `json:"value"`
	} `json:"benchmark_series"`
	Benchmarks []struct {
		Key    string `json:"key"`
		Label  string `json:"label"`
		Ticker string `json:"ticker"`
		Points []struct {
			Time  string  `json:"time"`
			Value float64 `json:"value"`
		} `json:"points"`
	} `json:"benchmarks"`
}

func decodeBenchmarksPayload(t *testing.T, body []byte) []invBenchmarkOptionJSON {
	t.Helper()
	var payload invBenchmarksPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode benchmarks.json: %v", err)
	}
	return payload.Benchmarks
}

func TestInvestmentsPerformanceBenchmarkJSON(t *testing.T) {
	ids, mgr := invSeedServer(t)

	ctx := context.Background()
	if err := mgr.Queries().UpsertCpiMonthly(ctx, sqlcdb.UpsertCpiMonthlyParams{
		YearMonth: "2025-01",
		YoyBps:    450,
		Notes:     "GUS",
	}); err != nil {
		t.Fatalf("UpsertCpiMonthly: %v", err)
	}

	rec := doRequest(ids.handler, http.MethodGet, "/investments/performance.json?currency=PLN&as_of=2025-12-31", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("none status=%d body=%s", rec.Code, rec.Body.String())
	}
	var nonePayload invPerfBenchmarkPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &nonePayload); err != nil {
		t.Fatalf("decode none: %v", err)
	}
	if nonePayload.Benchmark != "" || len(nonePayload.BenchmarkSeries) != 0 {
		t.Fatalf("none payload benchmark=%q len=%d want empty", nonePayload.Benchmark, len(nonePayload.BenchmarkSeries))
	}

	rec = doRequest(ids.handler, http.MethodGet, "/investments/performance.json?currency=PLN&as_of=2025-12-31&benchmark=cpi", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("cpi status=%d body=%s", rec.Code, rec.Body.String())
	}
	var cpiPayload invPerfBenchmarkPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &cpiPayload); err != nil {
		t.Fatalf("decode cpi: %v", err)
	}
	if cpiPayload.Benchmark != "cpi" || len(cpiPayload.BenchmarkSeries) == 0 || len(cpiPayload.Series) == 0 {
		t.Fatalf("cpi payload=%+v", cpiPayload)
	}
	if cpiPayload.BenchmarkSeries[0].Value != 0 {
		t.Fatalf("cpi start value=%v want 0", cpiPayload.BenchmarkSeries[0].Value)
	}
	if cpiPayload.BenchmarkSeries[0].Time != cpiPayload.Series[0].Time {
		t.Fatalf("cpi start time=%s want portfolio start %s", cpiPayload.BenchmarkSeries[0].Time, cpiPayload.Series[0].Time)
	}
	if last := cpiPayload.BenchmarkSeries[len(cpiPayload.BenchmarkSeries)-1].Value; last <= 0 {
		t.Fatalf("cpi end value=%v want > 0", last)
	}

	for _, query := range []string{"wig20", "WIG20", "wig"} {
		url := "/investments/performance.json?currency=PLN&as_of=2025-12-31&benchmark=" + query
		rec = doRequest(ids.handler, http.MethodGet, url, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("query=%q status=%d body=%s", query, rec.Code, rec.Body.String())
		}
		var instPayload invPerfBenchmarkPayload
		if err := json.Unmarshal(rec.Body.Bytes(), &instPayload); err != nil {
			t.Fatalf("query=%q decode: %v", query, err)
		}
		if instPayload.Benchmark != "wig20" || len(instPayload.BenchmarkSeries) != len(instPayload.Series) {
			t.Fatalf("query=%q benchmark=%q benchLen=%d seriesLen=%d", query, instPayload.Benchmark, len(instPayload.BenchmarkSeries), len(instPayload.Series))
		}
		start := instPayload.Series[0].Time
		if instPayload.BenchmarkSeries[0].Time != start || instPayload.BenchmarkSeries[0].Value != 0 {
			t.Fatalf("query=%q benchmark start=%+v want time=%s value=0", query, instPayload.BenchmarkSeries[0], start)
		}
		for _, pt := range instPayload.BenchmarkSeries {
			if pt.Time < start {
				t.Fatalf("query=%q benchmark point %s earlier than portfolio start %s", query, pt.Time, start)
			}
		}
		last := instPayload.BenchmarkSeries[len(instPayload.BenchmarkSeries)-1].Value
		if math.Abs(last-20) > 0.01 {
			t.Fatalf("query=%q end value=%v want 20", query, last)
		}
	}

	rec = doRequest(ids.handler, http.MethodGet, "/investments/performance.json?currency=PLN&as_of=2025-12-31&benchmark=sp500", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("missing status=%d body=%s", rec.Code, rec.Body.String())
	}
	var missingPayload invPerfBenchmarkPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &missingPayload); err != nil {
		t.Fatalf("decode missing: %v", err)
	}
	if missingPayload.Benchmark != "sp500" || len(missingPayload.BenchmarkSeries) != 0 {
		t.Fatalf("missing payload benchmark=%q len=%d want key sp500 empty", missingPayload.Benchmark, len(missingPayload.BenchmarkSeries))
	}

	rec = doRequest(ids.handler, http.MethodGet, "/investments/performance.json?currency=PLN&as_of=2025-12-31&benchmark=DOES_NOT_EXIST", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("unknown status=%d body=%s", rec.Code, rec.Body.String())
	}
	var unknownPayload invPerfBenchmarkPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &unknownPayload); err != nil {
		t.Fatalf("decode unknown: %v", err)
	}
	if unknownPayload.Benchmark != "" || len(unknownPayload.BenchmarkSeries) != 0 {
		t.Fatalf("unknown payload benchmark=%q len=%d want empty", unknownPayload.Benchmark, len(unknownPayload.BenchmarkSeries))
	}

	rec = doRequest(ids.handler, http.MethodGet, "/investments/performance.json?currency=PLN&as_of=2025-12-31&benchmark=wig20&benchmark=sp500&benchmark=cpi&benchmark=wig20", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("multi status=%d body=%s", rec.Code, rec.Body.String())
	}
	var multiPayload invPerfBenchmarkPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &multiPayload); err != nil {
		t.Fatalf("decode multi: %v", err)
	}
	if multiPayload.Benchmark != "wig20" || len(multiPayload.Benchmarks) != 3 {
		t.Fatalf("multi payload benchmark=%q count=%d: %+v", multiPayload.Benchmark, len(multiPayload.Benchmarks), multiPayload.Benchmarks)
	}
	if multiPayload.Benchmarks[0].Key != "wig20" || len(multiPayload.Benchmarks[0].Points) != len(multiPayload.Series) {
		t.Fatalf("multi[0]=%+v", multiPayload.Benchmarks[0])
	}
	if multiPayload.Benchmarks[1].Key != "sp500" || len(multiPayload.Benchmarks[1].Points) != 0 {
		t.Fatalf("multi[1] missing-data benchmark=%+v want key sp500 empty points", multiPayload.Benchmarks[1])
	}
	if multiPayload.Benchmarks[2].Key != "cpi" || len(multiPayload.Benchmarks[2].Points) != len(multiPayload.Series) {
		t.Fatalf("multi[2]=%+v", multiPayload.Benchmarks[2])
	}

	rec = doRequest(ids.handler, http.MethodGet, "/investments/performance.json?currency=PLN&as_of=2025-12-31&benchmark=wig20,cpi", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("csv multi status=%d body=%s", rec.Code, rec.Body.String())
	}
	var csvMulti invPerfBenchmarkPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &csvMulti); err != nil {
		t.Fatalf("decode csv multi: %v", err)
	}
	if len(csvMulti.Benchmarks) != 2 || csvMulti.Benchmarks[0].Key != "wig20" || csvMulti.Benchmarks[1].Key != "cpi" {
		t.Fatalf("csv multi benchmarks=%+v", csvMulti.Benchmarks)
	}
}

func TestInvestmentsPageRendersBenchmarkSelector(t *testing.T) {
	ids, mgr := invSeedServer(t)

	code, body := invGet(t, ids.handler, "/investments?currency=PLN&as_of=2025-12-31", false)
	if code != http.StatusOK {
		t.Fatalf("investments status=%d", code)
	}
	for _, want := range []string{
		`id="benchmark-controls"`,
		`class="chart-benchmark-controls"`,
		`data-benchmarks-url="/investments/benchmarks.json"`,
		`aria-label="Compare against benchmarks (switches to TWR)"`,
		`Compare (TWR)`,
		`id="investments-benchmark-chips"`,
		`data-benchmark-key="wig20"`,
		`WIG20 (Warsaw)`,
		`S&amp;P 500 (US)`,
		`NASDAQ-100 (US)`,
		`DAX (Germany)`,
		`data-benchmark-key="cpi"`,
		`Polish CPI`,
		`legend-swatch--primary`,
		"/static/js/investments-chart.js",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("investments body missing %q", want)
		}
	}
	if strings.Contains(body, `data-benchmark-key="nikkei225"`) {
		t.Errorf("default investments page should not render non-default nikkei225 chip")
	}
	controlsStart := strings.Index(body, `id="benchmark-controls"`)
	if controlsStart < 0 {
		t.Fatalf("missing benchmark controls container")
	}
	controlsTagEnd := strings.Index(body[controlsStart:], ">")
	if controlsTagEnd < 0 {
		t.Fatalf("unterminated benchmark controls tag")
	}
	controlsOpenTag := body[controlsStart : controlsStart+controlsTagEnd+1]
	if strings.Contains(controlsOpenTag, "hidden") {
		t.Errorf("benchmark-controls must not be hidden by default: %s", controlsOpenTag)
	}
	chartJS, err := os.ReadFile(filepath.Join("static", "js", "investments-chart.js"))
	if err != nil {
		t.Fatalf("read investments-chart.js: %v", err)
	}
	for _, want := range []string{
		`if (activeBenchmarks.length > 0)`,
		`activeMode = "twr"`,
		`is-mode-flash`,
		`hexToRgba`,
	} {
		if !strings.Contains(string(chartJS), want) {
			t.Errorf("investments-chart.js missing %q", want)
		}
	}
	for _, forbidden := range []string{
		`controls.hidden = !isTwr`,
		`chip.disabled = !isTwr`,
	} {
		if strings.Contains(string(chartJS), forbidden) {
			t.Errorf("investments-chart.js must not contain %q", forbidden)
		}
	}
	chipsStart := strings.Index(body, `id="investments-benchmark-chips"`)
	if chipsStart < 0 {
		t.Fatalf("missing benchmark chips container")
	}
	chipsBody := body[chipsStart:]
	if closeIdx := strings.Index(chipsBody, "</div>"); closeIdx >= 0 {
		chipsBody = chipsBody[:closeIdx]
		if strings.Contains(chipsBody, "disabled") {
			t.Errorf("benchmark chips must not be disabled by default: %s", chipsBody)
		}
		if strings.Contains(chipsBody, `data-benchmark-key="instrument:`) || strings.Contains(chipsBody, `data-benchmark-key="vwce"`) {
			t.Errorf("benchmark chips must not offer held instruments: %s", chipsBody)
		}
	}

	rec := doRequest(ids.handler, http.MethodGet, "/investments/benchmarks.json", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("benchmarks.json status=%d body=%s", rec.Code, rec.Body.String())
	}
	benchmarks := decodeBenchmarksPayload(t, rec.Body.Bytes())
	if len(benchmarks) != 5 {
		t.Fatalf("default benchmarks.json len=%d want 5: %+v", len(benchmarks), benchmarks)
	}
	byKey := map[string]invBenchmarkOptionJSON{}
	sp500Found := false
	for _, b := range benchmarks {
		byKey[b.Key] = b
		if strings.HasPrefix(b.Key, "instrument:") || strings.EqualFold(b.Key, "VWCE") {
			t.Errorf("benchmarks.json leaks held instrument option: %+v", b)
		}
		if b.Key == "sp500" && b.Label == "S&P 500 (US)" && b.Ticker == "SPX" {
			sp500Found = true
		}
	}
	if wig, ok := byKey["wig20"]; !ok || wig.Label != "WIG20 (Warsaw)" || wig.Ticker != "WIG20" {
		t.Errorf("benchmarks.json wig20=%+v", wig)
	}
	if cpi, ok := byKey["cpi"]; !ok || cpi.Label != "Polish CPI" {
		t.Errorf("benchmarks.json cpi=%+v", cpi)
	}
	if !sp500Found {
		t.Errorf("benchmarks.json missing sp500 label/ticker: %+v", byKey["sp500"])
	}

	if _, err := db.SaveMarketDataSettings(context.Background(), mgr.Queries(), db.MarketDataSettingsUpdate{
		MarketDataProvider: db.ProviderYfinance,
		ReportingCurrency:  db.CurrencyPLN,
		EnabledBenchmarks:  []string{"wig20", "nikkei225"},
	}); err != nil {
		t.Fatalf("SaveMarketDataSettings custom benchmarks: %v", err)
	}
	recCustom := doRequest(ids.handler, http.MethodGet, "/investments/benchmarks.json", nil, nil)
	if recCustom.Code != http.StatusOK {
		t.Fatalf("custom benchmarks.json status=%d", recCustom.Code)
	}
	customBenchmarks := decodeBenchmarksPayload(t, recCustom.Body.Bytes())
	if len(customBenchmarks) != 3 || customBenchmarks[0].Key != "wig20" || customBenchmarks[1].Key != "nikkei225" || customBenchmarks[2].Key != "cpi" {
		t.Fatalf("custom benchmarks.json = %+v want [wig20 nikkei225 cpi]", customBenchmarks)
	}

	if _, err := db.SaveUILanguage(context.Background(), mgr, db.UILanguagePL); err != nil {
		t.Fatalf("SaveUILanguage PL: %v", err)
	}
	recPL := doRequest(ids.handler, http.MethodGet, "/investments/benchmarks.json", nil, nil)
	if recPL.Code != http.StatusOK {
		t.Fatalf("benchmarks.json PL status=%d body=%s", recPL.Code, recPL.Body.String())
	}
	plBenchmarks := decodeBenchmarksPayload(t, recPL.Body.Bytes())
	plByKey := map[string]invBenchmarkOptionJSON{}
	for _, b := range plBenchmarks {
		plByKey[b.Key] = b
	}
	if got := plByKey["wig20"].Label; got != "WIG20 (Warszawa)" {
		t.Errorf("PL wig20 label=%q want WIG20 (Warszawa)", got)
	}
	if got := plByKey["nikkei225"].Label; got != "Nikkei 225 (Japonia)" {
		t.Errorf("PL nikkei225 label=%q want Nikkei 225 (Japonia)", got)
	}
	if got := plByKey["cpi"].Label; got != "Polskie CPI" {
		t.Errorf("PL cpi label=%q want Polskie CPI", got)
	}
	codePL, bodyPL := invGet(t, ids.handler, "/investments?currency=PLN&as_of=2025-12-31", false)
	if codePL != http.StatusOK {
		t.Fatalf("investments PL status=%d", codePL)
	}
	for _, want := range []string{
		`Porównaj (TWR)`,
		`aria-label="Porównaj z benchmarkami (przełącza na TWR)"`,
		`data-benchmark-key="wig20"`,
		`WIG20 (Warszawa)`,
		`Nikkei 225 (Japonia)`,
		`Polskie CPI`,
	} {
		if !strings.Contains(bodyPL, want) {
			t.Errorf("PL investments body missing %q", want)
		}
	}
}
