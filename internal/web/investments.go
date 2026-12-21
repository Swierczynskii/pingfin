// Investments web routes (port of web/investments_routes.py): GET
// /investments (full page or HTMX workspace partial), GET
// /investments/performance.json, and GET
// /investments/positions/{instrument_id}. All money/percent formatting
// follows the Python format_* helpers in investments_routes.py and is
// precomputed into view structs because the shared template FuncMap
// (templates.go) is fixed.
package web

import (
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db"
	"pingfin/internal/money"
	"pingfin/internal/portfolio"
)

var invReportingCurrencies = []string{"PLN", "USD"}

// RegisterInvestmentsRoutes registers the Investments page templates and
// routes on s, reading through mgr on every request.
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
		invHandleBenchmarksJSON(mgr, w, r)
	})
	s.HandleFunc("GET /investments/positions/{instrument_id}/chart.json", func(w http.ResponseWriter, r *http.Request) {
		invHandlePositionChartJSON(s, mgr, w, r)
	})
	s.HandleFunc("GET /investments/positions/{instrument_id}", func(w http.ResponseWriter, r *http.Request) {
		invHandlePositionDetail(s, mgr, w, r)
	})
}

// --- query parsing (investments_routes.py parity) -------------------------

func invParseCurrency(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "USD") {
		return "USD"
	}
	return "PLN"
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

// invParseAccountID parses account_id; ok=false means a 400 was due
// (non-numeric input). Empty / non-positive values yield nil.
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

// parseAsOfDate parses as_of (YYYY-MM-DD); empty means today (UTC midnight).
func parseAsOfDate(raw string) (time.Time, error) {
	return parseAsOfDateAt(raw, time.Now())
}

func parseAsOfDateAt(raw string, now time.Time) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC), nil
	}
	t, err := time.Parse("2006-01-02", trimmed)
	if err != nil {
		// Message is the Python HTTP detail verbatim (incl. punctuation).
		msg := fmt.Sprintf("Invalid as_of date '%s'. Use YYYY-MM-DD.", raw)
		return time.Time{}, errors.New(msg)
	}
	return t, nil
}

