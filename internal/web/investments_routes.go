package web

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db"
	"pingfin/internal/portfolio"
)

func RegisterInvestmentsRoutes(s *Server, mgr *db.DBManager) {
	s.setDBManager(mgr)
	ts := s.Templates()
	if err := ts.RegisterPage("investments", "templates/investments/index.html", "templates/investments/partials/workspace.html"); err != nil {
		panic(fmt.Sprintf("register investments page: %v", err))
	}
	if err := ts.RegisterPage("investments_position_detail", "templates/investments/position_detail.html"); err != nil {
		panic(fmt.Sprintf("register investments position detail page: %v", err))
	}

	s.HandleFunc("GET /investments", func(w http.ResponseWriter, r *http.Request) {
		invHandleOverview(s, mgr, w, r)
	})
	s.HandleFunc("GET /investments/performance.json", func(w http.ResponseWriter, r *http.Request) {
		invHandlePerformanceJSON(s, mgr, w, r)
	})
	s.HandleFunc("GET /investments/benchmarks.json", func(w http.ResponseWriter, r *http.Request) {
		invHandleBenchmarksJSON(s, mgr, w, r)
	})
	s.HandleFunc("GET /investments/positions/{instrument_id}/chart.json", func(w http.ResponseWriter, r *http.Request) {
		invHandlePositionChartJSON(s, mgr, w, r)
	})
	s.HandleFunc("GET /investments/positions/{instrument_id}", func(w http.ResponseWriter, r *http.Request) {
		invHandlePositionDetail(s, mgr, w, r)
	})
}

func invParseTaxWrapper(raw string) string {
	cleaned := strings.ToUpper(strings.TrimSpace(raw))
	if slices.Contains(db.TaxWrappers, cleaned) {
		return cleaned
	}
	return "ALL"
}

func invParseGroupBy(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "account":
		return "account"
	case "tax_wrapper":
		return "tax_wrapper"
	case "asset_class":
		return "asset_class"
	default:
		return "position"
	}
}

func invParseAccountID(raw string) (id *int64, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, true
	}
	v, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		return nil, false
	}
	if v <= 0 {
		return nil, true
	}
	return &v, true
}

func invParseCustomLimit(raw string) *decimal.Decimal {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	value, err := decimal.NewFromString(trimmed)
	if err != nil || value.IsNegative() {
		return nil
	}
	return &value
}

func invFilterQuery(currency string, accountID *int64, taxWrapper, groupBy, asOfRaw string) string {
	var b strings.Builder
	b.WriteString("currency=")
	b.WriteString(url.QueryEscape(currency))
	if groupBy != "" {
		b.WriteString("&group_by=")
		b.WriteString(url.QueryEscape(groupBy))
	}
	if accountID != nil {
		b.WriteString("&account_id=")
		b.WriteString(strconv.FormatInt(*accountID, 10))
	}
	if taxWrapper != "ALL" {
		b.WriteString("&tax_wrapper=")
		b.WriteString(url.QueryEscape(taxWrapper))
	}
	if strings.TrimSpace(asOfRaw) != "" {
		b.WriteString("&as_of=")
		b.WriteString(url.QueryEscape(strings.TrimSpace(asOfRaw)))
	}
	return b.String()
}

func invBuildQueryString(currency string, accountID *int64, taxWrapper, groupBy, asOfRaw string) string {
	return invFilterQuery(currency, accountID, taxWrapper, groupBy, asOfRaw)
}

func invPerformanceURL(currency string, accountID *int64, taxWrapper, asOfRaw string) string {
	return "/investments/performance.json?" + invFilterQuery(currency, accountID, taxWrapper, "", asOfRaw)
}

func invPositionChartURL(instrumentID int64, currency string, accountID *int64, taxWrapper, asOfRaw string) string {
	return fmt.Sprintf("/investments/positions/%d/chart.json?", instrumentID) + invFilterQuery(currency, accountID, taxWrapper, "", asOfRaw)
}

type invFilters struct {
	currency   string
	accountID  *int64
	taxWrapper string
	groupBy    string
	asOfRaw    string
	asOf       time.Time
}

