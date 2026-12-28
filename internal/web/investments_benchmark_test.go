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
}

func TestInvestmentsPageRendersBenchmarkSelector(t *testing.T) {
	ids, mgr := invSeedServer(t)

	code, body := invGet(t, ids.handler, "/investments?currency=PLN&as_of=2025-12-31", false)
	if code != http.StatusOK {
		t.Fatalf("investments status=%d", code)
	}
	for _, want := range []string{
		`id="benchmark-controls" class="chart-benchmark-controls" hidden`,
		`id="investments-benchmark-select"`,
		`data-benchmarks-url="/investments/benchmarks.json"`,
		`value="wig20"`,
		`WIG20 (Warsaw)`,
		`S&amp;P 500 (US)`,
		`value="cpi"`,
		`Polish CPI`,
		"/static/js/investments-chart.js",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("investments body missing %q", want)
		}
	}
	chartJS, err := os.ReadFile(filepath.Join("static", "js", "investments-chart.js"))
	if err != nil {
		t.Fatalf("read investments-chart.js: %v", err)
	}
	for _, want := range []string{
		`controls.hidden = !isTwr`,
		`selectEl.disabled = !isTwr`,
		`if (mode === "twr" && activeBenchmark`,
	} {
		if !strings.Contains(string(chartJS), want) {
			t.Errorf("investments-chart.js missing %q", want)
		}
	}
	if strings.Contains(string(chartJS), `activeMode = "twr"`) {
		t.Errorf("benchmark selection must not auto-switch chart mode to TWR")
	}
	selectStart := strings.Index(body, `id="investments-benchmark-select"`)
	if selectStart < 0 {
		t.Fatalf("missing benchmark select")
	}
	selectEnd := strings.Index(body[selectStart:], ">")
	selectTag := body[selectStart:]
	if selectEnd >= 0 {
		selectTag = body[selectStart : selectStart+selectEnd+1]
	}
	if !strings.Contains(selectTag, "disabled") {
		t.Errorf("benchmark select must be disabled by default: %s", selectTag)
	}
	if selectEnd >= 0 {
		selectBody := body[selectStart:]
		if closeIdx := strings.Index(selectBody, "</select>"); closeIdx >= 0 {
			selectBody = selectBody[:closeIdx]
			if strings.Contains(selectBody, `value="instrument:`) || strings.Contains(selectBody, `value="vwce"`) {
				t.Errorf("benchmark select must not offer held instruments: %s", selectBody)
			}
		}
	}

	rec := doRequest(ids.handler, http.MethodGet, "/investments/benchmarks.json", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("benchmarks.json status=%d body=%s", rec.Code, rec.Body.String())
	}
	benchmarks := decodeBenchmarksPayload(t, rec.Body.Bytes())
	if len(benchmarks) != 12 {
		t.Fatalf("benchmarks.json len=%d want 12: %+v", len(benchmarks), benchmarks)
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
	if got := plByKey["sp500"].Label; got != "S&P 500 (USA)" {
		t.Errorf("PL sp500 label=%q want S&P 500 (USA)", got)
	}
	if got := plByKey["cpi"].Label; got != "Polskie CPI" {
		t.Errorf("PL cpi label=%q want Polskie CPI", got)
	}
	codePL, bodyPL := invGet(t, ids.handler, "/investments?currency=PLN&as_of=2025-12-31", false)
	if codePL != http.StatusOK {
		t.Fatalf("investments PL status=%d", codePL)
	}
	for _, want := range []string{`value="wig20"`, `WIG20 (Warszawa)`, `S&amp;P 500 (USA)`, `Polskie CPI`} {
		if !strings.Contains(bodyPL, want) {
			t.Errorf("PL investments body missing %q", want)
		}
	}
}