// invBuildQueryString mirrors _build_query_string (insertion order kept).
func invBuildQueryString(currency string, accountID *int64, taxWrapper, groupBy, asOfRaw string) string {
	var b strings.Builder
	b.WriteString("currency=")
	b.WriteString(url.QueryEscape(currency))
	b.WriteString("&group_by=")
	b.WriteString(url.QueryEscape(groupBy))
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

func invPerformanceURL(currency string, accountID *int64, taxWrapper, asOfRaw string) string {
	var b strings.Builder
	b.WriteString("/investments/performance.json?currency=")
	b.WriteString(url.QueryEscape(currency))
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

// --- formatting helpers (investments_routes.py parity) ---------------------

func invFormatMoney(value *decimal.Decimal, currency string) string {
	if value == nil {
		return "—"
	}
	q := money.RoundHalfUp(*value, 2)
	if q.IsZero() {
		q = decimal.Zero
	}
	sign := ""
	absVal := q
	if q.IsNegative() {
		sign = "-"
		absVal = q.Neg()
	}
	whole, frac, _ := strings.Cut(absVal.StringFixed(2), ".")
	// Stack-buffer assembly (pin-9293): replaces the O(k^2) prepend
	// loop + strings.Join + Sprintf (several allocs per call on hot
	// overview/detail renders) with one append-built string; the
	// backing array only escapes to the heap for absurd digit counts.
	var buf [48]byte
	out := buf[:0]
	if sign != "" {
		out = append(out, sign...)
	}
	out = appendGroupedThousands(out, whole)
	out = append(out, '.')
	out = append(out, frac...)
	out = append(out, ' ')
	out = append(out, currency...)
	return string(out)
}

// appendGroupedThousands appends digits with single-space thousands
// separators ("1234567" -> "1 234 567"), left-to-right with no
// intermediate slice of groups.
func appendGroupedThousands(dst []byte, digits string) []byte {
	n := len(digits)
	if n <= 3 {
		return append(dst, digits...)
	}
	first := n % 3
	if first == 0 {
		first = 3
	}
	dst = append(dst, digits[:first]...)
	for i := first; i < n; i += 3 {
		dst = append(dst, ' ')
		dst = append(dst, digits[i:i+3]...)
	}
	return dst
}

// invFormatMoneyDec formats a non-nil amount in currency.
func invFormatMoneyDec(v decimal.Decimal, currency string) string {
	return invFormatMoney(&v, currency)
}

func invFormatSignedMoney(value *decimal.Decimal, currency string) string {
	if value == nil {
		return "—"
	}
	q := money.RoundHalfUp(*value, 2)
	if q.GreaterThan(decimal.Zero) {
		return "+" + invFormatMoney(value, currency)
	}
	return invFormatMoney(value, currency)
}

func invFormatSignedMoneyDec(v decimal.Decimal, currency string) string {
	return invFormatSignedMoney(&v, currency)
}

func invFormatQty(v decimal.Decimal) string {
	q := money.RoundHalfUp(v, 8)
	if q.IsZero() {
		q = decimal.Zero
	}
	text := q.StringFixed(8)
	whole, frac, _ := strings.Cut(text, ".")
	trimmed := strings.TrimRight(frac, "0")
	if trimmed == "" {
		return whole
	}
	return whole + "." + trimmed
}

func invFormatPct(value *decimal.Decimal, signed bool) string {
	if value == nil {
		return "—"
	}
	return invFormatPctDec(*value, signed)
}

func invFormatPctDec(v decimal.Decimal, signed bool) string {
	q := money.RoundHalfUp(v, 2)
	if q.IsZero() {
		q = decimal.Zero
	}
	prefix := ""
	if signed && q.GreaterThan(decimal.Zero) {
		prefix = "+"
	}
	return prefix + q.StringFixed(2) + "%"
}

func invFormatRatePct(rate *decimal.Decimal, signed bool) string {
	if rate == nil {
		return "—"
	}
	return invFormatPctDec(rate.Mul(decimal.NewFromInt(100)), signed)
}

func invDeltaClass(value *decimal.Decimal) string {
	if value == nil || value.IsZero() {
		return ""
	}
	if value.GreaterThan(decimal.Zero) {
		return "delta-gain"
	}
	return "delta-loss"
}

func invDeltaClassDec(v decimal.Decimal) string { return invDeltaClass(&v) }

func invDateStr(t *time.Time) string {
	if t == nil {
		return "—"
	}
	return t.Format("2006-01-02")
}

func invIsExemptWrapper(w string) bool { return w == "IKE" || w == "IKZE" }

// --- view models ------------------------------------------------------------

type invWrapperView struct {
	Name     string
	IsExempt bool
}

type invPositionRowView struct {
	PositionHref     template.URL
	InstrumentID     int64
	Ticker           string
	Name             string
	ExchangeMIC      string
	TaxWrappers      []invWrapperView
	QuantityStr      string
	AvgUnitCostStr   string
	UnitPriceStr     string
	PriceSource      string
	PriceBadgeClass  string
	IsLive           bool
	QuotedAtStr      string
	PrevCloseMicros  *int64
	CostBasisStr     string
	MarketValueStr   string
	UnrealizedStr    string
	UnrealizedPctStr string
	UnrealizedDelta  string
	DividendsStr     string
	FeesStr          string
	WeightStr        string
	TickerSort       string
	WrapperSort      string
	QuantitySort     string
	AvgUnitCostSort  string
	UnitPriceSort    string
	CostBasisSort    string
	MarketValueSort  string
	UnrealizedSort   string
	DividendsSort    string
	FeesSort         string
	WeightSort       string
}

type invTableView struct {
	Rows                  []invPositionRowView
	FilterQS              string
	FooterCostStr         string
	FooterValueStr        string
	FooterUnrealizedStr   string
	FooterUnrealizedDelta string
	FooterDividendsStr    string
	FooterFeesStr         string
	FooterWeightStr       string
}

type invAccountOptionView struct {
	ID         int64
	Name       string
	TaxWrapper string
	Selected   bool
}

type invSummaryView struct {
	TotalValueStr          string
	CostBasisStr           string
	UnrealizedStr          string
	UnrealizedDelta        string
	UnrealizedPctStr       string
	UnrealizedPctSignedStr string
	HasUnrealizedPct       bool
	RealizedStr            string
	RealizedDelta          string
	DividendsStr           string
	DividendsDelta         string
	FeesStr                string
	TotalReturnStr         string
	TotalReturnDelta       string
	XirrStr                string
	XirrDelta              string
	CagrStr                string
	CagrDelta              string
	TwrStr                 string
	TwrDelta               string
	OpenPositionsCount     int
}

func invSummaryViewFrom(s portfolio.PortfolioSummary, ccy string) invSummaryView {
	return invSummaryView{
		TotalValueStr:          invFormatMoneyDec(s.TotalValue, ccy),
		CostBasisStr:           invFormatMoneyDec(s.CostBasis, ccy),
		UnrealizedStr:          invFormatSignedMoneyDec(s.UnrealizedGain, ccy),
		UnrealizedDelta:        invDeltaClassDec(s.UnrealizedGain),
		UnrealizedPctStr:       invFormatPct(s.UnrealizedGainPct, false),
		UnrealizedPctSignedStr: invFormatPct(s.UnrealizedGainPct, true),
		HasUnrealizedPct:       s.UnrealizedGainPct != nil,
		RealizedStr:            invFormatSignedMoneyDec(s.RealizedGain, ccy),
		RealizedDelta:          invDeltaClassDec(s.RealizedGain),
		DividendsStr:           invFormatMoneyDec(s.DividendsNet, ccy),
		DividendsDelta:         invDeltaClassDec(s.DividendsNet),
		FeesStr:                invFormatMoneyDec(s.Fees, ccy),
		TotalReturnStr:         invFormatSignedMoneyDec(s.TotalReturn, ccy),
		TotalReturnDelta:       invDeltaClassDec(s.TotalReturn),
		XirrStr:                invFormatRatePct(s.XIRR, true),
		XirrDelta:              invDeltaClass(s.XIRR),
		CagrStr:                invFormatRatePct(s.CAGR, true),
		CagrDelta:              invDeltaClass(s.CAGR),
		TwrStr:                 invFormatRatePct(s.TWR, true),
		TwrDelta:               invDeltaClass(s.TWR),
		OpenPositionsCount:     s.OpenPositionsCount,
	}
}

func invPositionRowViewFrom(p portfolio.PositionRow, ccy string, filterQS string) invPositionRowView {
	wrappers := make([]invWrapperView, 0, len(p.TaxWrappers))
	for _, w := range p.TaxWrappers {
		wrappers = append(wrappers, invWrapperView{Name: w, IsExempt: invIsExemptWrapper(w)})
	}
	badge := ""
	if p.IsManualPrice {
		badge = "badge-manual"
	} else if p.PriceSource == portfolio.PriceSourceCost {
		badge = "badge-warning"
	}
	unitPrice := "—"
	unitPriceSort := ""
	if p.UnitPrice != nil {
		unitPrice = invFormatMoney(p.UnitPrice, ccy)
		unitPriceSort = p.UnitPrice.String()
	}
	quotedAtStr := ""
	if p.QuotedAt != nil {
		quotedAtStr = p.QuotedAt.UTC().Format(time.RFC3339)
	}
	return invPositionRowView{
		// Full position URL as template.URL: a plain string interpolated
		// after "?" in href is URL-escaped wholesale (%3d/%26) by
		// html/template, breaking the query string (pin-7tux parity fix).
		PositionHref:     template.URL(fmt.Sprintf("/investments/positions/%d?%s", p.InstrumentID, filterQS)),
		InstrumentID:     p.InstrumentID,
		Ticker:           p.Ticker,
		Name:             p.Name,
		ExchangeMIC:      p.ExchangeMIC,
		TaxWrappers:      wrappers,
		QuantityStr:      invFormatQty(p.Quantity),
		AvgUnitCostStr:   invFormatMoneyDec(p.AvgUnitCost, ccy),
		UnitPriceStr:     unitPrice,
		PriceSource:      string(p.PriceSource),
		PriceBadgeClass:  badge,
		IsLive:           p.IsLive,
		QuotedAtStr:      quotedAtStr,
		PrevCloseMicros:  p.PrevCloseMicros,
		CostBasisStr:     invFormatMoneyDec(p.CostBasis, ccy),
		MarketValueStr:   invFormatMoneyDec(p.MarketValue, ccy),
		UnrealizedStr:    invFormatSignedMoneyDec(p.UnrealizedGain, ccy),
		UnrealizedPctStr: invFormatPct(p.UnrealizedGainPct, true),
		UnrealizedDelta:  invDeltaClassDec(p.UnrealizedGain),
		DividendsStr:     invFormatMoneyDec(p.DividendsNet, ccy),
		FeesStr:          invFormatMoneyDec(p.Fees, ccy),
		WeightStr:        invFormatPctDec(p.WeightPct, false),
		TickerSort:       strings.ToLower(p.Ticker),
		WrapperSort:      strings.ToLower(strings.Join(p.TaxWrappers, " ")),
		QuantitySort:     p.Quantity.String(),
		AvgUnitCostSort:  p.AvgUnitCost.String(),
		UnitPriceSort:    unitPriceSort,
		CostBasisSort:    p.CostBasis.String(),
		MarketValueSort:  p.MarketValue.String(),
		UnrealizedSort:   p.UnrealizedGain.String(),
		DividendsSort:    p.DividendsNet.String(),
		FeesSort:         p.Fees.String(),
		WeightSort:       p.WeightPct.String(),
	}
}

func invTableViewFrom(rows []portfolio.PositionRow, ccy, filterQS string, footerCost, footerValue, footerUnr, footerDiv, footerFees, footerWeight decimal.Decimal) invTableView {
	views := make([]invPositionRowView, 0, len(rows))
	for _, p := range rows {
		views = append(views, invPositionRowViewFrom(p, ccy, filterQS))
	}
	return invTableView{
		Rows:                  views,
		FilterQS:              filterQS,
		FooterCostStr:         invFormatMoneyDec(footerCost, ccy),
		FooterValueStr:        invFormatMoneyDec(footerValue, ccy),
		FooterUnrealizedStr:   invFormatSignedMoneyDec(footerUnr, ccy),
		FooterUnrealizedDelta: invDeltaClassDec(footerUnr),
		FooterDividendsStr:    invFormatMoneyDec(footerDiv, ccy),
		FooterFeesStr:         invFormatMoneyDec(footerFees, ccy),
		FooterWeightStr:       invFormatPctDec(footerWeight, false),
	}
}

type invClosedPositionRowView struct {
	PositionHref       template.URL
	InstrumentID       int64
	Ticker             string
	Name               string
	ExchangeMIC        string
	TaxWrappers        []invWrapperView
	FirstBuyDateStr    string
	LastSellDateStr    string
	TotalBoughtCostStr string
	RealizedStr        string
	RealizedDelta      string
	DividendsStr       string
	FeesStr            string
	TotalReturnStr     string
	TotalReturnDelta   string
	TotalReturnPctStr  string
}

func invClosedPositionRowViewFrom(p portfolio.ClosedPositionSummary, ccy string, filterQS string) invClosedPositionRowView {
	wrappers := make([]invWrapperView, 0, len(p.TaxWrappers))
	for _, w := range p.TaxWrappers {
		wrappers = append(wrappers, invWrapperView{Name: w, IsExempt: invIsExemptWrapper(w)})
	}
	return invClosedPositionRowView{
		PositionHref:       template.URL(fmt.Sprintf("/investments/positions/%d?%s", p.InstrumentID, filterQS)),
		InstrumentID:       p.InstrumentID,
		Ticker:             p.Ticker,
		Name:               p.Name,
		ExchangeMIC:        p.ExchangeMIC,
		TaxWrappers:        wrappers,
		FirstBuyDateStr:    p.FirstBuyDate.Format("2006-01-02"),
		LastSellDateStr:    p.LastSellDate.Format("2006-01-02"),
		TotalBoughtCostStr: invFormatMoneyDec(p.TotalBoughtCost, ccy),
		RealizedStr:        invFormatSignedMoneyDec(p.RealizedPL, ccy),
		RealizedDelta:      invDeltaClassDec(p.RealizedPL),
		DividendsStr:       invFormatMoneyDec(p.NetDividends, ccy),
		FeesStr:            invFormatMoneyDec(p.Fees, ccy),
		TotalReturnStr:     invFormatSignedMoneyDec(p.TotalReturnAmount, ccy),
		TotalReturnDelta:   invDeltaClassDec(p.TotalReturnAmount),
		TotalReturnPctStr:  invFormatPct(p.TotalReturnPct, true),
	}
}

type invGroupView struct {
	Key                string
	Label              string
	Subtitle           string
	TaxWrapper         string
	HasTaxWrapper      bool
	TaxWrapperIsExempt bool
	PositionCount      int
	PositionCountLabel string
	MarketValueStr     string
	WeightStr          string
	UnrealizedStr      string
	UnrealizedPctStr   string
	HasUnrealizedPct   bool
	UnrealizedDelta    string
	Table              invTableView
}

func invAssetClassLabel(code string, tr *Translator, lang string) string {
	if tr == nil {
		return code
	}
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "EQUITY":
		return tr.Translate(lang, "investments.asset_class_equity")
	case "ETF":
		return tr.Translate(lang, "investments.asset_class_etf")
	case "BOND_ETF":
		return tr.Translate(lang, "investments.asset_class_bond_etf")
	case "REIT":
		return tr.Translate(lang, "investments.asset_class_reit")
	case "COMMODITY":
		return tr.Translate(lang, "investments.asset_class_commodity")
	case "OTHER":
		return tr.Translate(lang, "investments.asset_class_other")
	default:
		return code
	}
}

func invGroupPositionsLabel(count int, tr *Translator, lang string) string {
	if tr == nil {
		if count == 1 {
			return "1 position"
		}
		return fmt.Sprintf("%d positions", count)
	}
	if count == 1 {
		return tr.Translate(lang, "investments.group_positions_singular", "count", count)
	}
	if NormalizeLang(lang) == "pl" {
		mod10 := count % 10
		mod100 := count % 100
		if mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14) {
			return tr.Translate(lang, "investments.group_positions_few", "count", count)
		}
	}
	return tr.Translate(lang, "investments.group_positions_plural", "count", count)
}

