// Dashboard web routes (port of web/dashboard_routes.py): GET / (full
// page or HTMX partial) and GET /dashboard/history.json. Money/percent
// formatting reuses the investments helpers (same Python helpers);
// translated labels that depend on tile/slice branches are precomputed
// into view structs because the shared template FuncMap is fixed.
package web

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/portfolio"
)

var dashReportingCurrencies = []string{"PLN", "USD"}

// RegisterDashboardRoutes registers the dashboard page templates and
// routes on s, reading through mgr on every request.
func RegisterDashboardRoutes(s *Server, mgr *db.DBManager) {
	s.setDBManager(mgr)
	ts := s.Templates()
	if err := ts.RegisterPage("dashboard", "templates/index.html", "templates/partials/dashboard_content.html", "templates/partials/rebalance_panel.html"); err != nil {
		panic(fmt.Sprintf("register dashboard page: %v", err))
	}

	s.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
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
	// Dashboard payloads are pure reads: serve them from the RO pool
	// so concurrent GETs do not queue behind the single RW connection.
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

// --- view models ------------------------------------------------------------

type dashCurrencyOptionView struct {
	Code    string
	Href    string
	Pressed string // "true" | "false"
}

type dashTileView struct {
	ID          string
	Href        string
	ColorToken  string
	Label       string
	Subtitle    string
	TitleDetail string
	CategoryKey string
	ValueStr    string
	WeightStr   string
	Style       template.CSS
	SizeClass   string
}

type dashSliceView struct {
	ID          string
	Href        string
	ColorToken  string
	Label       string
	TitleDetail string
	ValueStr    string
	WeightStr   string
	PathD       string
	Style       template.CSS
}

type dashLegendView struct {
	ID          string
	Href        string
	ColorToken  string
	Label       string
	CategoryKey string
	ValueStr    string
	WeightStr   string
	Style       template.CSS
}

type dashCategoryView struct {
	Href       string
	ColorToken string
	LabelKey   string
	DescKey    string
	Count      int
	WeightStr  string
	ValueStr   string
	Style      template.CSS
}

type dashAllocationSliceView struct {
	ID          string
	Href        string
	Label       string
	ValueStr    string
	WeightStr   string
	PathD       string
	SliceStyle  template.CSS
	SwatchStyle template.CSS
}

type dashAllocationBreakdownView struct {
	TitleKey         string
	ColumnKey        string
	Currency         string
	Slices           []dashAllocationSliceView
	Legend           []dashAllocationSliceView
	HasSlices        bool
	TotalNetWorthStr string
	TotalWeightStr   string
}

// dashVarStyle builds a trusted CSS declaration referencing a color token.
// Tokens come only from internal constant tables in the portfolio engine
// (e.g. "--color-series-indigo"), never from user input. template.CSS is
// required because html/template otherwise sanitizes dynamic var() values
// in style attributes to ZgotmplZ (pin-7tux parity fix).
func dashVarStyle(property, token string) template.CSS {
	return template.CSS(property + ": var(" + token + ");")
}

type dashFreshnessView struct {
	LatestMarketPriceDateStr string
	LatestFXRateDateStr      string
	ETLStatus                string
	ETLJobType               string
	ETLFinishedShort         string
	HasETLFinished           bool
	MissingCPICount          int
	HasMissingCPI            bool
}

type dashDashboardView struct {
	ReportingCurrency string
	AsOfDateStr       string
	TotalNetWorthStr  string
	TotalWeightStr    string
	HasData           bool
	HasDelta          bool
	DeltaAmountStr    string
	DeltaClass        string
	HasDeltaPct       bool
	DeltaPctStr       string
	DeltaReferenceStr string
	// Whole-portfolio performance (pin-p4ea), "—" when nil.
	TwrStr          string
	TwrDelta        string
	CagrStr         string
	CagrDelta       string
	HasMissingFX    bool
	MissingFXJoined string
	Freshness       dashFreshnessView
	CurrencyOptions []dashCurrencyOptionView
	HasTiles        bool
	Tiles           []dashTileView
	Slices          []dashSliceView
	Legend          []dashLegendView
	Categories      []dashCategoryView
	Pillars         dashAllocationBreakdownView
	Currency        dashAllocationBreakdownView
	Wrapper         dashAllocationBreakdownView
	HistoryURL      string
	Rebalance       dashRebalanceView
	QuoteFreshness  quoteFreshnessView
}

type dashRebalanceRowView struct {
	CategoryKey     string
	CategoryLower   string
	InputName       string
	Label           string
	Style           template.CSS
	CurrentPctStr   string
	TargetPctInput  string
	TargetPctStr    string
	DriftStr        string
	CurrentValueStr string
	SuggestedStr    string
	PostPctStr      string
}

type dashRebalanceView struct {
	Configured        bool
	HasError          bool
	ErrorMsg          string
	Saved             bool
	Currency          string
	AsOfRaw           string
	NewCashInput      string
	HasSuggested      bool
	TotalValueStr     string
	TotalSuggestedStr string
	Rows              []dashRebalanceRowView
}

type dashRebalanceState struct {
	TargetsOverride bool
	InvestmentsRaw  string
	BondsRaw        string
	CashRaw         string
	NewCashRaw      string
	ErrorMsg        string
	HasError        bool
	Saved           bool
}

func dashTileLabel(tr *Translator, lang string, id string, rawLabel string, groupedCount int) string {
	if groupedCount > 1 {
		return tr.Translate(lang, "dashboard.treemap_other")
	}
	if id == "cash-total" {
		return tr.Translate(lang, "dashboard.legend_cash_short")
	}
	return rawLabel
}

func dashTileSizeClass(width, height float64) string {
	area := width * height
	switch {
	case width < 3 || height < 6 || area < 30:
		return "is-micro"
	case width < 9 || height < 13 || area < 150:
		return "is-tiny"
	case width < 12 || height < 22 || area < 340:
		return "is-compact"
	default:
		return ""
	}
}

func dashETLShort(v *string) string {
	if v == nil {
		return ""
	}
	s := *v
	if len(s) > 16 {
		s = s[:16]
	}
	return strings.Replace(s, "T", " ", 1)
}

func dashAllocationLabel(tr *Translator, lang, id, label string) string {
	if strings.HasPrefix(id, "pillar-") {
		return tr.Translate(lang, "category."+strings.TrimPrefix(id, "pillar-"))
	}
	return label
}

func dashAllocationBreakdownFrom(slices []portfolio.AllocationSlice, tr *Translator, lang, ccy, titleKey, columnKey, totalNetWorthStr, totalWeightStr string) dashAllocationBreakdownView {
	v := dashAllocationBreakdownView{
		TitleKey: titleKey, ColumnKey: columnKey, Currency: ccy,
		Slices: []dashAllocationSliceView{}, Legend: []dashAllocationSliceView{},
		TotalNetWorthStr: totalNetWorthStr, TotalWeightStr: totalWeightStr,
	}
	for _, sl := range slices {
		item := dashAllocationSliceView{
			ID: sl.ID, Href: sl.Href, Label: dashAllocationLabel(tr, lang, sl.ID, sl.Label),
			ValueStr: invFormatMoneyDec(sl.Value, ccy), WeightStr: invFormatPctDec(sl.WeightPct, false),
			PathD:       sl.PathD,
			SliceStyle:  dashVarStyle("fill", sl.ColorToken),
			SwatchStyle: dashVarStyle("background-color", sl.ColorToken),
		}
		v.Slices = append(v.Slices, item)
		v.Legend = append(v.Legend, item)
	}
	v.HasSlices = len(v.Slices) > 0
	return v
}

func dashDashboardViewFrom(snap *portfolio.NetWorthSnapshot, tr *Translator, lang, historyURL, asOfRaw string) dashDashboardView {
	ccy := string(snap.ReportingCurrency)
	f := snap.Freshness
	fresh := dashFreshnessView{
		LatestMarketPriceDateStr: "—",
		LatestFXRateDateStr:      "—",
		ETLStatus:                "",
		MissingCPICount:          f.MissingCPILotsCount,
		HasMissingCPI:            f.MissingCPILotsCount > 0,
	}
	if f.LatestMarketPriceDate != nil {
		fresh.LatestMarketPriceDateStr = f.LatestMarketPriceDate.Format("2006-01-02")
	}
	if f.LatestFXRateDate != nil {
		fresh.LatestFXRateDateStr = f.LatestFXRateDate.Format("2006-01-02")
	}
	if f.LatestETLStatus != nil {
		fresh.ETLStatus = *f.LatestETLStatus
	}
	if f.LatestETLJobType != nil {
		fresh.ETLJobType = *f.LatestETLJobType
	}
	if f.LatestETLFinishedAt != nil {
		fresh.ETLFinishedShort = dashETLShort(f.LatestETLFinishedAt)
		fresh.HasETLFinished = true
	}

	totalWeight := invFormatPctDec(decimal.Zero, false)
	// Python: format_pct(100 if total_net_worth > 0 else 0)
	if snap.TotalNetWorth.GreaterThan(decimal.Zero) {
		totalWeight = invFormatPctDec(decimal.NewFromInt(100), false)
	}

	v := dashDashboardView{
		ReportingCurrency: ccy,
		AsOfDateStr:       snap.AsOfDate.Format("2006-01-02"),
		TotalNetWorthStr:  invFormatMoneyDec(snap.TotalNetWorth, ccy),
		TotalWeightStr:    totalWeight,
		HasData:           snap.HasData,
		HasMissingFX:      len(f.MissingFXCurrencies) > 0,
		MissingFXJoined:   strings.Join(f.MissingFXCurrencies, ", "),
		Freshness:         fresh,
		HistoryURL:        historyURL,
		Tiles:             []dashTileView{},
		Slices:            []dashSliceView{},
		Legend:            []dashLegendView{},
		Categories:        []dashCategoryView{},
		TwrStr:            invFormatRatePct(snap.TWR, true),
		TwrDelta:          invDeltaClass(snap.TWR),
		CagrStr:           invFormatRatePct(snap.CAGR, true),
		CagrDelta:         invDeltaClass(snap.CAGR),
	}
	if snap.DeltaAmount != nil {
		v.HasDelta = true
		v.DeltaAmountStr = invFormatSignedMoney(snap.DeltaAmount, ccy)
		v.DeltaClass = invDeltaClass(snap.DeltaAmount)
		if snap.DeltaPct != nil {
			v.HasDeltaPct = true
			v.DeltaPctStr = invFormatPct(snap.DeltaPct, true)
		}
		if snap.DeltaReferenceDate != nil {
			v.DeltaReferenceStr = snap.DeltaReferenceDate.Format("2006-01-02")
		}
	}
	for _, opt := range dashReportingCurrencies {
		pressed := "false"
		if ccy == opt {
			pressed = "true"
		}
		v.CurrencyOptions = append(v.CurrencyOptions, dashCurrencyOptionView{
			Code: opt, Href: dashBuildCurrencyHref(opt, asOfRaw), Pressed: pressed,
		})
	}
	for _, tile := range snap.TreemapTiles {
		catKey := "category." + strings.ToLower(string(tile.Category))
		catLabel := tr.Translate(lang, catKey)
		label := dashTileLabel(tr, lang, tile.ID, tile.Label, tile.GroupedCount)
		sub := tile.Subtitle
		if string(tile.Category) == "BONDS" && tile.GroupedCount == 1 && tile.LotCount > 1 {
			sub = tr.Translate(lang, "dashboard.bond_lots_count", "count", tile.LotCount)
		}
		detail := catLabel
		if tile.GroupedCount > 1 {
			detail = sub + " · " + catLabel
		}
		v.Tiles = append(v.Tiles, dashTileView{
			ID: tile.ID, Href: tile.Href, ColorToken: tile.ColorToken,
			Label: label, Subtitle: sub, TitleDetail: detail, CategoryKey: catKey,
			ValueStr:  invFormatMoneyDec(tile.Value, ccy),
			WeightStr: invFormatPctDec(tile.WeightPct, false),
			Style: template.CSS(fmt.Sprintf("left: %.4f%%; top: %.4f%%; width: %.4f%%; height: %.4f%%; --tile-color: var(%s);",
				tile.X, tile.Y, tile.Width, tile.Height, tile.ColorToken)),
			SizeClass: dashTileSizeClass(tile.Width, tile.Height),
		})
		v.Legend = append(v.Legend, dashLegendView{
			ID: tile.ID, Href: tile.Href, ColorToken: tile.ColorToken,
			Label: label, CategoryKey: catKey,
			ValueStr:  invFormatMoneyDec(tile.Value, ccy),
			WeightStr: invFormatPctDec(tile.WeightPct, false),
			Style:     dashVarStyle("background-color", tile.ColorToken),
		})
	}
	v.HasTiles = len(snap.TreemapTiles) > 0
	for _, sl := range snap.DonutSlices {
		catKey := "category." + strings.ToLower(string(sl.Category))
		catLabel := tr.Translate(lang, catKey)
		label := dashTileLabel(tr, lang, sl.ID, sl.Label, sl.GroupedCount)
		detail := catLabel
		if sl.GroupedCount > 1 {
			detail = sl.Subtitle + " · " + catLabel
		}
		v.Slices = append(v.Slices, dashSliceView{
			ID: sl.ID, Href: sl.Href, ColorToken: sl.ColorToken,
			Label: label, TitleDetail: detail,
			ValueStr:  invFormatMoneyDec(sl.Value, ccy),
			WeightStr: invFormatPctDec(sl.WeightPct, false),
			PathD:     sl.PathD,
			Style:     dashVarStyle("fill", sl.ColorToken),
		})
	}
	for _, cat := range snap.Categories {
		key := "category." + strings.ToLower(string(cat.Category))
		v.Categories = append(v.Categories, dashCategoryView{
			Href: cat.Href, ColorToken: cat.ColorToken,
			LabelKey: key, DescKey: key + ".desc",
			Count:     cat.Count,
			WeightStr: invFormatPctDec(cat.WeightPct, false),
			ValueStr:  invFormatMoneyDec(cat.Value, ccy),
			Style:     dashVarStyle("background-color", cat.ColorToken),
		})
	}
	v.Pillars = dashAllocationBreakdownFrom(snap.PillarBreakdown, tr, lang, ccy, "dashboard.allocation_pillars_title", "dashboard.col_asset_class", v.TotalNetWorthStr, v.TotalWeightStr)
	v.Currency = dashAllocationBreakdownFrom(snap.CurrencyBreakdown, tr, lang, ccy, "dashboard.allocation_currency_title", "common.currency", v.TotalNetWorthStr, v.TotalWeightStr)
	v.Wrapper = dashAllocationBreakdownFrom(snap.WrapperBreakdown, tr, lang, ccy, "dashboard.allocation_wrapper_title", "common.tax_wrapper", v.TotalNetWorthStr, v.TotalWeightStr)
	return v
}

func dashFormatPP(d decimal.Decimal) string {
	q := money.RoundHalfUp(d, 2)
	if q.IsZero() {
		q = decimal.Zero
	}
	prefix := ""
	if q.GreaterThan(decimal.Zero) {
		prefix = "+"
	}
	return prefix + q.StringFixed(2)
}

func dashTargetInputString(d decimal.Decimal) string {
	return d.String()
}

func dashLoadTargetSettings(ctx context.Context, mgr *db.DBManager) db.TargetAllocationSettings {
	if mgr == nil {
		return db.DefaultTargetAllocationSettings()
	}
	var out db.TargetAllocationSettings
	err := mgr.WithReadQueries(func(q *sqlcdb.Queries) error {
		var err error
		out, err = db.LoadTargetAllocationSettings(ctx, q)
		return err
	})
	if err != nil {
		return db.DefaultTargetAllocationSettings()
	}
	return out
}

func dashBuildRebalanceView(snap *portfolio.NetWorthSnapshot, tr *Translator, lang string, settings db.TargetAllocationSettings, state dashRebalanceState) dashRebalanceView {
	ccy := string(snap.ReportingCurrency)
	total := snap.InvestmentsTotal.Add(snap.BondsTotal).Add(snap.CashTotal)
	view := dashRebalanceView{
		Configured:    settings.Configured,
		HasError:      state.HasError,
		ErrorMsg:      state.ErrorMsg,
		Saved:         state.Saved,
		Currency:      ccy,
		NewCashInput:  state.NewCashRaw,
		TotalValueStr: invFormatMoneyDec(total, ccy),
	}
	targetInputs := []string{
		dashTargetInputString(settings.InvestmentsPct),
		dashTargetInputString(settings.BondsPct),
		dashTargetInputString(settings.CashPct),
	}
	if !settings.Configured {
		targetInputs = []string{"", "", ""}
	}
	if state.TargetsOverride {
		targetInputs = []string{state.InvestmentsRaw, state.BondsRaw, state.CashRaw}
	}

	newCash := decimal.Zero
	hasNewCash := false
	if strings.TrimSpace(state.NewCashRaw) != "" {
		d, err := decimal.NewFromString(strings.TrimSpace(state.NewCashRaw))
		if err != nil || d.IsNegative() {
			if !view.HasError {
				view.HasError = true
				view.ErrorMsg = tr.Translate(lang, "dashboard.rebalance_error_new_cash")
			}
		} else {
			newCash = d
			hasNewCash = true
		}
	}

	allocations := [3]decimal.Decimal{}
	if settings.Configured && hasNewCash {
		split, err := portfolio.BuyOnlyRebalance(portfolio.RebalanceInput{
			CurrentInvestments:   snap.InvestmentsTotal,
			CurrentBonds:         snap.BondsTotal,
			CurrentCash:          snap.CashTotal,
			TargetInvestmentsPct: settings.InvestmentsPct,
			TargetBondsPct:       settings.BondsPct,
			TargetCashPct:        settings.CashPct,
			NewCash:              newCash,
		})
		if err == nil {
			view.HasSuggested = true
			allocations = [3]decimal.Decimal{split.Investments, split.Bonds, split.Cash}
			view.TotalSuggestedStr = invFormatMoneyDec(split.Total(), ccy)
		}
	}

	rows := []struct {
		category    portfolio.AssetCategory
		key         string
		lower       string
		inputName   string
		token       string
		value       decimal.Decimal
		targetPct   decimal.Decimal
		allocation  decimal.Decimal
		targetInput string
	}{
		{portfolio.CategoryInvestments, "category.investments", "investments", "investments_pct", "--color-series-indigo", snap.InvestmentsTotal, settings.InvestmentsPct, allocations[0], targetInputs[0]},
		{portfolio.CategoryBonds, "category.bonds", "bonds", "bonds_pct", "--color-series-plum", snap.BondsTotal, settings.BondsPct, allocations[1], targetInputs[1]},
		{portfolio.CategoryCash, "category.cash", "cash", "cash_pct", "--color-series-ochre", snap.CashTotal, settings.CashPct, allocations[2], targetInputs[2]},
	}
	postTotal := total.Add(newCash)
	for _, row := range rows {
		currentPct := decimal.Zero
		if total.GreaterThan(decimal.Zero) {
			currentPct = row.value.Div(total).Mul(decimal.NewFromInt(100))
		}
		targetPctStr := "—"
		driftStr := "—"
		if settings.Configured {
			targetPctStr = invFormatPctDec(row.targetPct, false)
			drift := currentPct.Sub(row.targetPct)
			driftStr = dashFormatPP(drift) + " " + tr.Translate(lang, "dashboard.rebalance_pp")
		}
		suggestedStr := "—"
		postPctStr := "—"
		if view.HasSuggested {
			suggestedStr = invFormatMoneyDec(row.allocation, ccy)
			if postTotal.GreaterThan(decimal.Zero) {
				postPct := row.value.Add(row.allocation).Div(postTotal).Mul(decimal.NewFromInt(100))
				postPctStr = invFormatPctDec(postPct, false)
			}
		}
		view.Rows = append(view.Rows, dashRebalanceRowView{
			CategoryKey:     row.key,
			CategoryLower:   row.lower,
			InputName:       row.inputName,
			Label:           tr.Translate(lang, row.key),
			Style:           dashVarStyle("background-color", row.token),
			CurrentPctStr:   invFormatPctDec(currentPct, false),
			TargetPctInput:  row.targetInput,
			TargetPctStr:    targetPctStr,
			DriftStr:        driftStr,
			CurrentValueStr: invFormatMoneyDec(row.value, ccy),
			SuggestedStr:    suggestedStr,
			PostPctStr:      postPctStr,
		})
	}
	return view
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

func dashRebalanceFormValue(r *http.Request, key string) string {
	if v := strings.TrimSpace(r.PostForm.Get(key)); v != "" {
		return v
	}
	return strings.TrimSpace(r.URL.Query().Get(key))
}

func dashRebalanceRequestParams(r *http.Request, now time.Time) (string, time.Time, string, error) {
	currency := invParseCurrency(dashRebalanceFormValue(r, "currency"))
	asOfRaw := dashRebalanceFormValue(r, "as_of")
	asOf, err := parseAsOfDateAt(asOfRaw, now)
	if err != nil {
		return currency, time.Time{}, asOfRaw, err
	}
	return currency, asOf, asOfRaw, nil
}

func dashHandleRebalanceTargets(s *Server, mgr *db.DBManager, w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeJSONDetail(w, http.StatusBadRequest, err.Error())
		return
	}
	currency, asOf, asOfRaw, err := dashRebalanceRequestParams(r, s.nowTime())
	if err != nil {
		writeJSONDetail(w, http.StatusBadRequest, err.Error())
		return
	}
	lang := LangFromContext(r.Context())
	tr := s.Translator()
	state := dashRebalanceState{
		TargetsOverride: true,
		InvestmentsRaw:  dashRebalanceFormValue(r, "investments_pct"),
		BondsRaw:        dashRebalanceFormValue(r, "bonds_pct"),
		CashRaw:         dashRebalanceFormValue(r, "cash_pct"),
	}
	rawValues := []string{state.InvestmentsRaw, state.BondsRaw, state.CashRaw}
	parsed := [3]decimal.Decimal{}
	parseFailed := false
	for i, raw := range rawValues {
		d, err := decimal.NewFromString(raw)
		if err != nil {
			parseFailed = true
			break
		}
		parsed[i] = d
	}
	status := http.StatusOK
	switch {
	case parseFailed:
		state.HasError = true
		state.ErrorMsg = tr.Translate(lang, "dashboard.rebalance_error_invalid")
		status = http.StatusUnprocessableEntity
	case parsed[0].IsNegative() || parsed[1].IsNegative() || parsed[2].IsNegative():
		state.HasError = true
		state.ErrorMsg = tr.Translate(lang, "dashboard.rebalance_error_negative")
		status = http.StatusUnprocessableEntity
	default:
		sum := parsed[0].Add(parsed[1]).Add(parsed[2])
		if !sum.Equal(decimal.NewFromInt(100)) {
			state.HasError = true
			state.ErrorMsg = tr.Translate(lang, "dashboard.rebalance_error_sum", "sum", sum.String())
			status = http.StatusUnprocessableEntity
		} else {
			update := db.TargetAllocationUpdate{
				InvestmentsPct: parsed[0],
				BondsPct:       parsed[1],
				CashPct:        parsed[2],
			}
			if err := ensureSettingsTable(r, mgr); err != nil {
				writeJSONDetail(w, http.StatusInternalServerError, err.Error())
				return
			}
			if mgr != nil {
				if err := mgr.WithQueries(func(q *sqlcdb.Queries) error {
					_, err := db.SaveTargetAllocationSettings(r.Context(), q, update)
					return err
				}); err != nil {
					writeJSONDetail(w, http.StatusUnprocessableEntity, err.Error())
					return
				}
				mgr.NotifyWrite()
			}
			state.TargetsOverride = false
			state.Saved = true
		}
	}
	data, err := dashDashboardData(s, mgr, r, currency, asOf, asOfRaw, state)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.RenderPageOrPartial(w, r, "dashboard", "rebalance_panel", data, status)
}

func dashHandleRebalancePreview(s *Server, mgr *db.DBManager, w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeJSONDetail(w, http.StatusBadRequest, err.Error())
		return
	}
	currency, asOf, asOfRaw, err := dashRebalanceRequestParams(r, s.nowTime())
	if err != nil {
		writeJSONDetail(w, http.StatusBadRequest, err.Error())
		return
	}
	state := dashRebalanceState{NewCashRaw: dashRebalanceFormValue(r, "new_cash")}
	data, err := dashDashboardData(s, mgr, r, currency, asOf, asOfRaw, state)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	status := http.StatusOK
	if view, ok := data["Dashboard"].(dashDashboardView); ok && view.Rebalance.HasError {
		status = http.StatusUnprocessableEntity
	}
	s.RenderPageOrPartial(w, r, "dashboard", "rebalance_panel", data, status)
}

// --- handlers ---------------------------------------------------------------

func dashHandleOverview(s *Server, mgr *db.DBManager, w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	currency := invParseCurrency(q.Get("currency"))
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
	currency := invParseCurrency(q.Get("currency"))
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
			Time: pt.Date.Format("2006-01-02"), Total: total, CostBasis: cost,
			Cash: cash, Investments: inv, Bonds: bonds, TwrPct: twrPct,
		})
	}
	writeJSON(w, http.StatusOK, dashHistoryPayload{
		Currency: currency, AsOf: asOf.Format("2006-01-02"),
		CPIMonthly: cpiMonthly, Series: series,
	})
}
