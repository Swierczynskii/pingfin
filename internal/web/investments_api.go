package web

import (
	"net/http"
	"strings"
	"time"

	"pingfin/internal/benchmarks"
	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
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

func invLoadEnabledBenchmarks(r *http.Request, mgr *db.DBManager) []db.BenchmarkConfig {
	if mgr == nil {
		return nil
	}
	var keys []db.BenchmarkConfig
	err := mgr.WithReadQueries(func(q *sqlcdb.Queries) error {
		var err error
		keys, err = db.LoadEnabledBenchmarks(r.Context(), q)
		return err
	})
	if err != nil {
		return nil
	}
	return keys
}

func invLocalizedBenchmarkOptions(s *Server, mgr *db.DBManager, r *http.Request) []invBenchmarkOptionJSON {
	options := portfolio.ListBenchmarkOptions(invLoadEnabledBenchmarks(r, mgr))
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
	return items
}

func invHandleBenchmarksJSON(s *Server, mgr *db.DBManager, w http.ResponseWriter, r *http.Request) {
	items := invLocalizedBenchmarkOptions(s, mgr, r)
	writeJSON(w, http.StatusOK, invBenchmarksPayload{
		Benchmarks: items,
	})
}

func invParseBenchmarkParams(r *http.Request) []string {
	rawVals := r.URL.Query()["benchmark"]
	out := make([]string, 0, len(rawVals))
	for _, raw := range rawVals {
		for _, part := range strings.Split(raw, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out = append(out, trimmed)
			}
		}
	}
	return out
}

func invBenchmarkMeta(key string, configs []db.BenchmarkConfig, tr *Translator, lang string) (string, string) {
	if key == portfolio.BenchmarkKeyCPI {
		label := "Polish CPI"
		if tr != nil {
			if translated := tr.Translate(lang, "investments.benchmark_cpi"); translated != "" && translated != "investments.benchmark_cpi" {
				label = translated
			}
		}
		return label, "CPI"
	}
	def, hasDef := benchmarks.Lookup(key)
	localizedDefLabel := func() string {
		label := def.FallbackEN
		if def.LabelKey != "" && tr != nil {
			if translated := tr.Translate(lang, def.LabelKey); translated != "" && translated != def.LabelKey {
				label = translated
			}
		}
		return label
	}
	for _, cfg := range configs {
		if strings.EqualFold(cfg.Key, key) {
			if hasDef && (cfg.Label == "" || cfg.Label == def.FallbackEN) {
				return localizedDefLabel(), def.Ticker
			}
			label := cfg.Label
			if label == "" {
				label = cfg.Symbol
			}
			return label, cfg.Symbol
		}
	}
	if !hasDef {
		return key, strings.ToUpper(key)
	}
	return localizedDefLabel(), def.Ticker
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

type invBenchmarkSeriesJSON struct {
	Key    string                  `json:"key"`
	Label  string                  `json:"label"`
	Ticker string                  `json:"ticker"`
	Points []invBenchmarkPointJSON `json:"points"`
}

type invPerformancePayload struct {
	Currency        string                    `json:"currency"`
	AsOf            string                    `json:"as_of"`
	Benchmark       string                    `json:"benchmark,omitempty"`
	Series          []invPerformancePointJSON `json:"series"`
	BenchmarkSeries []invBenchmarkPointJSON   `json:"benchmark_series"`
	Benchmarks      []invBenchmarkSeriesJSON  `json:"benchmarks,omitempty"`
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
	lang := LangFromContext(r.Context())
	var tr *Translator
	if s != nil {
		tr = s.Translator()
	}
	configs := invLoadEnabledBenchmarks(r, mgr)
	rawBenchmarks := invParseBenchmarkParams(r)
	benchSeries := make([]invBenchmarkSeriesJSON, 0, len(rawBenchmarks))
	seenBenchmarks := make(map[string]bool, len(rawBenchmarks))
	for _, raw := range rawBenchmarks {
		benchPoints, resolvedKey, err := portfolio.ComputeBenchmarkSeries(r.Context(), mgr.ReadQueries(), dates, raw, f.currency, configs)
		if err != nil {
			writeJSONDetail(w, http.StatusInternalServerError, err.Error())
			return
		}
		if resolvedKey == "" || seenBenchmarks[resolvedKey] {
			continue
		}
		seenBenchmarks[resolvedKey] = true
		pts := make([]invBenchmarkPointJSON, 0, len(benchPoints))
		for _, bp := range benchPoints {
			val, _ := bp.Value.Float64()
			pts = append(pts, invBenchmarkPointJSON{
				Time:  bp.Date.Format(timeutil.DateLayout),
				Value: val,
			})
		}
		label, ticker := invBenchmarkMeta(resolvedKey, configs, tr, lang)
		benchSeries = append(benchSeries, invBenchmarkSeriesJSON{
			Key:    resolvedKey,
			Label:  label,
			Ticker: ticker,
			Points: pts,
		})
	}
	firstKey := ""
	firstSeries := []invBenchmarkPointJSON{}
	if len(benchSeries) > 0 {
		firstKey = benchSeries[0].Key
		firstSeries = benchSeries[0].Points
	}
	writeJSON(w, http.StatusOK, invPerformancePayload{
		Currency:        f.currency,
		AsOf:            f.asOf.Format(timeutil.DateLayout),
		Benchmark:       firstKey,
		Series:          series,
		BenchmarkSeries: firstSeries,
		Benchmarks:      benchSeries,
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