type invReportView struct {
	AsOfDateStr          string
	ReportingCurrency    string
	AccountID            *int64
	HasAccountID         bool
	AccountIDValue       int64
	TaxWrapper           string
	GroupBy              string
	Summary              invSummaryView
	Accounts             []invAccountOptionView
	HasPositions         bool
	HasGroups            bool
	ClosedPositions      []invClosedPositionRowView
	HasClosedPositions   bool
	ClosedPositionsCount int
	Table                invTableView
	Groups               []invGroupView
	LatestPriceDateStr   string
	LatestFXDateStr      string
	HasMissingFX         bool
	MissingFXJoined      string
	QuoteFreshness       quoteFreshnessView
}

func invReportViewFrom(report *portfolio.PortfolioReport, filterQS string, tr *Translator, lang string) invReportView {
	ccy := string(report.ReportingCurrency)
	s := report.Summary
	var footerWeight decimal.Decimal
	if s.TotalValue.GreaterThan(decimal.Zero) {
		footerWeight = decimal.NewFromInt(100)
	}
	accounts := make([]invAccountOptionView, 0, len(report.Accounts))
	for _, a := range report.Accounts {
		sel := report.AccountID != nil && *report.AccountID == a.ID
		accounts = append(accounts, invAccountOptionView{ID: a.ID, Name: a.Name, TaxWrapper: a.TaxWrapper, Selected: sel})
	}
	groups := make([]invGroupView, 0, len(report.Groups))
	for _, g := range report.Groups {
		label := g.Label
		if report.GroupBy == portfolio.GroupByAssetClass {
			label = invAssetClassLabel(g.Label, tr, lang)
		}
		gv := invGroupView{
			Key:                g.Key,
			Label:              label,
			Subtitle:           g.Subtitle,
			PositionCount:      len(g.Positions),
			PositionCountLabel: invGroupPositionsLabel(len(g.Positions), tr, lang),
			MarketValueStr:     invFormatMoneyDec(g.MarketValue, ccy),
			WeightStr:          invFormatPctDec(g.WeightPct, false),
			UnrealizedStr:      invFormatSignedMoneyDec(g.UnrealizedGain, ccy),
			UnrealizedPctStr:   invFormatPct(g.UnrealizedGainPct, true),
			HasUnrealizedPct:   g.UnrealizedGainPct != nil,
			UnrealizedDelta:    invDeltaClassDec(g.UnrealizedGain),
			Table:              invTableViewFrom(g.Positions, ccy, filterQS, g.CostBasis, g.MarketValue, g.UnrealizedGain, g.DividendsNet, g.Fees, g.WeightPct),
		}
		if g.TaxWrapper != nil {
			gv.TaxWrapper = *g.TaxWrapper
			gv.HasTaxWrapper = true
			gv.TaxWrapperIsExempt = invIsExemptWrapper(*g.TaxWrapper)
		}
		groups = append(groups, gv)
	}
	var accountIDValue int64
	if report.AccountID != nil {
		accountIDValue = *report.AccountID
	}
	closedPositions := make([]invClosedPositionRowView, 0, len(report.ClosedPositions))
	for _, p := range report.ClosedPositions {
		closedPositions = append(closedPositions, invClosedPositionRowViewFrom(p, ccy, filterQS))
	}
	return invReportView{
		AsOfDateStr:          report.AsOfDate.Format("2006-01-02"),
		ReportingCurrency:    ccy,
		AccountID:            report.AccountID,
		HasAccountID:         report.AccountID != nil,
		AccountIDValue:       accountIDValue,
		TaxWrapper:           report.TaxWrapper,
		GroupBy:              string(report.GroupBy),
		Summary:              invSummaryViewFrom(s, ccy),
		Accounts:             accounts,
		HasPositions:         len(report.Positions) > 0,
		HasGroups:            len(report.Groups) > 0,
		ClosedPositions:      closedPositions,
		HasClosedPositions:   len(closedPositions) > 0,
		ClosedPositionsCount: len(closedPositions),
		Table:                invTableViewFrom(report.Positions, ccy, filterQS, s.CostBasis, s.TotalValue, s.UnrealizedGain, s.DividendsNet, s.Fees, footerWeight),
		Groups:               groups,
		LatestPriceDateStr:   invDateStr(report.LatestPriceDate),
		LatestFXDateStr:      invDateStr(report.LatestFXDate),
		HasMissingFX:         len(report.MissingFXCurrencies) > 0,
		MissingFXJoined:      strings.Join(report.MissingFXCurrencies, ", "),
	}
}

