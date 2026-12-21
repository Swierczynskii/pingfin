package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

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
	if cpiPayload.Benchmark != "cpi" || len(cpiPayload.BenchmarkSeries) == 0 {
		t.Fatalf("cpi payload=%+v", cpiPayload)
	}
	if cpiPayload.BenchmarkSeries[0].Value != 0 {
		t.Fatalf("cpi start value=%v want 0", cpiPayload.BenchmarkSeries[0].Value)
	}
	if last := cpiPayload.BenchmarkSeries[len(cpiPayload.BenchmarkSeries)-1].Value; last <= 0 {
		t.Fatalf("cpi end value=%v want > 0", last)
	}

	for _, query := range []string{fmt.Sprintf("instrument:%d", ids.vwceID), "VWCE"} {
		url := "/investments/performance.json?currency=PLN&as_of=2025-12-31&benchmark=" + query
		rec = doRequest(ids.handler, http.MethodGet, url, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("query=%q status=%d body=%s", query, rec.Code, rec.Body.String())
		}
		var instPayload invPerfBenchmarkPayload
		if err := json.Unmarshal(rec.Body.Bytes(), &instPayload); err != nil {
			t.Fatalf("query=%q decode: %v", query, err)
		}
		wantKey := fmt.Sprintf("instrument:%d", ids.vwceID)
		if instPayload.Benchmark != wantKey || len(instPayload.BenchmarkSeries) == 0 {
			t.Fatalf("query=%q benchmark=%q len=%d", query, instPayload.Benchmark, len(instPayload.BenchmarkSeries))
		}
		if instPayload.BenchmarkSeries[0].Value != 0 {
			t.Fatalf("query=%q start=%v want 0", query, instPayload.BenchmarkSeries[0].Value)
		}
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
	ids, _ := invSeedServer(t)

	code, body := invGet(t, ids.handler, "/investments?currency=PLN&as_of=2025-12-31", false)
	if code != http.StatusOK {
		t.Fatalf("investments status=%d", code)
	}
	for _, want := range []string{
		`id="investments-benchmark-select"`,
		`data-benchmarks-url="/investments/benchmarks.json"`,
		`value="cpi"`,
		`Polish CPI`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("investments body missing %q", want)
		}
	}

	rec := doRequest(ids.handler, http.MethodGet, "/investments/benchmarks.json", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("benchmarks.json status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Benchmarks []struct {
			Key    string `json:"key"`
			Label  string `json:"label"`
			Ticker string `json:"ticker"`
		} `json:"benchmarks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode benchmarks.json: %v", err)
	}
	wantKey := fmt.Sprintf("instrument:%d", ids.vwceID)
	found := false
	for _, b := range payload.Benchmarks {
		if b.Key == wantKey && b.Ticker == "VWCE" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("benchmarks.json missing %s VWCE: %+v", wantKey, payload.Benchmarks)
	}
}
