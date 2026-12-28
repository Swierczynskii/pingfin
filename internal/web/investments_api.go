package web

import (
	"net/http"
	"time"

	"pingfin/internal/db"
	"pingfin/internal/portfolio"
	"pingfin/internal/timeutil"
)

type invBenchmarkOptionJSON struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Ticker string `json:"ticker"`
}

type invBenchmarksPayload struct {
	Benchmarks []invBenchmarkOptionJSON `json:"benchmarks"`
}

func invLocalizedBenchmarkOptions(s *Server, r *http.Request) ([]invBenchmarkOptionJSON, error) {
	options, err := portfolio.ListBenchmarkOptions(r.Context(), nil)
	if err != nil {
		return nil, err
	}
	lang := LangFromContext(r.Context())
	var tr *Translator
	if s != nil {
		tr = s.Translator()
	}
	items := make([]invBenchmarkOptionJSON, 0, len(options))
	for _, opt := range options {
		label := opt.Label
		if opt.LabelKey != "" && tr != nil {
			if translated := tr.Translate(lang, opt.LabelKey); translated != "" && translated != opt.LabelKey {
				label = translated
			}
		}
		items = append(items, invBenchmarkOptionJSON{
			Key:    opt.Key,
			Label:  label,
			Ticker: opt.Ticker,
		})
	}
	return items, nil
}

func invHandleBenchmarksJSON(s *Server, mgr *db.DBManager, w http.ResponseWriter, r *http.Request) {
	if mgr == nil {
		writeJSONDetail(w, http.StatusInternalServerError, "database manager is not configured")
		return
	}
	items, err := invLocalizedBenchmarkOptions(s, r)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, invBenchmarksPayload{
		Benchmarks: items,
	})
}

type invPerformancePointJSON struct {
	Time      string  `json:"time"`
	Value     float64 `json:"value"`
	CostBasis float64 `json:"cost_basis"`
	TwrPct    float64 `json:"twr_pct"`
}

type invBenchmarkPointJSON struct {
	Time  string  `json:"time"`
	Value float64 `json:"value"`
}

type invPerformancePayload struct {
	Currency        string                    `json:"currency"`
	AsOf            string                    `json:"as_of"`
	Benchmark       string                    `json:"benchmark,omitempty"`
	Series          []invPerformancePointJSON `json:"series"`
	BenchmarkSeries []invBenchmarkPointJSON   `json:"benchmark_series"`
}

func invHandlePerformanceJSON(s *Server, mgr *db.DBManager, w http.ResponseWriter, r *http.Request) {
	if mgr == nil {
		writeJSONDetail(w, http.StatusInternalServerError, "database manager is not configured")
		return
	}
	f, detail, ok := invParseFilters(r, s.nowTime())
	if !ok {
		writeJSONDetail(w, http.StatusBadRequest, detail)
		return
	}
	points, err := s.cachedSeries(r.Context(), mgr, portfolio.ReportOptions{
		ReportingCurrency: f.currency,
		AccountID:         f.accountID,
		TaxWrapper:        f.taxWrapper,
		AsOfDate:          &f.asOf,
	}, f.asOf)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	series := make([]invPerformancePointJSON, 0, len(points))
	dates := make([]time.Time, 0, len(points))
	for _, pt := range points {
		value, _ := pt.Value.Float64()
		cost, _ := pt.CostBasis.Float64()
		twr, _ := pt.TwrPct.Float64()
		dates = append(dates, pt.Date)
		series = append(series, invPerformancePointJSON{
			Time:      pt.Date.Format(timeutil.DateLayout),
			Value:     value,
			CostBasis: cost,
			TwrPct:    twr,
		})
	}
	benchmarkRaw := r.URL.Query().Get("benchmark")
	benchPoints, resolvedBenchmark, err := portfolio.ComputeBenchmarkSeries(r.Context(), mgr.ReadQueries(), dates, benchmarkRaw)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	benchmarkSeries := make([]invBenchmarkPointJSON, 0, len(benchPoints))
	for _, bp := range benchPoints {
		val, _ := bp.Value.Float64()
		benchmarkSeries = append(benchmarkSeries, invBenchmarkPointJSON{
			Time:  bp.Date.Format(timeutil.DateLayout),
			Value: val,
		})
	}
	writeJSON(w, http.StatusOK, invPerformancePayload{
		Currency:        f.currency,
		AsOf:            f.asOf.Format(timeutil.DateLayout),
		Benchmark:       resolvedBenchmark,
		Series:          series,
		BenchmarkSeries: benchmarkSeries,
	})
}

type invPositionPricePointJSON struct {
	Time  string  `json:"time"`
	Value float64 `json:"value"`
}

type invPositionMarkerJSON struct {
	Time     string  `json:"time"`
	Type     string  `json:"type"`
	Price    float64 `json:"price"`
	Quantity string  `json:"quantity"`
	Account  string  `json:"account"`
}

type invPositionChartPayload struct {
	InstrumentID int64                       `json:"instrument_id"`
	Ticker       string                      `json:"ticker"`
	Currency     string                      `json:"currency"`
	AsOf         string                      `json:"as_of"`
	Prices       []invPositionPricePointJSON `json:"prices"`
	Markers      []invPositionMarkerJSON     `json:"markers"`
	AvgCost      *float64                    `json:"avg_cost,omitempty"`
}

func invHandlePositionChartJSON(s *Server, mgr *db.DBManager, w http.ResponseWriter, r *http.Request) {
	if mgr == nil {
		writeJSONDetail(w, http.StatusInternalServerError, "database manager is not configured")
		return
	}
	instrumentID, ok := pathID(r, "instrument_id")
	if !ok {
		writeJSONDetail(w, http.StatusNotFound, "Instrument not found")
		return
	}
	f, detail, ok := invParseFilters(r, s.nowTime())
	if !ok {
		writeJSONDetail(w, http.StatusBadRequest, detail)
		return
	}
	chartData, err := portfolio.GetPositionChartData(r.Context(), mgr.ReadQueries(), instrumentID, portfolio.ReportOptions{
		ReportingCurrency: f.currency,
		AccountID:         f.accountID,
		TaxWrapper:        f.taxWrapper,
		AsOfDate:          &f.asOf,
	})
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if chartData == nil {
		writeJSONDetail(w, http.StatusNotFound, "Instrument not found")
		return
	}
	prices := make([]invPositionPricePointJSON, 0, len(chartData.Prices))
	for _, pt := range chartData.Prices {
		val, _ := pt.Price.Float64()
		prices = append(prices, invPositionPricePointJSON{
			Time:  pt.Date.Format(timeutil.DateLayout),
			Value: val,
		})
	}
	markers := make([]invPositionMarkerJSON, 0, len(chartData.Markers))
	for _, m := range chartData.Markers {
		priceVal, _ := m.Price.Float64()
		markers = append(markers, invPositionMarkerJSON{
			Time:     m.Date.Format(timeutil.DateLayout),
			Type:     m.Type,
			Price:    priceVal,
			Quantity: invFormatQty(m.Quantity),
			Account:  m.AccountName,
		})
	}
	var avgCost *float64
	if chartData.AvgCost != nil {
		v, _ := chartData.AvgCost.Float64()
		avgCost = &v
	}
	writeJSON(w, http.StatusOK, invPositionChartPayload{
		InstrumentID: chartData.InstrumentID,
		Ticker:       chartData.Ticker,
		Currency:     chartData.Currency,
		AsOf:         chartData.AsOfDate.Format(timeutil.DateLayout),
		Prices:       prices,
		Markers:      markers,
		AvgCost:      avgCost,
	})
}