// --- position detail view models -------------------------------------------

type invLotView struct {
	TradeDateStr           string
	AccountName            string
	TaxWrapper             string
	IsExempt               bool
	OriginalQuantityStr    string
	RemainingQuantityStr   string
	UnitCostStr            string
	CostBasisStr           string
	MarketValueStr         string
	UnrealizedStr          string
	UnrealizedPctSignedStr string
	UnrealizedDelta        string
}

type invTxView struct {
	TradeDateStr   string
	AccountName    string
	TxType         string
	QuantityStr    string
	UnitPriceStr   string
	GrossStr       string
	FeeStr         string
	TaxStr         string
	ReportingStr   string
	ReportingDelta string
	Notes          string
}

type invDetailView struct {
	AsOfDateStr            string
	ReportingCurrency      string
	Ticker                 string
	Name                   string
	ExchangeMIC            string
	ISIN                   string
	HasISIN                bool
	AssetClass             string
	NativeCurrency         string
	PriceSource            string
	PriceBadgeClass        string
	IsLive                 bool
	QuotedAtStr            string
	PrevCloseMicros        *int64
	HasEffectivePrice      bool
	EffectivePriceStr      string
	EffectivePriceDateStr  string
	QuantityStr            string
	AvgUnitCostStr         string
	CostBasisStr           string
	MarketValueStr         string
	UnrealizedStr          string
	UnrealizedDelta        string
	UnrealizedPctSignedStr string
	RealizedStr            string
	RealizedDelta          string
	DividendsStr           string
	DividendsDelta         string
	FeesStr                string
	OpenLotsCount          int
	HasOpenLots            bool
	OpenLots               []invLotView
	TransactionsCount      int
	HasTransactions        bool
	Transactions           []invTxView
}

