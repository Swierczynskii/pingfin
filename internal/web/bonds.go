// Go web Bonds views and bond CRUD mutations (port of
// the Python prototype's web/bonds_routes.py): read-only overview/detail with chart
// JSON series, plus purchase/redemption/CPI mutations. All mutations are
// protected by the server middleware stack (SameOrigin CSRF + ETL
// write-guard). Templates are embedded here and registered via ParsePage
// (see templates.go) to avoid clobbering other pages' extra FS.
package web

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	bondsPkg "pingfin/internal/bonds"
	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
)

var (
	bondsValidSeries          = map[string]bool{"EDO": true, "TOS": true, "OTS": true}
	bondsValidWrappers        = map[string]bool{"STANDARD": true, "IKE": true, "IKZE": true, "OKI": true}
	bondsValidRedemptionTypes = map[string]bool{"EARLY": true, "MATURITY": true}
	bondsYearMonthRegexp      = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])$`)
	bondsDateLayout           = "2006-01-02"
)

// bondsFormValues is a form map with Python dict.get-style helpers for templates.
type bondsFormValues map[string]string

// Get returns the value for key or "".
func (f bondsFormValues) Get(key string) string { return f[key] }

// Or returns the value for key if present, else def (Python dict.get parity).
func (f bondsFormValues) Or(key, def string) string {
	if v, ok := f[key]; ok {
		return v
	}
	return def
}

// bondRowView pairs a persisted lot with its valuation and preformatted amounts.
type bondRowView struct {
	Lot             bondsPkg.BondLot
	Valuation       bondsPkg.BondValuation
	CostBasisFmt    string
	GrossValueFmt   string
	NetValueFmt     string
	NetProfitFmt    string
	NetProfitClass  string
	FirstRateFmt    string
	MarginFmt       string
	MissingMonths   string
	LotSelected     bool
	PurchaseDateFmt string
}

type bondRedemptionRowView struct {
	LotID        int64
	EmissionCode string
	SeriesType   bondsPkg.SeriesType
	Redemption   bondsPkg.BondRedemption
	PayoutFmt    string
	DateFmt      string
}

// bondSeriesSummaryView aggregates every lot of one series type for the
// /bonds overview (pin-kvja). Money fields sum the same per-lot valuation
// fields bondsCollectRows sums into the hero/footer totals, over all lots
// of the series: fully redeemed lots value at zero, so they contribute
// nothing, while matured-but-not-redeemed and CPI-missing lots (remaining
// quantity > 0) still count. ActiveLots/RemainingQuantity count only lots
// with RemainingQuantity > 0. WeightPctFmt is the series early-redemption
// net value as a share of the portfolio total net value ("—" when the
// total is not positive).
type bondSeriesSummaryView struct {
	Series            string
	LabelKey          string
	TransactionsURL   string
	ActiveLots        int
	RemainingQuantity int64
	CostBasisMinor    int64
	GrossMinor        int64
	NetMinor          int64
	NetProfitMinor    int64
	CostBasisFmt      string
	GrossFmt          string
	NetFmt            string
	NetProfitFmt      string
	NetProfitClass    string
	ReturnPctFmt      string
	WeightPctFmt      string
	SeriesSort        string
	ReturnPctSort     string
	WeightPctSort     string
}

// bondsFormatWeightPct formats part/total as an unsigned percentage with
// the Polish decimal comma, or "—" when total is not positive.
func bondsFormatWeightPct(partMinor, totalMinor int64) string {
	if totalMinor <= 0 {
		return "—"
	}
	pct := decimal.NewFromInt(partMinor).Mul(decimal.NewFromInt(100)).Div(decimal.NewFromInt(totalMinor))
	pct = money.RoundHalfUp(pct, 2)
	return strings.Replace(pct.StringFixed(2), ".", ",", 1) + "%"
}

// bondsSeriesOrder is the canonical row order on the /bonds overview.
var bondsSeriesOrder = []struct {
	Series   string
	LabelKey string
}{
	{"EDO", "bonds.series_edo"},
	{"TOS", "bonds.series_tos"},
	{"OTS", "bonds.series_ots"},
}

// bondsSeriesSummaries aggregates collected lot rows by series type,
// creating a row only for series that have at least one lot.
func bondsSeriesSummaries(rows []bondRowView, asOf string, totalNetMinor int64) []bondSeriesSummaryView {
	bySeries := map[string]*bondSeriesSummaryView{}
	for _, row := range rows {
		series := string(row.Lot.SeriesType)
		sum, ok := bySeries[series]
		if !ok {
			sum = &bondSeriesSummaryView{Series: series}
			bySeries[series] = sum
		}
		if row.Valuation.RemainingQuantity > 0 {
			sum.ActiveLots++
			sum.RemainingQuantity += row.Valuation.RemainingQuantity
		}
		sum.CostBasisMinor += row.Valuation.CostBasisMinor
		sum.GrossMinor += row.Valuation.GrossValueMinor
		sum.NetMinor += row.Valuation.EarlyRedemptionNetValueMinor
	}
	finalize := func(sum *bondSeriesSummaryView) bondSeriesSummaryView {
		sum.TransactionsURL = "/transactions/bonds?series=" + sum.Series + "&as_of=" + asOf
		sum.NetProfitMinor = sum.NetMinor - sum.CostBasisMinor
		sum.CostBasisFmt = bondsFormatPln(sum.CostBasisMinor)
		sum.GrossFmt = bondsFormatPln(sum.GrossMinor)
		sum.NetFmt = bondsFormatPln(sum.NetMinor)
		sum.NetProfitFmt = bondsFormatSignedPln(sum.NetProfitMinor)
		sum.NetProfitClass = bondsProfitClass(sum.NetProfitMinor)
		sum.ReturnPctFmt = bondsFormatSignedReturnPct(sum.NetProfitMinor, sum.CostBasisMinor)
		sum.WeightPctFmt = bondsFormatWeightPct(sum.NetMinor, totalNetMinor)
		sum.SeriesSort = strings.ToLower(sum.Series)
		if sum.CostBasisMinor > 0 {
			pct := decimal.NewFromInt(sum.NetProfitMinor).Mul(decimal.NewFromInt(100)).Div(decimal.NewFromInt(sum.CostBasisMinor))
			sum.ReturnPctSort = pct.String()
		}
		if totalNetMinor > 0 {
			pct := decimal.NewFromInt(sum.NetMinor).Mul(decimal.NewFromInt(100)).Div(decimal.NewFromInt(totalNetMinor))
			sum.WeightPctSort = pct.String()
		}
		return *sum
	}
	out := make([]bondSeriesSummaryView, 0, len(bySeries))
	for _, spec := range bondsSeriesOrder {
		if sum, ok := bySeries[spec.Series]; ok {
			sum.LabelKey = spec.LabelKey
			out = append(out, finalize(sum))
		}
	}
	// Defensive: an unrecognised stored series still gets a row (after the
	// canonical ones, sorted) instead of silently dropping from totals.
	if len(out) != len(bySeries) {
		extras := make([]string, 0)
		for series := range bySeries {
			if !bondsValidSeries[series] {
				extras = append(extras, series)
			}
		}
		sort.Strings(extras)
		for _, series := range extras {
			out = append(out, finalize(bySeries[series]))
		}
	}
	return out
}

type bondsCPIView struct {
	YearMonth string
	YoyBps    int64
	YoyFmt    string
	Notes     string
}

type bondsPeriodRowView struct {
	PeriodNo        int64
	StartDateFmt    string
	EndDateFmt      string
	ElapsedDays     int64
	PeriodDays      int64
	RateFmt         string
	RateSource      bondsPkg.RateSource
	RequiredYM      string
	HasRequiredYM   bool
	CpiYoyFmt       string
	MarginFmt       string
	StartingBaseFmt string
	AccruedFmt      string
	EndingBaseFmt   string
	Status          bondsPkg.PeriodStatus
}

// bondsValidationErrorf builds a form-validation error. Messages are
// verbatim Python parity, including trailing periods asserted by tests.
func bondsValidationErrorf(format string, args ...any) error {
	return fmt.Errorf(format, args...)
}

func bondsParseDecimal(raw, fieldName string) (decimal.Decimal, error) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), " ", "")
	cleaned = strings.ReplaceAll(cleaned, ",", ".")
	if cleaned == "" {
		return decimal.Zero, bondsValidationErrorf("%s is required.", fieldName)
	}
	v, err := decimal.NewFromString(cleaned)
	if err != nil {
		return decimal.Zero, bondsValidationErrorf("Invalid numeric value for %s: '%s'.", fieldName, raw)
	}
	return v, nil
}

func bondsParseScaled100(raw, fieldName string) (int64, error) {
	v, err := bondsParseDecimal(raw, fieldName)
	if err != nil {
		return 0, err
	}
	return money.DecimalToScaledInt(v, 100), nil
}

// bondsFormatPln formats integer grosze as `10 655,29 PLN`.
func bondsFormatPln(minor int64) string {
	sign := ""
	absMinor := minor
	if minor < 0 {
		sign = "-"
		absMinor = -minor
	}
	whole, frac := absMinor/100, absMinor%100
	// Stack-buffer assembly (pin-9293), mirroring invFormatMoney:
	// one append-built string instead of the prepend-loop + Join +
	// Sprintf chain.
	var buf [40]byte
	out := buf[:0]
	if sign != "" {
		out = append(out, sign...)
	}
	out = appendGroupedThousands(out, strconv.FormatInt(whole, 10))
	out = append(out, ',')
	if frac < 10 {
		out = append(out, '0')
	}
	out = strconv.AppendInt(out, frac, 10)
	out = append(out, " PLN"...)
	return string(out)
}

func bondsFormatSignedPln(minor int64) string {
	if minor > 0 {
		return "+" + bondsFormatPln(minor)
	}
	return bondsFormatPln(minor)
}

func bondsFormatBps(bps int64) string {
	sign := ""
	absBps := bps
	if bps < 0 {
		sign = "-"
		absBps = -bps
	}
	return fmt.Sprintf("%s%d,%02d%%", sign, absBps/100, absBps%100)
}

func bondsFormatBpsPtr(bps *int64) string {
	if bps == nil {
		return "—"
	}
	return bondsFormatBps(*bps)
}

func bondsFormatSignedReturnPct(profitMinor, costMinor int64) string {
	if costMinor <= 0 {
		return ""
	}
	pct := decimal.NewFromInt(profitMinor).Mul(decimal.NewFromInt(100)).Div(decimal.NewFromInt(costMinor))
	pct = money.RoundHalfUp(pct, 2)
	prefix := ""
	if pct.GreaterThan(decimal.Zero) {
		prefix = "+"
	}
	return prefix + strings.Replace(pct.StringFixed(2), ".", ",", 1) + "%"
}

func bondsProfitClass(v int64) string {
	if v > 0 {
		return "delta-gain"
	}
	if v < 0 {
		return "delta-loss"
	}
	return ""
}

func bondsIsCRUDView(r *http.Request, form bondsFormValues) bool {
	if strings.TrimSpace(r.Header.Get("HX-Target")) == "crud-workspace" {
		return true
	}
	if form != nil && strings.EqualFold(strings.TrimSpace(form.Get("view")), "crud") {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("view")), "crud")
}

func bondsRedirectURL(base, asOfRaw string) string {
	if strings.TrimSpace(asOfRaw) != "" {
		return base + "?as_of=" + strings.TrimSpace(asOfRaw)
	}
	return base
}

func bondsForm(r *http.Request) bondsFormValues {
	out := bondsFormValues{}
	// ParseForm is best-effort (Python parse_qs never errors on bad encodings here).
	_ = r.ParseForm()
	for k, vs := range r.PostForm {
		if len(vs) > 0 {
			out[k] = vs[0]
		}
	}
	return out
}

func bondsAsOfRaw(r *http.Request, form bondsFormValues) string {
	if v := form.Get("as_of"); v != "" {
		return v
	}
	return r.URL.Query().Get("as_of")
}

// bondsHandlers carries the server and DB manager for /bonds routes.
type bondsHandlers struct {
	s   *Server
	mgr *db.DBManager
}

func (h *bondsHandlers) queries() *sqlcdb.Queries { return h.mgr.Queries() }

// readQueries serves pure-read bond paths (overview/detail/series
// contexts) from the RO pool; every POST handler keeps queries() (RW).
func (h *bondsHandlers) readQueries() *sqlcdb.Queries { return h.mgr.ReadQueries() }

type bondsCollected struct {
	rows             []bondRowView
	redemptions      []bondRedemptionRowView
	cpiRecords       []bondsPkg.CPIMonthlyRecord
	totalCostMinor   int64
	totalGrossMinor  int64
	totalNetMinor    int64
	missingCPIMonths []string
}

func bondsCPIMapFromRecords(cpiRecords []bondsPkg.CPIMonthlyRecord) map[string]int64 {
	cpiRows := make([]bondsPkg.CPIMonthlyRow, 0, len(cpiRecords))
	for _, rec := range cpiRecords {
		cpiRows = append(cpiRows, bondsPkg.CPIMonthlyRow{YearMonth: rec.YearMonth, YoyBps: rec.YoyBps, Notes: rec.Notes})
	}
	return bondsPkg.BuildBondCPIMap(cpiRows)
}

func bondRedemptionView(lot bondsPkg.BondLot, red bondsPkg.BondRedemption) bondRedemptionRowView {
	payout := "—"
	if red.PayoutNetMinor != nil {
		payout = bondsFormatPln(*red.PayoutNetMinor)
	}
	return bondRedemptionRowView{
		LotID: lot.ID, EmissionCode: lot.EmissionCode, SeriesType: lot.SeriesType,
		Redemption: red, PayoutFmt: payout, DateFmt: red.RedemptionDate.Format(bondsDateLayout),
	}
}

func bondsCollectRows(ctx context.Context, q *sqlcdb.Queries, asOf time.Time) (bondsCollected, error) {
	out := bondsCollected{
		rows:             []bondRowView{},
		redemptions:      []bondRedemptionRowView{},
		cpiRecords:       []bondsPkg.CPIMonthlyRecord{},
		missingCPIMonths: []string{},
	}
	lots, err := bondsPkg.ListBondLots(ctx, q)
	if err != nil {
		return out, err
	}
	cpiRecords, err := bondsPkg.ListCPIMonthly(ctx, q)
	if err != nil {
		return out, err
	}
	out.cpiRecords = cpiRecords
	cpiMap := bondsCPIMapFromRecords(cpiRecords)
	allOverrides, err := bondsPkg.ListBondPeriodRates(ctx, q)
	if err != nil {
		return out, err
	}
	missingSet := map[string]bool{}
	for _, lot := range lots {
		val := bondsPkg.ValuateBondLotWithOptions(lot, asOf, bondsPkg.ValuateOptions{
			CPIMonthly: cpiMap, PeriodRateOverrides: allOverrides[lot.ID],
			IncludeMaturityProjection: false, OmitPeriodBreakdown: true,
		})
		missingMonths := make([]string, 0, len(val.MissingCPIPeriods))
		for _, m := range val.MissingCPIPeriods {
			missingMonths = append(missingMonths, m.RequiredYearMonth)
		}
		out.rows = append(out.rows, bondRowView{
			Lot: lot, Valuation: val,
			CostBasisFmt:    bondsFormatPln(val.CostBasisMinor),
			GrossValueFmt:   bondsFormatPln(val.GrossValueMinor),
			NetValueFmt:     bondsFormatPln(val.EarlyRedemptionNetValueMinor),
			NetProfitFmt:    bondsFormatSignedPln(val.NetProfitMinor),
			NetProfitClass:  bondsProfitClass(val.NetProfitMinor),
			FirstRateFmt:    bondsFormatBps(lot.FirstPeriodRateBps),
			MarginFmt:       bondsFormatBps(lot.MarginBps),
			MissingMonths:   strings.Join(missingMonths, ", "),
			PurchaseDateFmt: lot.PurchaseDate.Format(bondsDateLayout),
		})
		out.totalCostMinor += val.CostBasisMinor
		out.totalGrossMinor += val.GrossValueMinor
		out.totalNetMinor += val.EarlyRedemptionNetValueMinor
		if val.RemainingQuantity > 0 {
			for _, m := range val.MissingCPIPeriods {
				missingSet[m.RequiredYearMonth] = true
			}
		}
		for _, red := range lot.Redemptions {
			out.redemptions = append(out.redemptions, bondRedemptionView(lot, red))
		}
	}
	sort.SliceStable(out.redemptions, func(i, j int) bool {
		a, b := out.redemptions[i].Redemption, out.redemptions[j].Redemption
		if !a.RedemptionDate.Equal(b.RedemptionDate) {
			return a.RedemptionDate.After(b.RedemptionDate)
		}
		return a.ID > b.ID
	})
	for ym := range missingSet {
		out.missingCPIMonths = append(out.missingCPIMonths, ym)
	}
	sort.Strings(out.missingCPIMonths)
	return out, nil
}

func bondsCPIViews(records []bondsPkg.CPIMonthlyRecord) []bondsCPIView {
	out := make([]bondsCPIView, 0, len(records))
	for _, r := range records {
		out = append(out, bondsCPIView{YearMonth: r.YearMonth, YoyBps: r.YoyBps, YoyFmt: bondsFormatBps(r.YoyBps), Notes: r.Notes})
	}
	return out
}

func (h *bondsHandlers) overviewContext(ctx context.Context, asOf time.Time, errorMessage string, banner *Banner) (map[string]any, error) {
	collected, err := bondsCollectRows(ctx, h.readQueries(), asOf)
	if err != nil {
		return nil, err
	}
	totalNetProfit := collected.totalNetMinor - collected.totalCostMinor
	activeLots := 0
	var totalQuantity int64
	for _, row := range collected.rows {
		if row.Valuation.RemainingQuantity > 0 {
			activeLots++
			totalQuantity += row.Valuation.RemainingQuantity
		}
	}
	asOfStr := asOf.Format(bondsDateLayout)
	seriesSummaries := bondsSeriesSummaries(collected.rows, asOfStr, collected.totalNetMinor)
	var latestCPI *bondsCPIView
	if len(collected.cpiRecords) > 0 {
		rec := collected.cpiRecords[0]
		latestCPI = &bondsCPIView{YearMonth: rec.YearMonth, YoyBps: rec.YoyBps, YoyFmt: bondsFormatBps(rec.YoyBps), Notes: rec.Notes}
	}
	data := map[string]any{
		"Title":     "PingFin — Treasury Bonds",
		"ActiveNav": "bonds",
		"as_of":     asOfStr,
		// pin-kvja: overview shows only the per-series summary; individual
		// lots live in /transactions/bonds (CRUD) and /bonds/{id} detail.
		"series_summaries":       seriesSummaries,
		"total_quantity":         totalQuantity,
		"total_weight_fmt":       bondsFormatWeightPct(collected.totalNetMinor, collected.totalNetMinor),
		"cpi_records":            bondsCPIViews(collected.cpiRecords),
		"latest_cpi":             latestCPI,
		"total_cost_fmt":         bondsFormatPln(collected.totalCostMinor),
		"total_gross_fmt":        bondsFormatPln(collected.totalGrossMinor),
		"total_net_fmt":          bondsFormatPln(collected.totalNetMinor),
		"total_net_profit_fmt":   bondsFormatSignedPln(totalNetProfit),
		"total_net_profit_class": bondsProfitClass(totalNetProfit),
		"total_net_return_pct":   bondsFormatSignedReturnPct(totalNetProfit, collected.totalCostMinor),
		"active_lots_count":      activeLots,
		"total_lots_count":       len(collected.rows),
		"missing_cpi_months":     collected.missingCPIMonths,
		"portfolio_series_url":   fmt.Sprintf("/bonds/portfolio-series.json?as_of=%s", asOfStr),
		"error_message":          errorMessage,
	}
	if banner != nil {
		data["Banner"] = *banner
		data["banner"] = *banner
	}
	return data, nil
}

// bondsCRUDVals extracts filter/pagination values from the request query,
// plus f_* hidden fields on mutation POSTs (pin-pxcg preservation).
func bondsCRUDVals(r *http.Request) map[string]string {
	vals := crudQueryVals(r.URL.Query())
	if r.Method != http.MethodGet {
		_ = r.ParseForm()
		for k, vs := range r.PostForm {
			if strings.HasPrefix(k, "f_") && len(vs) > 0 {
				vals[strings.TrimPrefix(k, "f_")] = vs[0]
			}
		}
	}
	return vals
}

func bondsRedirectPreserved(base, asOfRaw string, vals map[string]string) string {
	q := url.Values{}
	if strings.TrimSpace(asOfRaw) != "" {
		q.Set("as_of", strings.TrimSpace(asOfRaw))
	}
	for k, v := range vals {
		if k == "as_of" || k == "view" || strings.TrimSpace(v) == "" {
			continue
		}
		q.Set(k, v)
	}
	if enc := q.Encode(); enc != "" {
		return base + "?" + enc
	}
	return base
}

func bondsFilterMatch(row bondRowView, series, wrapper, search string) bool {
	if series != "" && string(row.Lot.SeriesType) != series {
		return false
	}
	if wrapper != "" && string(row.Lot.TaxWrapper) != wrapper {
		return false
	}
	if search != "" && !strings.Contains(strings.ToLower(row.Lot.EmissionCode), strings.ToLower(search)) {
		return false
	}
	return true
}

func (h *bondsHandlers) crudContext(ctx context.Context, r *http.Request, asOf time.Time, notice *Banner, formErrors []string, formValues, redemptionFormValues, cpiFormValues bondsFormValues, openPurchase, openRedemption, openCPI bool) map[string]any {
	collected, collectErr := bondsCollectRows(ctx, h.readQueries(), asOf)
	if collectErr != nil && notice == nil {
		notice = &Banner{Level: "warning", Title: "Database schema missing", Message: "Apply the PingFin schema before recording ledger entries.", Dismissible: false}
	}
	activeRows := make([]bondRowView, 0, len(collected.rows))
	selLot := ""
	if redemptionFormValues != nil {
		selLot = redemptionFormValues.Get("lot_id")
	}
	byID := map[int64]bondRowView{}
	for i := range collected.rows {
		if selLot != "" && strconv.FormatInt(collected.rows[i].Lot.ID, 10) == selLot {
			collected.rows[i].LotSelected = true
		}
		byID[collected.rows[i].Lot.ID] = collected.rows[i]
		if collected.rows[i].Valuation.RemainingQuantity > 0 {
			activeRows = append(activeRows, collected.rows[i])
		}
	}
	// pin-pxcg filters: series (EDO|TOS|OTS), wrapper, status, emission search.
	vals := bondsCRUDVals(r)
	series := strings.ToUpper(strings.TrimSpace(vals["series"]))
	if series != "" && !bondsValidSeries[series] {
		series = ""
	}
	wrapper := strings.ToUpper(strings.TrimSpace(vals["wrapper"]))
	if wrapper != "" && !bondsValidWrappers[wrapper] {
		wrapper = ""
	}
	status := strings.ToLower(strings.TrimSpace(vals["status"]))
	switch status {
	case "active", "redeemed", "matured", "cpi_missing":
	default:
		status = ""
	}
	search := strings.TrimSpace(vals["search"])
	page, perPage := crudPageParams(vals, "page", "per_page")
	cpiPage, cpiPerPage := crudPageParams(vals, "cpi_page", "cpi_per_page")
	redPage, redPerPage := crudPageParams(vals, "redemption_page", "redemption_per_page")
	allFilters := map[string]string{
		"series": series, "wrapper": wrapper, "status": status, "search": search,
		"cpi_search": vals["cpi_search"],
		"page":       vals["page"], "per_page": vals["per_page"],
		"cpi_page": vals["cpi_page"], "cpi_per_page": vals["cpi_per_page"],
		"redemption_page": vals["redemption_page"], "redemption_per_page": vals["redemption_per_page"],
	}
	// Display rows: SQL-paged for all/active/redeemed; derived statuses
	// (matured/cpi_missing) filter the collected valuations in Go.
	displayRows := []bondRowView{}
	var lotsTotal int64
	var lotsPage = page
	if status == "matured" || status == "cpi_missing" {
		filtered := []bondRowView{}
		for _, row := range collected.rows {
			if !bondsFilterMatch(row, series, wrapper, search) {
				continue
			}
			isMat := status == "matured" && row.Valuation.RemainingQuantity > 0 && !row.Valuation.HasMissingCPI && row.Valuation.IsMatured
			isCPI := status == "cpi_missing" && row.Valuation.RemainingQuantity > 0 && row.Valuation.HasMissingCPI
			if isMat || isCPI {
				filtered = append(filtered, row)
			}
		}
		lotsTotal = int64(len(filtered))
		lotsPage = page
		if lotsTotal > 0 {
			last := (lotsTotal + perPage - 1) / perPage
			if lotsPage > last {
				lotsPage = last
			}
		} else {
			lotsPage = 1
		}
		start := (lotsPage - 1) * perPage
		if start < lotsTotal {
			end := start + perPage
			if end > lotsTotal {
				end = lotsTotal
			}
			displayRows = filtered[start:end]
		}
	} else if collectErr == nil {
		lots, total, effPage, err := bondsPkg.ListBondLotsPage(ctx, h.readQueries(),
			bondsPkg.BondLotPageFilter{Series: series, Wrapper: wrapper, Search: search, Status: status}, page, perPage)
		if err == nil {
			lotsTotal, lotsPage = total, effPage
			for _, lot := range lots {
				if row, ok := byID[lot.ID]; ok {
					displayRows = append(displayRows, row)
				}
			}
		} else {
			lotsTotal, lotsPage = 0, 1
		}
	}
	// CPI overrides table (bounded, newest 10 by default).
	cpiRecords := []bondsPkg.CPIMonthlyRecord{}
	var cpiTotal int64
	var cpiEffPage = cpiPage
	if collectErr == nil {
		recs, total, eff, err := bondsPkg.ListCPIMonthlyPage(ctx, h.readQueries(), vals["cpi_search"], cpiPage, cpiPerPage)
		if err == nil {
			cpiRecords, cpiTotal, cpiEffPage = recs, total, eff
		}
	}
	// Redemptions table (bounded, newest 10 by default).
	displayRedemptions := []bondRedemptionRowView{}
	var redTotal int64
	var redEffPage = redPage
	if collectErr == nil {
		rowsPg, total, eff, err := bondsPkg.ListBondRedemptionsPage(ctx, h.readQueries(), redPage, redPerPage)
		if err == nil {
			redTotal, redEffPage = total, eff
			for _, rr := range rowsPg {
				payout := "—"
				if rr.PayoutNetMinor.Valid {
					payout = bondsFormatPln(rr.PayoutNetMinor.Int64)
				}
				displayRedemptions = append(displayRedemptions, bondRedemptionRowView{
					LotID: rr.LotID, EmissionCode: rr.EmissionCode, SeriesType: bondsPkg.SeriesType(rr.SeriesType),
					Redemption: bondsPkg.BondRedemption{ID: rr.ID, LotID: rr.LotID, RedemptionDate: bondsPkg.Date(1970, 1, 1), RedemptionType: bondsPkg.RedemptionType(rr.RedemptionType), Quantity: rr.Quantity, PayoutNetMinor: nullInt64Value(rr.PayoutNetMinor.Int64, rr.PayoutNetMinor.Valid), Notes: rr.Notes},
					PayoutFmt:  payout, DateFmt: rr.RedemptionDate,
				})
				// Fix parsed date for template/date ordering fidelity.
				if t, perr := time.Parse(bondsDateLayout, rr.RedemptionDate); perr == nil {
					displayRedemptions[len(displayRedemptions)-1].Redemption.RedemptionDate = t
				}
			}
		}
	}
	if formValues == nil {
		formValues = bondsFormValues{}
	}
	if redemptionFormValues == nil {
		redemptionFormValues = bondsFormValues{}
	}
	if cpiFormValues == nil {
		cpiFormValues = bondsFormValues{}
	}
	if formErrors == nil {
		formErrors = []string{}
	}
	if !openCPI && (strings.TrimSpace(vals["cpi_search"]) != "" || cpiEffPage > 1) {
		openCPI = true
	}
	lotsPag := crudBuildPagination("/transactions/bonds", "page", "per_page", allFilters, lotsPage, perPage, lotsTotal)
	lotsPag.ActiveFilterCount = crudCountActiveFilters(vals, "series", "wrapper", "status", "search")
	cpiPag := crudBuildPagination("/transactions/bonds", "cpi_page", "cpi_per_page", allFilters, cpiEffPage, cpiPerPage, cpiTotal)
	cpiPag.ActiveFilterCount = crudCountActiveFilters(vals, "cpi_search")
	redPag := crudBuildPagination("/transactions/bonds", "redemption_page", "redemption_per_page", allFilters, redEffPage, redPerPage, redTotal)
	redPag.ActiveFilterCount = 0
	data := map[string]any{
		"Title":                  "PingFin — Bonds",
		"ActiveNav":              "transactions",
		"active_section":         "bonds",
		"use_htmx_tabs":          true,
		"as_of":                  asOf.Format(bondsDateLayout),
		"rows":                   displayRows,
		"active_rows":            activeRows,
		"redemptions":            displayRedemptions,
		"cpi_records":            bondsCPIViews(cpiRecords),
		"missing_cpi_months":     collected.missingCPIMonths,
		"form_errors":            formErrors,
		"form_values":            formValues,
		"redemption_form_values": redemptionFormValues,
		"cpi_form_values":        cpiFormValues,
		"open_purchase_form":     openPurchase,
		"open_redemption_form":   openRedemption,
		"open_cpi_panel":         openCPI,
		"pagination":             lotsPag,
		"cpi_pagination":         cpiPag,
		"redemption_pagination":  redPag,
		"filter_values":          vals,
	}
	if notice != nil {
		data["notice"] = *notice
		data["Banner"] = *notice
	}
	return data
}

func nullInt64Value(v int64, valid bool) *int64 {
	if !valid {
		return nil
	}
	return &v
}

func (h *bondsHandlers) detailContext(ctx context.Context, lotID int64, asOf time.Time, errorMessage string) (map[string]any, bool, error) {
	lot, err := bondsPkg.GetBondLot(ctx, h.readQueries(), lotID)
	if err != nil {
		return nil, false, err
	}
	if lot == nil {
		return nil, false, nil
	}
	cpiMap, err := bondsPkg.GetCPIMap(ctx, h.readQueries())
	if err != nil {
		return nil, false, err
	}
	overrides, err := bondsPkg.GetBondPeriodRatesByLot(ctx, h.readQueries(), lotID)
	if err != nil {
		return nil, false, err
	}
	valuation := bondsPkg.ValuateBondLot(*lot, asOf, cpiMap, overrides)
	periods := make([]bondsPeriodRowView, 0, len(valuation.Periods))
	for _, p := range valuation.Periods {
		requiredYM := ""
		if p.RequiredCPIYearMonth != nil {
			requiredYM = *p.RequiredCPIYearMonth
		}
		cpiFmt := "—"
		if p.CPIYoyBps != nil {
			cpiFmt = bondsFormatBps(*p.CPIYoyBps)
		}
		periods = append(periods, bondsPeriodRowView{
			PeriodNo:     p.PeriodNo,
			StartDateFmt: p.StartDate.Format(bondsDateLayout), EndDateFmt: p.EndDate.Format(bondsDateLayout),
			ElapsedDays: p.ElapsedDays, PeriodDays: p.PeriodDays,
			RateFmt: bondsFormatBpsPtr(p.RateBps), RateSource: p.RateSource,
			RequiredYM: requiredYM, HasRequiredYM: p.RequiredCPIYearMonth != nil, CpiYoyFmt: cpiFmt,
			MarginFmt:       bondsFormatBps(lot.MarginBps),
			StartingBaseFmt: bondsFormatPln(p.StartingBaseMinor), AccruedFmt: bondsFormatPln(p.AccruedInterestMinor), EndingBaseFmt: bondsFormatPln(p.EndingBaseMinor),
			Status: p.Status,
		})
	}
	redRows := make([]bondRedemptionRowView, 0, len(lot.Redemptions))
	for _, red := range lot.Redemptions {
		redRows = append(redRows, bondRedemptionView(*lot, red))
	}
	projectedFmt := ""
	hasProjected := valuation.ProjectedMaturityNetValueMinor != nil
	if hasProjected {
		projectedFmt = bondsFormatPln(*valuation.ProjectedMaturityNetValueMinor)
	}
	data := map[string]any{
		"Title":                          fmt.Sprintf("PingFin — %s", lot.EmissionCode),
		"ActiveNav":                      "bonds",
		"as_of":                          asOf.Format(bondsDateLayout),
		"lot":                            *lot,
		"lot_purchase_price_fmt":         bondsFormatPln(lot.PurchasePriceMinor),
		"lot_early_fee_fmt":              bondsFormatPln(lot.EarlyRedemptionFeeMinor),
		"lot_purchase_date_fmt":          lot.PurchaseDate.Format(bondsDateLayout),
		"valuation":                      valuation,
		"periods":                        periods,
		"lot_redemptions":                redRows,
		"error_message":                  errorMessage,
		"val_maturity_date_fmt":          valuation.MaturityDate.Format(bondsDateLayout),
		"val_effective_date_fmt":         valuation.EffectiveValuationDate.Format(bondsDateLayout),
		"val_cost_fmt":                   bondsFormatPln(valuation.CostBasisMinor),
		"val_nominal_fmt":                bondsFormatPln(valuation.NominalValueMinor),
		"val_unpaid_per_bond_fmt":        bondsFormatPln(valuation.UnpaidInterestPerBondMinor),
		"val_gross_accrued_fmt":          bondsFormatPln(valuation.GrossAccruedInterestMinor),
		"val_gross_value_fmt":            bondsFormatPln(valuation.GrossValueMinor),
		"val_forfeited_fmt":              bondsFormatPln(valuation.ForfeitedInterestMinor),
		"val_effective_fee_fmt":          bondsFormatPln(valuation.EffectiveFeeMinor),
		"val_effective_fee_per_bond_fmt": bondsFormatPln(valuation.EffectiveFeePerBondMinor),
		"val_belka_fmt":                  bondsFormatPln(valuation.BelkaTaxMinor),
		"val_tax_base_fmt":               bondsFormatPln(valuation.TaxBaseMinor),
		"val_rollover_fmt":               bondsFormatPln(valuation.RolloverDiscountMinor),
		"val_net_fmt":                    bondsFormatPln(valuation.EarlyRedemptionNetValueMinor),
		"val_net_profit_fmt":             bondsFormatSignedPln(valuation.NetProfitMinor),
		"val_net_profit_class":           bondsProfitClass(valuation.NetProfitMinor),
		"val_projected_fmt":              projectedFmt,
		"val_has_projected":              hasProjected,
	}
	return data, true, nil
}

func bondsParsePurchaseForm(form bondsFormValues) (bondsPkg.BondPurchaseInput, error) {
	var out bondsPkg.BondPurchaseInput
	emissionCode := strings.ToUpper(strings.TrimSpace(form.Get("emission_code")))
	if emissionCode == "" {
		return out, bondsValidationErrorf("Emission code is required (e.g. EDO0334, TOS1027, OTS0725).")
	}
	seriesRaw := strings.ToUpper(strings.TrimSpace(form.Get("series_type")))
	if !bondsValidSeries[seriesRaw] {
		return out, bondsValidationErrorf("Series type must be one of EDO, TOS, or OTS.")
	}
	purchaseDate, err := time.Parse(bondsDateLayout, strings.TrimSpace(form.Get("purchase_date")))
	if err != nil {
		return out, bondsValidationErrorf("Purchase date must be a valid YYYY-MM-DD date.")
	}
	purchaseDate = bondsPkg.Date(purchaseDate.Year(), purchaseDate.Month(), purchaseDate.Day())
	quantityRaw := strings.TrimSpace(form.Get("quantity"))
	quantity, err := strconv.ParseInt(quantityRaw, 10, 64)
	if err != nil {
		return out, bondsValidationErrorf("Quantity must be a positive integer.")
	}
	if quantity <= 0 {
		return out, bondsValidationErrorf("Quantity must be greater than 0.")
	}
	priceRaw := strings.TrimSpace(form.Get("purchase_price"))
	purchasePriceMinor := int64(bondsPkg.NominalMinor)
	if priceRaw != "" {
		purchasePriceMinor, err = bondsParseScaled100(form.Get("purchase_price"), "Purchase price")
		if err != nil {
			return out, err
		}
	}
	if purchasePriceMinor <= 0 {
		return out, bondsValidationErrorf("Purchase price must be greater than 0.")
	}
	wrapperRaw := strings.ToUpper(strings.TrimSpace(form.Get("tax_wrapper")))
	if wrapperRaw == "" {
		wrapperRaw = "STANDARD"
	}
	if !bondsValidWrappers[wrapperRaw] {
		return out, bondsValidationErrorf("Tax wrapper must be STANDARD, IKE, IKZE, or OKI.")
	}
	firstRateBps, err := bondsParseScaled100(form.Get("first_period_rate"), "First period rate (%)")
	if err != nil {
		return out, err
	}
	if firstRateBps < 0 {
		return out, bondsValidationErrorf("First period rate cannot be negative.")
	}
	marginRaw := strings.TrimSpace(form.Get("margin"))
	var marginBps int64
	if seriesRaw == "EDO" && marginRaw != "" {
		marginBps, err = bondsParseScaled100(form.Get("margin"), "Margin (%)")
		if err != nil {
			return out, err
		}
	}
	if marginBps < 0 {
		return out, bondsValidationErrorf("Margin cannot be negative.")
	}
	feeRaw := strings.TrimSpace(form.Get("early_redemption_fee"))
	var feeMinor int64
	if feeRaw == "" {
		feeMinor = bondsPkg.DefaultEarlyRedemptionFeeMinor(bondsPkg.SeriesType(seriesRaw), purchaseDate)
	} else {
		feeMinor, err = bondsParseScaled100(form.Get("early_redemption_fee"), "Early redemption fee")
		if err != nil {
			return out, err
		}
	}
	if feeMinor < 0 {
		return out, bondsValidationErrorf("Early redemption fee cannot be negative.")
	}
	return bondsPkg.BondPurchaseInput{
		EmissionCode: emissionCode, SeriesType: bondsPkg.SeriesType(seriesRaw), PurchaseDate: purchaseDate,
		Quantity: quantity, PurchasePriceMinor: purchasePriceMinor, TaxWrapper: bondsPkg.TaxWrapper(wrapperRaw),
		FirstPeriodRateBps: firstRateBps, MarginBps: marginBps, EarlyRedemptionFeeMinor: feeMinor,
		Notes: strings.TrimSpace(form.Get("notes")),
	}, nil
}

func (h *bondsHandlers) createRedemptionFromForm(ctx context.Context, lot bondsPkg.BondLot, form bondsFormValues) (int64, bondsPkg.RedemptionType, error) {
	redemptionDate, err := time.Parse(bondsDateLayout, strings.TrimSpace(form.Get("redemption_date")))
	if err != nil {
		return 0, "", bondsValidationErrorf("Redemption date must be a valid YYYY-MM-DD date.")
	}
	redemptionDate = bondsPkg.Date(redemptionDate.Year(), redemptionDate.Month(), redemptionDate.Day())
	rtypeRaw := strings.ToUpper(strings.TrimSpace(form.Get("redemption_type")))
	if rtypeRaw == "" {
		rtypeRaw = "EARLY"
	}
	if !bondsValidRedemptionTypes[rtypeRaw] {
		return 0, "", bondsValidationErrorf("Redemption type must be EARLY or MATURITY.")
	}
	quantity, err := strconv.ParseInt(strings.TrimSpace(form.Get("quantity")), 10, 64)
	if err != nil {
		return 0, "", bondsValidationErrorf("Redemption quantity must be a positive integer.")
	}
	redemptionType := bondsPkg.RedemptionType(rtypeRaw)
	payoutRaw := strings.TrimSpace(form.Get("payout_net"))
	var payoutNetMinor *int64
	if payoutRaw != "" {
		v, err := bondsParseScaled100(form.Get("payout_net"), "Net payout")
		if err != nil {
			return 0, "", err
		}
		if v < 0 {
			return 0, "", bondsValidationErrorf("Net payout cannot be negative.")
		}
		payoutNetMinor = &v
	} else {
		cpiMap, err := bondsPkg.GetCPIMap(ctx, h.queries())
		if err != nil {
			return 0, "", err
		}
		overrides, err := bondsPkg.GetBondPeriodRatesByLot(ctx, h.queries(), lot.ID)
		if err != nil {
			return 0, "", err
		}
		qtyOverride := quantity
		val := bondsPkg.ValuateBondLotWithOptions(lot, redemptionDate, bondsPkg.ValuateOptions{
			CPIMonthly: cpiMap, PeriodRateOverrides: overrides, QuantityOverride: &qtyOverride,
			IncludeMaturityProjection: false,
		})
		v := val.EarlyRedemptionNetValueMinor
		payoutNetMinor = &v
	}
	if _, err := bondsPkg.CreateBondRedemption(ctx, h.queries(), bondsPkg.BondRedemptionInput{
		LotID: lot.ID, RedemptionDate: redemptionDate, RedemptionType: redemptionType,
		Quantity: quantity, PayoutNetMinor: payoutNetMinor, Notes: strings.TrimSpace(form.Get("notes")),
	}); err != nil {
		return 0, "", err
	}
	return quantity, redemptionType, nil
}

func (h *bondsHandlers) renderOverview(w http.ResponseWriter, r *http.Request, asOf time.Time, errorMessage string, banner *Banner, status int) {
	data, err := h.overviewContext(r.Context(), asOf, errorMessage, banner)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.s.RenderPageOrPartial(w, r, "bonds_index", "overview_content", data, status)
}

func (h *bondsHandlers) renderCRUD(w http.ResponseWriter, r *http.Request, asOf time.Time, notice *Banner, formErrors []string, formValues, redemptionFormValues, cpiFormValues bondsFormValues, openPurchase, openRedemption, openCPI bool, status int) {
	data := h.crudContext(r.Context(), r, asOf, notice, formErrors, formValues, redemptionFormValues, cpiFormValues, openPurchase, openRedemption, openCPI)
	h.s.RenderPageOrPartial(w, r, "bonds_crud", "crud_workspace", data, status)
}

func (h *bondsHandlers) renderDetailFull(w http.ResponseWriter, r *http.Request, lotID int64, asOf time.Time, errorMessage string, status int) bool {
	data, found, err := h.detailContext(r.Context(), lotID, asOf, errorMessage)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return false
	}
	if !found {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return false
	}
	// Full page (base root) regardless of HTMX, matching Python detail error paths.
	h.s.RenderPartial(w, r, "bonds_detail", data, status)
	return true
}

func (h *bondsHandlers) renderDetailPartial(w http.ResponseWriter, r *http.Request, lotID int64, asOf time.Time) {
	data, found, err := h.detailContext(r.Context(), lotID, asOf, "")
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !found {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	h.s.RenderPageOrPartial(w, r, "bonds_detail", "detail_content", data, http.StatusOK)
}

func (h *bondsHandlers) finishCRUDOrOverview(w http.ResponseWriter, r *http.Request, isCRUD, openCPI bool, asOf time.Time, asOfRaw string, preserveVals map[string]string, crudNotice, overviewNotice *Banner) {
	if isCRUD {
		if IsHtmxRequest(r) {
			h.renderCRUD(w, r, asOf, crudNotice, nil, nil, nil, nil, false, false, openCPI, http.StatusOK)
			return
		}
		http.Redirect(w, r, bondsRedirectPreserved("/transactions/bonds", asOfRaw, preserveVals), http.StatusSeeOther)
		return
	}
	if IsHtmxRequest(r) {
		h.renderOverview(w, r, asOf, "", overviewNotice, http.StatusOK)
		return
	}
	http.Redirect(w, r, bondsRedirectURL("/bonds", asOfRaw), http.StatusSeeOther)
}

func bondsParseAsOfOr400(w http.ResponseWriter, raw string) (time.Time, bool) {
	asOf, err := parseAsOfDate(raw)
	if err != nil {
		writeJSONDetail(w, http.StatusBadRequest, err.Error())
		return time.Time{}, false
	}
	return asOf, true
}

func (h *bondsHandlers) handleOverview(w http.ResponseWriter, r *http.Request) {
	asOf, ok := bondsParseAsOfOr400(w, r.URL.Query().Get("as_of"))
	if !ok {
		return
	}
	// Python bonds_overview always renders the full page (no HTMX partial
	// on GET; partials are only returned from POST actions). Pin-7tux
	// parity fix: mirror that instead of returning a partial on HX-Request.
	data, err := h.overviewContext(r.Context(), asOf, "", nil)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	h.s.RenderPartial(w, r, "bonds_index", data, http.StatusOK)
}

func (h *bondsHandlers) handleDetail(w http.ResponseWriter, r *http.Request) {
	lotID, ok := pathID(r, "lot_id")
	if !ok {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	asOf, ok := bondsParseAsOfOr400(w, r.URL.Query().Get("as_of"))
	if !ok {
		return
	}
	// Python bond_detail always renders the full page on GET (see
	// handleOverview note); renderDetailFull matches on both paths.
	h.renderDetailFull(w, r, lotID, asOf, "", http.StatusOK)
}

func (h *bondsHandlers) handleCreatePurchase(w http.ResponseWriter, r *http.Request) {
	form := bondsForm(r)
	asOfRaw := bondsAsOfRaw(r, form)
	asOf, ok := bondsParseAsOfOr400(w, asOfRaw)
	if !ok {
		return
	}
	isCRUD := bondsIsCRUDView(r, form)
	payload, err := bondsParsePurchaseForm(form)
	if err != nil {
		if isCRUD {
			h.renderCRUD(w, r, asOf, nil, []string{err.Error()}, form, nil, nil, true, false, false, http.StatusUnprocessableEntity)
			return
		}
		h.renderOverview(w, r, asOf, err.Error(), nil, http.StatusUnprocessableEntity)
		return
	}
	if _, err := bondsPkg.CreateBondPurchase(r.Context(), h.queries(), payload); err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	notice := &Banner{Level: "success", Title: "Bond lot added", Message: fmt.Sprintf("Recorded %d x %s.", payload.Quantity, payload.EmissionCode), Dismissible: true}
	h.finishCRUDOrOverview(w, r, isCRUD, false, asOf, asOfRaw, crudValsFromForm(form), notice, notice)
}

func (h *bondsHandlers) handleEditPurchase(w http.ResponseWriter, r *http.Request) {
	lotID, ok := pathID(r, "lot_id")
	if !ok {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	form := bondsForm(r)
	asOfRaw := bondsAsOfRaw(r, form)
	asOf, ok := bondsParseAsOfOr400(w, asOfRaw)
	if !ok {
		return
	}
	existing, err := bondsPkg.GetBondLot(r.Context(), h.queries(), lotID)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if existing == nil {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	payload, err := bondsParsePurchaseForm(form)
	if err == nil {
		var redeemed int64
		for _, red := range existing.Redemptions {
			redeemed += red.Quantity
		}
		if payload.Quantity < redeemed {
			err = bondsValidationErrorf("Quantity (%d) cannot be less than already redeemed (%d).", payload.Quantity, redeemed)
		}
	}
	if err != nil {
		h.renderDetailFull(w, r, lotID, asOf, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	updated, err := bondsPkg.UpdateBondPurchase(r.Context(), h.queries(), lotID, payload)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !updated {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	http.Redirect(w, r, bondsRedirectURL(fmt.Sprintf("/bonds/%d", lotID), asOfRaw), http.StatusSeeOther)
}

func (h *bondsHandlers) handleDeletePurchase(w http.ResponseWriter, r *http.Request) {
	lotID, ok := pathID(r, "lot_id")
	if !ok {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	asOfRaw := r.URL.Query().Get("as_of")
	asOf, ok := bondsParseAsOfOr400(w, asOfRaw)
	if !ok {
		return
	}
	isCRUD := bondsIsCRUDView(r, nil)
	deleted, err := bondsPkg.DeleteBondPurchase(r.Context(), h.queries(), lotID)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !deleted {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	notice := &Banner{Level: "info", Title: "Bond lot deleted", Message: fmt.Sprintf("Removed bond lot #%d.", lotID), Dismissible: true}
	h.finishCRUDOrOverview(w, r, isCRUD, false, asOf, asOfRaw, crudQueryVals(r.URL.Query()), notice, nil)
}

func (h *bondsHandlers) handleCreateRedemptionCRUD(w http.ResponseWriter, r *http.Request) {
	form := bondsForm(r)
	asOfRaw := bondsAsOfRaw(r, form)
	asOf, ok := bondsParseAsOfOr400(w, asOfRaw)
	if !ok {
		return
	}
	lotID, err := strconv.ParseInt(strings.TrimSpace(form.Get("lot_id")), 10, 64)
	var lot *bondsPkg.BondLot
	var quantity int64
	if err == nil {
		lot, err = bondsPkg.GetBondLot(r.Context(), h.queries(), lotID)
		if err == nil && lot == nil {
			err = bondsValidationErrorf("Selected bond lot was not found.")
		}
	} else {
		err = bondsValidationErrorf("Please select a bond lot to redeem.")
	}
	if err == nil {
		quantity, _, err = h.createRedemptionFromForm(r.Context(), *lot, form)
	}
	if err != nil {
		h.renderCRUD(w, r, asOf, nil, []string{err.Error()}, nil, form, nil, false, true, false, http.StatusUnprocessableEntity)
		return
	}
	if IsHtmxRequest(r) {
		notice := &Banner{Level: "success", Title: "Redemption recorded", Message: fmt.Sprintf("Recorded redemption of %d x %s.", quantity, lot.EmissionCode), Dismissible: true}
		h.renderCRUD(w, r, asOf, notice, nil, nil, nil, nil, false, false, false, http.StatusOK)
		return
	}
	http.Redirect(w, r, bondsRedirectPreserved("/transactions/bonds", asOfRaw, crudValsFromForm(form)), http.StatusSeeOther)
}

func (h *bondsHandlers) handleCreateRedemptionForLot(w http.ResponseWriter, r *http.Request) {
	lotID, ok := pathID(r, "lot_id")
	if !ok {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	form := bondsForm(r)
	asOfRaw := bondsAsOfRaw(r, form)
	asOf, ok := bondsParseAsOfOr400(w, asOfRaw)
	if !ok {
		return
	}
	isCRUD := bondsIsCRUDView(r, form)
	lot, err := bondsPkg.GetBondLot(r.Context(), h.queries(), lotID)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if lot == nil {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	quantity, _, err := h.createRedemptionFromForm(r.Context(), *lot, form)
	if err != nil {
		if isCRUD {
			redValues := bondsFormValues{}
			for k, v := range form {
				redValues[k] = v
			}
			redValues["lot_id"] = strconv.FormatInt(lotID, 10)
			h.renderCRUD(w, r, asOf, nil, []string{err.Error()}, nil, redValues, nil, false, true, false, http.StatusUnprocessableEntity)
			return
		}
		h.renderDetailFull(w, r, lotID, asOf, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	if isCRUD {
		if IsHtmxRequest(r) {
			notice := &Banner{Level: "success", Title: "Redemption recorded", Message: fmt.Sprintf("Recorded redemption of %d x %s.", quantity, lot.EmissionCode), Dismissible: true}
			h.renderCRUD(w, r, asOf, notice, nil, nil, nil, nil, false, false, false, http.StatusOK)
			return
		}
		http.Redirect(w, r, bondsRedirectPreserved("/transactions/bonds", asOfRaw, crudValsFromForm(form)), http.StatusSeeOther)
		return
	}
	if IsHtmxRequest(r) {
		h.renderDetailPartial(w, r, lotID, asOf)
		return
	}
	http.Redirect(w, r, bondsRedirectURL(fmt.Sprintf("/bonds/%d", lotID), asOfRaw), http.StatusSeeOther)
}

func (h *bondsHandlers) handleDeleteRedemption(w http.ResponseWriter, r *http.Request) {
	redemptionID, ok := pathID(r, "redemption_id")
	if !ok {
		writeJSONDetail(w, http.StatusNotFound, "Bond redemption not found")
		return
	}
	asOfRaw := r.URL.Query().Get("as_of")
	asOf, ok := bondsParseAsOfOr400(w, asOfRaw)
	if !ok {
		return
	}
	isCRUD := bondsIsCRUDView(r, nil)
	lotIDPtr, err := bondsPkg.DeleteBondRedemption(r.Context(), h.queries(), redemptionID)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if lotIDPtr == nil {
		writeJSONDetail(w, http.StatusNotFound, "Bond redemption not found")
		return
	}
	lotID := *lotIDPtr
	if isCRUD {
		if IsHtmxRequest(r) {
			notice := &Banner{Level: "info", Title: "Redemption deleted", Message: fmt.Sprintf("Removed redemption #%d.", redemptionID), Dismissible: true}
			h.renderCRUD(w, r, asOf, notice, nil, nil, nil, nil, false, false, false, http.StatusOK)
			return
		}
		http.Redirect(w, r, bondsRedirectPreserved("/transactions/bonds", asOfRaw, crudQueryVals(r.URL.Query())), http.StatusSeeOther)
		return
	}
	if IsHtmxRequest(r) {
		h.renderDetailPartial(w, r, lotID, asOf)
		return
	}
	http.Redirect(w, r, bondsRedirectURL(fmt.Sprintf("/bonds/%d", lotID), asOfRaw), http.StatusSeeOther)
}

func (h *bondsHandlers) handleSaveCPI(w http.ResponseWriter, r *http.Request) {
	form := bondsForm(r)
	asOfRaw := bondsAsOfRaw(r, form)
	asOf, ok := bondsParseAsOfOr400(w, asOfRaw)
	if !ok {
		return
	}
	isCRUD := bondsIsCRUDView(r, form)
	yearMonth := strings.TrimSpace(form.Get("year_month"))
	yoyBps, parseErr := bondsParseScaled100(form.Get("yoy_pct"), "CPI y/y (%)")
	var err error
	if !bondsYearMonthRegexp.MatchString(yearMonth) {
		err = bondsValidationErrorf("Month must be in YYYY-MM format (e.g. 2025-01).")
	} else if parseErr != nil {
		err = parseErr
	}
	if err != nil {
		if isCRUD {
			h.renderCRUD(w, r, asOf, nil, []string{err.Error()}, nil, nil, form, false, false, true, http.StatusUnprocessableEntity)
			return
		}
		h.renderOverview(w, r, asOf, err.Error(), nil, http.StatusUnprocessableEntity)
		return
	}
	if err := bondsPkg.UpsertCPIMonthly(r.Context(), h.queries(), yearMonth, yoyBps, strings.TrimSpace(form.Get("notes"))); err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	notice := &Banner{Level: "success", Title: "CPI saved", Message: fmt.Sprintf("Saved CPI override for %s.", yearMonth), Dismissible: true}
	h.finishCRUDOrOverview(w, r, isCRUD, true, asOf, asOfRaw, crudValsFromForm(form), notice, nil)
}

func (h *bondsHandlers) handleDeleteCPI(w http.ResponseWriter, r *http.Request) {
	yearMonth := strings.TrimSpace(r.PathValue("year_month"))
	asOfRaw := r.URL.Query().Get("as_of")
	asOf, ok := bondsParseAsOfOr400(w, asOfRaw)
	if !ok {
		return
	}
	isCRUD := bondsIsCRUDView(r, nil)
	deleted, err := bondsPkg.DeleteCPIMonthly(r.Context(), h.queries(), yearMonth)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !deleted {
		writeJSONDetail(w, http.StatusNotFound, "CPI entry not found")
		return
	}
	notice := &Banner{Level: "info", Title: "CPI deleted", Message: fmt.Sprintf("Removed CPI entry for %s.", yearMonth), Dismissible: true}
	h.finishCRUDOrOverview(w, r, isCRUD, true, asOf, asOfRaw, crudQueryVals(r.URL.Query()), notice, nil)
}

func bondsScaled100ToFloat(v int64) float64 {
	return math.Round(float64(v)/100*100) / 100
}

// bondsEarliestBondDate returns the earliest purchase date at or before asOf
// (YYYY-MM-DD), or "" when the portfolio held no bonds by that date.
func bondsEarliestBondDate(lots []bondsPkg.BondLot, asOf time.Time) string {
	var earliest time.Time
	for _, lot := range lots {
		d := lot.PurchaseDate
		if d.IsZero() || d.After(asOf) {
			continue
		}
		if earliest.IsZero() || d.Before(earliest) {
			earliest = d
		}
	}
	if earliest.IsZero() {
		return ""
	}
	return earliest.Format(bondsDateLayout)
}

type bondsPortfolioSeriesPoint struct {
	Time       string  `json:"time"`
	NetValue   float64 `json:"net_value"`
	GrossValue float64 `json:"gross_value"`
	CostBasis  float64 `json:"cost_basis"`
	NetProfit  float64 `json:"net_profit"`
}

type bondsCPISeriesPoint struct {
	Time      string  `json:"time"`
	YearMonth string  `json:"year_month"`
	Value     float64 `json:"value"`
}

type bondsPortfolioSeriesResponse struct {
	AsOf string `json:"as_of"`
	// FirstBondDate is the earliest bond purchase date at or before as_of,
	// independent of the overview filters. Empty when there are no bonds.
	FirstBondDate string                      `json:"first_bond_date"`
	Series        []bondsPortfolioSeriesPoint `json:"series"`
	CPISeries     []bondsCPISeriesPoint       `json:"cpi_series"`
}

type bondsPointValue struct {
	Time  string  `json:"time"`
	Value float64 `json:"value"`
}

type bondsSeriesResponse struct {
	LotID        int64             `json:"lot_id"`
	EmissionCode string            `json:"emission_code"`
	SeriesType   string            `json:"series_type"`
	AsOf         string            `json:"as_of"`
	NetValue     []bondsPointValue `json:"net_value"`
	GrossValue   []bondsPointValue `json:"gross_value"`
	CostBasis    []bondsPointValue `json:"cost_basis"`
	NetProfit    []bondsPointValue `json:"net_profit"`
}

func (h *bondsHandlers) handlePortfolioSeries(w http.ResponseWriter, r *http.Request) {
	asOf, ok := bondsParseAsOfOr400(w, r.URL.Query().Get("as_of"))
	if !ok {
		return
	}
	ctx := r.Context()
	asOfStr := asOf.Format(bondsDateLayout)
	cacheKey := ""
	if h.s != nil && h.s.analytics != nil {
		if version := analyticsVersion(ctx, h.mgr); version != "" {
			cacheKey = version + "|bonds-series|" + asOfStr
			if cached, hit := h.s.analytics.bondSeries.get(cacheKey); hit {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(cached)
				return
			}
		}
	}
	lots, err := bondsPkg.ListBondLots(ctx, h.readQueries())
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	cpiRecords, err := bondsPkg.ListCPIMonthly(ctx, h.readQueries())
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	cpiMap := bondsCPIMapFromRecords(cpiRecords)
	allOverrides, err := bondsPkg.ListBondPeriodRates(ctx, h.readQueries())
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	points := bondsPkg.GeneratePortfolioBondSeries(lots, asOf, cpiMap, allOverrides)
	series := make([]bondsPortfolioSeriesPoint, 0, len(points))
	for _, pt := range points {
		series = append(series, bondsPortfolioSeriesPoint{
			Time: pt.Date.Format(bondsDateLayout), NetValue: bondsScaled100ToFloat(pt.EarlyRedemptionNetValueMinor),
			GrossValue: bondsScaled100ToFloat(pt.GrossValueMinor), CostBasis: bondsScaled100ToFloat(pt.CostBasisMinor),
			NetProfit: bondsScaled100ToFloat(pt.NetProfitMinor),
		})
	}
	asOfYM := asOf.Format("2006-01")
	sorted := append([]bondsPkg.CPIMonthlyRecord(nil), cpiRecords...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].YearMonth < sorted[j].YearMonth })
	cpiSeries := make([]bondsCPISeriesPoint, 0, len(sorted))
	for _, rec := range sorted {
		if rec.YearMonth <= asOfYM {
			cpiSeries = append(cpiSeries, bondsCPISeriesPoint{
				Time: rec.YearMonth + "-01", YearMonth: rec.YearMonth, Value: bondsScaled100ToFloat(rec.YoyBps),
			})
		}
	}
	resp := bondsPortfolioSeriesResponse{
		AsOf: asOfStr, FirstBondDate: bondsEarliestBondDate(lots, asOf),
		Series: series, CPISeries: cpiSeries,
	}
	if cacheKey != "" {
		if encoded, err := json.Marshal(resp); err == nil {
			encoded = append(encoded, '\n')
			h.s.analytics.bondSeries.put(cacheKey, encoded)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(encoded)
			return
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *bondsHandlers) handleLotSeries(w http.ResponseWriter, r *http.Request) {
	lotID, ok := pathID(r, "lot_id")
	if !ok {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	asOf, ok := bondsParseAsOfOr400(w, r.URL.Query().Get("as_of"))
	if !ok {
		return
	}
	ctx := r.Context()
	lot, err := bondsPkg.GetBondLot(ctx, h.readQueries(), lotID)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if lot == nil {
		writeJSONDetail(w, http.StatusNotFound, "Bond lot not found")
		return
	}
	cpiMap, err := bondsPkg.GetCPIMap(ctx, h.readQueries())
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	overrides, err := bondsPkg.GetBondPeriodRatesByLot(ctx, h.readQueries(), lotID)
	if err != nil {
		writeJSONDetail(w, http.StatusInternalServerError, err.Error())
		return
	}
	points := bondsPkg.GenerateBondSeries(*lot, lot.PurchaseDate, asOf, cpiMap, overrides)
	resp := bondsSeriesResponse{
		LotID: lot.ID, EmissionCode: lot.EmissionCode, SeriesType: string(lot.SeriesType),
		AsOf:     asOf.Format(bondsDateLayout),
		NetValue: make([]bondsPointValue, 0, len(points)), GrossValue: make([]bondsPointValue, 0, len(points)),
		CostBasis: make([]bondsPointValue, 0, len(points)), NetProfit: make([]bondsPointValue, 0, len(points)),
	}
	for _, pt := range points {
		t := pt.Date.Format(bondsDateLayout)
		resp.NetValue = append(resp.NetValue, bondsPointValue{Time: t, Value: bondsScaled100ToFloat(pt.EarlyRedemptionNetValueMinor)})
		resp.GrossValue = append(resp.GrossValue, bondsPointValue{Time: t, Value: bondsScaled100ToFloat(pt.GrossValueMinor)})
		resp.CostBasis = append(resp.CostBasis, bondsPointValue{Time: t, Value: bondsScaled100ToFloat(pt.CostBasisMinor)})
		resp.NetProfit = append(resp.NetProfit, bondsPointValue{Time: t, Value: bondsScaled100ToFloat(pt.NetProfitMinor)})
	}
	writeJSON(w, http.StatusOK, resp)
}

// RegisterBondsRoutes registers all /bonds* routes and templates on s.
func RegisterBondsRoutes(s *Server, mgr *db.DBManager) {
	s.setDBManager(mgr)
	ts := s.Templates()
	pages := []struct {
		name  string
		files []string
	}{
		{"bonds_index", []string{"templates/bonds/index.html", "templates/bonds/partials/overview_content.html"}},
		{"bonds_detail", []string{"templates/bonds/detail.html", "templates/bonds/partials/detail_content.html"}},
		{"bonds_crud", crudTemplateFiles},
	}
	for _, page := range pages {
		if err := ts.RegisterPage(page.name, page.files...); err != nil {
			panic(fmt.Sprintf("pingfin web: register bond page %s: %v", page.name, err))
		}
	}

	h := &bondsHandlers{s: s, mgr: mgr}
	s.HandleFunc("GET /bonds", h.handleOverview)
	s.HandleFunc("POST /bonds/purchases", h.handleCreatePurchase)
	s.HandleFunc("POST /bonds/purchases/{lot_id}/edit", h.handleEditPurchase)
	s.HandleFunc("POST /bonds/purchases/{lot_id}/delete", h.handleDeletePurchase)
	s.HandleFunc("DELETE /bonds/purchases/{lot_id}", h.handleDeletePurchase)
	s.HandleFunc("POST /bonds/redemptions", h.handleCreateRedemptionCRUD)
	s.HandleFunc("POST /bonds/purchases/{lot_id}/redemptions", h.handleCreateRedemptionForLot)
	s.HandleFunc("POST /bonds/redemptions/{redemption_id}/delete", h.handleDeleteRedemption)
	s.HandleFunc("DELETE /bonds/redemptions/{redemption_id}", h.handleDeleteRedemption)
	s.HandleFunc("POST /bonds/cpi", h.handleSaveCPI)
	s.HandleFunc("POST /bonds/cpi/{year_month}/delete", h.handleDeleteCPI)
	s.HandleFunc("DELETE /bonds/cpi/{year_month}", h.handleDeleteCPI)
	s.HandleFunc("GET /bonds/portfolio-series.json", h.handlePortfolioSeries)
	s.HandleFunc("GET /bonds/{lot_id}/series.json", h.handleLotSeries)
	s.HandleFunc("GET /bonds/{lot_id}", h.handleDetail)
}