func invParseFilters(r *http.Request, now time.Time) (invFilters, string, bool) {
	q := r.URL.Query()
	accountID, ok := invParseAccountID(q.Get("account_id"))
	if !ok {
		return invFilters{}, "Invalid account_id.", false
	}
	asOf, err := parseAsOfDateAt(q.Get("as_of"), now)
	if err != nil {
		return invFilters{}, err.Error(), false
	}
	return invFilters{
		currency:   parseReportingCurrency(q.Get("currency")),
		accountID:  accountID,
		taxWrapper: invParseTaxWrapper(q.Get("tax_wrapper")),
		groupBy:    invParseGroupBy(q.Get("group_by")),
		asOfRaw:    q.Get("as_of"),
		asOf:       asOf,
	}, "", true
}

func invHandleOverview(s *Server, mgr *db.DBManager, w http.ResponseWriter, r *http.Request) {
	if mgr == nil {
		writeJSONDetail(w, http.StatusInternalServerError, "database manager is not configured")
		return
	}
	f, detail, ok := invParseFilters(r, s.nowTime())
	if !ok {
		writeJSONDetail(w, http.StatusBadRequest, detail)
		return
	}
	entry, err := s.cachedInvestments(r.Context(), mgr, portfolio.ReportOptions{
		ReportingCurrency: f.currency,
		AccountID:         f.accountID,
		TaxWrapper:        f.taxWrapper,
		GroupBy:           f.groupBy,
		AsOfDate:          &f.asOf,
	}, f.asOf)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	report := entry.report
	settings := loadSettingsSafeCtx(r, mgr)
	limits, err := portfolio.ComputeContributionLimits(r.Context(), mgr.ReadQueries(), portfolio.LimitOptions{
		AsOfDate:        &f.asOf,
		IKZEMode:        settings.IKZELimitMode,
		IKECustomLimit:  invParseCustomLimit(settings.IKECustomLimit),
		IKZECustomLimit: invParseCustomLimit(settings.IKZECustomLimit),
	})
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	filterQS := invBuildQueryString(f.currency, f.accountID, f.taxWrapper, f.groupBy, f.asOfRaw)
	lang := LangFromContext(r.Context())
	benchmarkOptions, err := invLocalizedBenchmarkOptions(s, r)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	reportView := invReportViewFrom(report, filterQS, s.Translator(), lang)
	reportView.QuoteFreshness = buildQuoteFreshnessView(report, f.asOf, s.nowTime(), report.LatestPriceDate, s.Translator(), lang, settings.LiveQuotesEnabled, r.URL.RequestURI(), "#investments-workspace")
	data := map[string]any{
		"Title":               "PingFin | Investments",
		"ActiveNav":           "investments",
		"Report":              reportView,
		"MonthlyReturns":      invMonthlyReturnsViewFrom(entry.series),
		"Limits":              invLimitsViewFrom(limits, s.Translator(), lang),
		"BenchmarkOptions":    benchmarkOptions,
		"AsOfRaw":             strings.TrimSpace(f.asOfRaw),
		"PerformanceURL":      invPerformanceURL(f.currency, f.accountID, f.taxWrapper, f.asOfRaw),
		"FilterQS":            filterQS,
		"ReportingCurrencies": reportingCurrencies,
		"TaxWrappersList":     db.TaxWrappers,
	}
	s.RenderPageOrPartial(w, r, "investments", "content_workspace", data, http.StatusOK)
}

func invHandlePositionDetail(s *Server, mgr *db.DBManager, w http.ResponseWriter, r *http.Request) {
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
	detailObj, err := portfolio.GetPositionDetail(r.Context(), mgr.ReadQueries(), instrumentID, portfolio.ReportOptions{
		ReportingCurrency: f.currency,
		AccountID:         f.accountID,
		TaxWrapper:        f.taxWrapper,
		AsOfDate:          &f.asOf,
	})
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if detailObj == nil {
		writeJSONDetail(w, http.StatusNotFound, "Instrument not found")
		return
	}
	fundamentals, err := invLoadFundamentalsView(r.Context(), mgr, detailObj)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	backQS := invBuildQueryString(f.currency, f.accountID, f.taxWrapper, f.groupBy, f.asOfRaw)
	data := map[string]any{
		"Title":        "PingFin | " + detailObj.Ticker,
		"ActiveNav":    "investments",
		"Detail":       invDetailViewFrom(detailObj),
		"Fundamentals": fundamentals,
		"BackURL":      "/investments?" + backQS,
		"ChartURL":     invPositionChartURL(instrumentID, f.currency, f.accountID, f.taxWrapper, f.asOfRaw),
	}
	s.RenderPageOrPartial(w, r, "investments_position_detail", "", data, http.StatusOK)
}