func invMoneyOrDashDec(v decimal.Decimal, currency string) string {
	if v.IsZero() {
		return "—"
	}
	return invFormatMoneyDec(v, currency)
}

func invDetailViewFrom(d *portfolio.PositionDetail) invDetailView {
	ccy := string(d.ReportingCurrency)
	view := invDetailView{
		AsOfDateStr:            d.AsOfDate.Format("2006-01-02"),
		ReportingCurrency:      ccy,
		Ticker:                 d.Ticker,
		Name:                   d.Name,
		ExchangeMIC:            d.ExchangeMIC,
		AssetClass:             d.AssetClass,
		NativeCurrency:         d.NativeCurrency,
		PriceSource:            string(d.PriceSource),
		QuantityStr:            invFormatQty(d.Quantity),
		AvgUnitCostStr:         invFormatMoneyDec(d.AvgUnitCost, ccy),
		CostBasisStr:           invFormatMoneyDec(d.CostBasis, ccy),
		MarketValueStr:         invFormatMoneyDec(d.MarketValue, ccy),
		UnrealizedStr:          invFormatSignedMoneyDec(d.UnrealizedGain, ccy),
		UnrealizedDelta:        invDeltaClassDec(d.UnrealizedGain),
		UnrealizedPctSignedStr: invFormatPct(d.UnrealizedGainPct, true),
		RealizedStr:            invFormatSignedMoneyDec(d.RealizedGain, ccy),
		RealizedDelta:          invDeltaClassDec(d.RealizedGain),
		DividendsStr:           invFormatMoneyDec(d.DividendsNet, ccy),
		DividendsDelta:         invDeltaClassDec(d.DividendsNet),
		FeesStr:                invFormatMoneyDec(d.Fees, ccy),
		OpenLotsCount:          len(d.OpenLots),
		HasOpenLots:            len(d.OpenLots) > 0,
		TransactionsCount:      len(d.Transactions),
		HasTransactions:        len(d.Transactions) > 0,
		OpenLots:               []invLotView{},
		Transactions:           []invTxView{},
	}
	if d.ISIN != nil && *d.ISIN != "" {
		view.ISIN = *d.ISIN
		view.HasISIN = true
	}
	if d.EffectivePrice != nil {
		view.HasEffectivePrice = true
		view.EffectivePriceStr = invFormatMoneyDec(d.EffectivePrice.Price, d.EffectivePrice.Currency)
		view.EffectivePriceDateStr = d.EffectivePrice.PriceDate.Format("2006-01-02")
		view.IsLive = d.EffectivePrice.IsLive
		view.PrevCloseMicros = d.EffectivePrice.PrevCloseMicros
		if d.EffectivePrice.QuotedAt != nil {
			view.QuotedAtStr = d.EffectivePrice.QuotedAt.UTC().Format(time.RFC3339)
		}
		if d.EffectivePrice.IsManual {
			view.PriceBadgeClass = "badge-manual"
		}
	}
	if view.PriceBadgeClass == "" && d.PriceSource == portfolio.PriceSourceCost {
		view.PriceBadgeClass = "badge-warning"
	}
	for _, lot := range d.OpenLots {
		view.OpenLots = append(view.OpenLots, invLotView{
			TradeDateStr:           lot.TradeDate.Format("2006-01-02"),
			AccountName:            lot.AccountName,
			TaxWrapper:             lot.TaxWrapper,
			IsExempt:               invIsExemptWrapper(lot.TaxWrapper),
			OriginalQuantityStr:    invFormatQty(lot.OriginalQuantity),
			RemainingQuantityStr:   invFormatQty(lot.RemainingQuantity),
			UnitCostStr:            invFormatMoneyDec(lot.UnitCost, ccy),
			CostBasisStr:           invFormatMoneyDec(lot.CostBasis, ccy),
			MarketValueStr:         invFormatMoneyDec(lot.MarketValue, ccy),
			UnrealizedStr:          invFormatSignedMoneyDec(lot.UnrealizedGain, ccy),
			UnrealizedPctSignedStr: invFormatPct(lot.UnrealizedGainPct, true),
			UnrealizedDelta:        invDeltaClassDec(lot.UnrealizedGain),
		})
	}
	for _, tx := range d.Transactions {
		qty := "—"
		if !tx.Quantity.IsZero() {
			qty = invFormatQty(tx.Quantity)
		}
		view.Transactions = append(view.Transactions, invTxView{
			TradeDateStr:   tx.TradeDate.Format("2006-01-02"),
			AccountName:    tx.AccountName,
			TxType:         tx.TxType,
			QuantityStr:    qty,
			UnitPriceStr:   invMoneyOrDashDec(tx.UnitPrice, tx.Currency),
			GrossStr:       invMoneyOrDashDec(tx.GrossAmount, tx.Currency),
			FeeStr:         invMoneyOrDashDec(tx.Fee, tx.Currency),
			TaxStr:         invMoneyOrDashDec(tx.Tax, tx.Currency),
			ReportingStr:   invFormatSignedMoneyDec(tx.ReportingAmount, ccy),
			ReportingDelta: invDeltaClassDec(tx.ReportingAmount),
			Notes:          tx.Notes,
		})
	}
	return view
}

