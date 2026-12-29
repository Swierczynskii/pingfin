package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/timeutil"
)

func RegisterDashboardRoutes(s *Server, mgr *db.DBManager) {
	s.setDBManager(mgr)
	ts := s.Templates()
	if err := ts.RegisterPage("dashboard", "templates/index.html", "templates/partials/dashboard_content.html", "templates/partials/rebalance_panel.html", "templates/partials/monthly_returns_heatmap.html"); err != nil {
		panic(fmt.Sprintf("register dashboard page: %v", err))
	}

	s.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		dashHandleOverview(s, mgr, w, r)
	})
	s.HandleFunc("GET /dashboard/history.json", func(w http.ResponseWriter, r *http.Request) {
		dashHandleHistoryJSON(s, mgr, w, r)
	})
	s.HandleFunc("POST /dashboard/rebalance-targets", func(w http.ResponseWriter, r *http.Request) {
		dashHandleRebalanceTargets(s, mgr, w, r)
	})
	s.HandleFunc("GET /dashboard/rebalance-preview", func(w http.ResponseWriter, r *http.Request) {
		dashHandleRebalancePreview(s, mgr, w, r)
	})
	s.HandleFunc("POST /dashboard/rebalance-preview", func(w http.ResponseWriter, r *http.Request) {
		dashHandleRebalancePreview(s, mgr, w, r)
	})
}

func dashQueries(mgr *db.DBManager) *sqlcdb.Queries {
	if mgr == nil {
		return nil
	}
	return mgr.ReadQueries()
}

func dashBuildHistoryURL(currency, asOfRaw string) string {
	u := "/dashboard/history.json?currency=" + url.QueryEscape(currency)
	if strings.TrimSpace(asOfRaw) != "" {
		u += "&as_of=" + url.QueryEscape(strings.TrimSpace(asOfRaw))
	}
	return u
}

func dashBuildCurrencyHref(opt, asOfRaw string) string {
	href := "/?currency=" + opt
	if asOfRaw != "" {
		href += "&as_of=" + asOfRaw
	}
	return href
}

func dashDashboardData(s *Server, mgr *db.DBManager, r *http.Request, currency string, asOf time.Time, asOfRaw string, state dashRebalanceState) (map[string]any, error) {
	entry, err := s.cachedDashboard(r.Context(), mgr, currency, asOf)
	if err != nil {
		return nil, err
	}
	lang := LangFromContext(r.Context())
	tr := s.Translator()
	settings := dashLoadTargetSettings(r.Context(), mgr)
	mdSettings := loadSettingsSafeCtx(r, mgr)
	view := dashDashboardViewFrom(entry.snap, tr, lang, dashBuildHistoryURL(currency, asOfRaw), asOfRaw)
	var latestPriceDate *time.Time
	if entry.report != nil {
		latestPriceDate = entry.report.LatestPriceDate
	}
	if latestPriceDate == nil {
		latestPriceDate = entry.snap.Freshness.LatestMarketPriceDate
	}
	view.QuoteFreshness = buildQuoteFreshnessView(entry.report, asOf, s.nowTime(), latestPriceDate, tr, lang, mdSettings.LiveQuotesEnabled, r.URL.RequestURI(), "#dashboard-content")
	view.MonthlyReturns = dashMonthlyReturnsViewFrom(entry.hist)
	rebalance := dashBuildRebalanceView(entry.snap, tr, lang, settings, state)
	rebalance.Currency = currency
	rebalance.AsOfRaw = strings.TrimSpace(asOfRaw)
	view.Rebalance = rebalance
	return map[string]any{
		"Title":     tr.Translate(lang, "dashboard.page_title"),
		"ActiveNav": "dashboard",
		"Dashboard": view,
	}, nil
}

func dashHandleOverview(s *Server, mgr *db.DBManager, w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	currency := parseReportingCurrency(q.Get("currency"))
	asOfRaw := q.Get("as_of")
	asOf, err := parseAsOfDateAt(asOfRaw, s.nowTime())
	if err != nil {
		writeJSONDetail(w, http.StatusBadRequest, err.Error())
		return
	}
	data, err := dashDashboardData(s, mgr, r, currency, asOf, asOfRaw, dashRebalanceState{})
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.RenderPageOrPartial(w, r, "dashboard", "content_dashboard", data, http.StatusOK)
}

type dashHistoryPointJSON struct {
	Time        string   `json:"time"`
	Total       float64  `json:"total"`
	CostBasis   float64  `json:"cost_basis"`
	Cash        float64  `json:"cash"`
	Investments float64  `json:"investments"`
	Bonds       float64  `json:"bonds"`
	TwrPct      *float64 `json:"twr_pct,omitempty"`
}

type dashHistoryPayload struct {
	Currency   string                 `json:"currency"`
	AsOf       string                 `json:"as_of"`
	CPIMonthly map[string]int64       `json:"cpi_monthly"`
	Series     []dashHistoryPointJSON `json:"series"`
}

func dashHandleHistoryJSON(s *Server, mgr *db.DBManager, w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	currency := parseReportingCurrency(q.Get("currency"))
	asOf, err := parseAsOfDateAt(q.Get("as_of"), s.nowTime())
	if err != nil {
		writeJSONDetail(w, http.StatusBadRequest, err.Error())
		return
	}
	entry, err := s.cachedDashboard(r.Context(), mgr, currency, asOf)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	points := entry.hist
	cpiMonthly := entry.cpi
	series := make([]dashHistoryPointJSON, 0, len(points))
	for _, pt := range points {
		total, _ := pt.Total.Float64()
		cost, _ := pt.CostBasis.Float64()
		cash, _ := pt.Cash.Float64()
		inv, _ := pt.Investments.Float64()
		bonds, _ := pt.Bonds.Float64()
		var twrPct *float64
		if pt.TwrPct != nil {
			v, _ := pt.TwrPct.Float64()
			twrPct = &v
		}
		series = append(series, dashHistoryPointJSON{
			Time: pt.Date.Format(timeutil.DateLayout), Total: total, CostBasis: cost,
			Cash: cash, Investments: inv, Bonds: bonds, TwrPct: twrPct,
		})
	}
	writeJSON(w, http.StatusOK, dashHistoryPayload{
		Currency: currency, AsOf: asOf.Format(timeutil.DateLayout),
		CPIMonthly: cpiMonthly, Series: series,
	})
}