type invLimitRowView struct {
	Wrapper        string
	Label          string
	SubLabel       string
	ContributedStr string
	LimitStr       string
	RemainingStr   string
	PercentStr     string
	BarStyle       template.CSS
	PercentNow     string
	IsOver         bool
}

type invLimitsView struct {
	Year int
	Rows []invLimitRowView
}

func invLimitRowViewFrom(status portfolio.ContributionLimitStatus, mode portfolio.IKZELimitMode, tr *Translator, lang string) invLimitRowView {
	width := decimal.Zero
	if status.PercentUsed.GreaterThan(decimal.Zero) {
		width = status.PercentUsed
	}
	if status.OverLimit || width.GreaterThan(decimal.NewFromInt(100)) {
		width = decimal.NewFromInt(100)
	}
	widthFloat, _ := width.Float64()
	remaining := status.Remaining
	if remaining.IsNegative() {
		remaining = decimal.Zero
	}
	row := invLimitRowView{
		Wrapper:        status.Wrapper,
		Label:          status.Wrapper,
		ContributedStr: invFormatMoneyDec(status.Contributed, "PLN"),
		LimitStr:       invFormatMoneyDec(status.Limit, "PLN"),
		RemainingStr:   invFormatMoneyDec(remaining, "PLN"),
		PercentStr:     invFormatPctDec(status.PercentUsed, false),
		BarStyle:       template.CSS(fmt.Sprintf("width: %.2f%%;", widthFloat)),
		PercentNow:     fmt.Sprintf("%d", int(widthFloat)),
		IsOver:         status.OverLimit,
	}
	if status.Wrapper == "IKZE" {
		if mode == portfolio.IKZELimitModeJDG {
			row.SubLabel = tr.Translate(lang, "investments.limits_mode_jdg")
		} else {
			row.SubLabel = tr.Translate(lang, "investments.limits_mode_standard")
		}
	}
	return row
}

func invLimitsViewFrom(limits *portfolio.ContributionLimits, tr *Translator, lang string) *invLimitsView {
	if limits == nil || !limits.Visible() {
		return nil
	}
	view := &invLimitsView{Year: limits.Year}
	if limits.HasIKE {
		view.Rows = append(view.Rows, invLimitRowViewFrom(limits.IKE, limits.IKZEMode, tr, lang))
	}
	if limits.HasIKZE {
		view.Rows = append(view.Rows, invLimitRowViewFrom(limits.IKZE, limits.IKZEMode, tr, lang))
	}
	if len(view.Rows) == 0 {
		return nil
	}
	return view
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

// --- handlers ----------------------------------------------------------------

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
		currency:   invParseCurrency(q.Get("currency")),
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
	reportView := invReportViewFrom(report, filterQS, s.Translator(), lang)
	reportView.QuoteFreshness = buildQuoteFreshnessView(report, f.asOf, s.nowTime(), report.LatestPriceDate, s.Translator(), lang, settings.LiveQuotesEnabled, r.URL.RequestURI(), "#investments-workspace")
	data := map[string]any{
		"Title":               "PingFin — Investments",
		"ActiveNav":           "investments",
		"Report":              reportView,
		"MonthlyReturns":      invMonthlyReturnsViewFrom(entry.series),
		"Limits":              invLimitsViewFrom(limits, s.Translator(), lang),
		"AsOfRaw":             strings.TrimSpace(f.asOfRaw),
		"PerformanceURL":      invPerformanceURL(f.currency, f.accountID, f.taxWrapper, f.asOfRaw),
		"FilterQS":            filterQS,
		"ReportingCurrencies": invReportingCurrencies,
		"TaxWrappersList":     db.TaxWrappers,
	}
	s.RenderPageOrPartial(w, r, "investments", "content_workspace", data, http.StatusOK)
}

type invBenchmarkOptionJSON struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Ticker string `json:"ticker"`
}

type invBenchmarksPayload struct {
	Benchmarks []invBenchmarkOptionJSON `json:"benchmarks"`
}

func invHandleBenchmarksJSON(mgr *db.DBManager, w http.ResponseWriter, r *http.Request) {
	if mgr == nil {
		writeJSONDetail(w, http.StatusInternalServerError, "database manager is not configured")
		return
	}
	options, err := portfolio.ListBenchmarkOptions(r.Context(), mgr.ReadQueries())
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	items := make([]invBenchmarkOptionJSON, 0, len(options))
	for _, opt := range options {
		items = append(items, invBenchmarkOptionJSON{
			Key:    opt.Key,
			Label:  opt.Label,
			Ticker: opt.Ticker,
		})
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
			Time:      pt.Date.Format("2006-01-02"),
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
			Time:  bp.Date.Format("2006-01-02"),
			Value: val,
		})
	}
	writeJSON(w, http.StatusOK, invPerformancePayload{
		Currency:        f.currency,
		AsOf:            f.asOf.Format("2006-01-02"),
		Benchmark:       resolvedBenchmark,
		Series:          series,
		BenchmarkSeries: benchmarkSeries,
	})
}

func invPositionChartURL(instrumentID int64, currency string, accountID *int64, taxWrapper, asOfRaw string) string {
	var b strings.Builder
	b.WriteString("/investments/positions/")
	b.WriteString(strconv.FormatInt(instrumentID, 10))
	b.WriteString("/chart.json?currency=")
	b.WriteString(url.QueryEscape(currency))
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
		"Title":        "PingFin — " + detailObj.Ticker,
		"ActiveNav":    "investments",
		"Detail":       invDetailViewFrom(detailObj),
		"Fundamentals": fundamentals,
		"BackURL":      "/investments?" + backQS,
		"ChartURL":     invPositionChartURL(instrumentID, f.currency, f.accountID, f.taxWrapper, f.asOfRaw),
	}
	s.RenderPageOrPartial(w, r, "investments_position_detail", "", data, http.StatusOK)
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
			Time:  pt.Date.Format("2006-01-02"),
			Value: val,
		})
	}
	markers := make([]invPositionMarkerJSON, 0, len(chartData.Markers))
	for _, m := range chartData.Markers {
		priceVal, _ := m.Price.Float64()
		markers = append(markers, invPositionMarkerJSON{
			Time:     m.Date.Format("2006-01-02"),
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
		AsOf:         chartData.AsOfDate.Format("2006-01-02"),
		Prices:       prices,
		Markers:      markers,
		AvgCost:      avgCost,
	})
}

type invReturnCellView struct {
	Label    string
	Class    string
	HasValue bool
}

type invYearlyReturnsRowView struct {
	Year   int
	Months [12]invReturnCellView
	YTD    invReturnCellView
}

type invMonthlyReturnsView struct {
	HasRows bool
	Rows    []invYearlyReturnsRowView
}

func invReturnCellClass(v *decimal.Decimal) string {
	if v == nil {
		return "heatmap-cell--empty"
	}
	q := money.RoundHalfUp(*v, 2)
	if q.IsZero() {
		return "heatmap-cell--flat"
	}
	if q.GreaterThan(decimal.Zero) {
		switch {
		case q.GreaterThanOrEqual(decimal.NewFromInt(5)):
			return "heatmap-cell--pos-3"
		case q.GreaterThanOrEqual(decimal.NewFromInt(2)):
			return "heatmap-cell--pos-2"
		default:
			return "heatmap-cell--pos-1"
		}
	}
	abs := q.Abs()
	switch {
	case abs.GreaterThanOrEqual(decimal.NewFromInt(5)):
		return "heatmap-cell--neg-3"
	case abs.GreaterThanOrEqual(decimal.NewFromInt(2)):
		return "heatmap-cell--neg-2"
	default:
		return "heatmap-cell--neg-1"
	}
}

func invReturnCellViewFrom(v *decimal.Decimal) invReturnCellView {
	if v == nil {
		return invReturnCellView{
			Label: "—",
			Class: "heatmap-cell--empty",
		}
	}
	return invReturnCellView{
		Label:    invFormatPct(v, true),
		Class:    invReturnCellClass(v),
		HasValue: true,
	}
}

func invMonthlyReturnsViewFrom(series []portfolio.PerformancePoint) invMonthlyReturnsView {
	rows := portfolio.ComputeMonthlyReturns(series)
	if len(rows) == 0 {
		return invMonthlyReturnsView{}
	}
	out := make([]invYearlyReturnsRowView, len(rows))
	for i, r := range rows {
		var months [12]invReturnCellView
		for m := range 12 {
			months[m] = invReturnCellViewFrom(r.Months[m])
		}
		out[i] = invYearlyReturnsRowView{
			Year:   r.Year,
			Months: months,
			YTD:    invReturnCellViewFrom(r.YTD),
		}
	}
	return invMonthlyReturnsView{
		HasRows: true,
		Rows:    out,
	}
}
