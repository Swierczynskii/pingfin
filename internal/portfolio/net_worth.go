// Net worth aggregation: Go port of the Python prototype's portfolio/net_worth.py.
//
// Combines derived brokerage cash (from transactions) and manual
// cash_balances snapshots, investment positions / performance series
// (ComputeReport / GetPerformanceSeries), and Polish treasury bond
// early-redemption net valuations (internal/bonds) into a daily net
// worth history (PLN or USD), a dashboard snapshot with treemap/donut
// allocation, and freshness metadata.
//
// Bond valuations use bonds.BuildBondCPIMap (MF preliminary January CPI
// substituted for GUS-sourced January rows). LoadCPIMonthlyMap uses the
// RAW cpi_monthly readings, exactly like the Python dashboard routes.
//
// All money math uses shopspring/decimal via internal/money helpers and
// the package quantizers; float64 appears only in treemap/donut geometry
// (mirroring the Python float layout) and in the CPI pow factor.
package portfolio

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/bonds"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
)

// AssetCategory is a net-worth pillar.
type AssetCategory string

// Net worth pillars (AssetCategory literals in net_worth.py).
const (
	CategoryInvestments AssetCategory = "INVESTMENTS"
	CategoryBonds       AssetCategory = "BONDS"
	CategoryCash        AssetCategory = "CASH"
)

// TreemapMaxTiles mirrors TREEMAP_MAX_TILES: tiles beyond this collapse
// into a single grouped "Other" tile.
const TreemapMaxTiles = 10

// TreemapAspectRatio mirrors TREEMAP_ASPECT_RATIO (virtual 240x100 canvas).
const TreemapAspectRatio = 2.4

// Donut geometry mirrors DONUT_VIEWBOX_SIZE / DONUT_OUTER_RADIUS / DONUT_INNER_RADIUS.
const (
	DonutViewboxSize = 240.0
	DonutOuterRadius = 104.0
	DonutInnerRadius = 66.0
)

// PaletteTokens mirrors PALETTE_TOKENS.
var PaletteTokens = []string{
	"--color-series-indigo",
	"--color-series-celadon",
	"--color-series-ochre",
	"--color-series-slate",
	"--color-series-plum",
	"--color-series-terracotta",
}

var investmentColorTokens = []string{
	"--color-series-indigo",
	"--color-series-indigo-2",
	"--color-series-indigo-3",
	"--color-series-indigo-4",
	"--color-series-indigo-5",
	"--color-series-indigo-6",
	"--color-series-indigo-7",
	"--color-series-indigo-8",
}

var bondColorTokens = []string{
	"--color-series-plum",
	"--color-series-plum-2",
	"--color-series-plum-3",
}

var cashColorTokens = []string{
	"--color-series-ochre",
	"--color-series-ochre-2",
	"--color-series-ochre-3",
}

var currencyColorTokens = map[string]string{
	"PLN": "--color-series-ochre",
	"USD": "--color-series-indigo",
	"EUR": "--color-series-celadon",
}

var wrapperColorTokens = map[string]string{
	"STANDARD": "--color-series-indigo",
	"IKE":      "--color-series-celadon",
	"IKZE":     "--color-series-ochre",
	"OKI":      "--color-series-plum",
}

var allocationFallbackTokens = []string{
	"--color-series-slate",
	"--color-series-terracotta",
	"--color-series-plum-2",
	"--color-series-ochre-2",
	"--color-series-indigo-5",
}

func allocationFallbackColor(key string) string {
	h := 0
	for i := 0; i < len(key); i++ {
		h = (h*31 + int(key[i])) % len(allocationFallbackTokens)
	}
	if h < 0 {
		h = -h
	}
	return allocationFallbackTokens[h]
}

func currencyColorToken(code string) string {
	if tok, ok := currencyColorTokens[code]; ok {
		return tok
	}
	return allocationFallbackColor(code)
}

func wrapperColorToken(wrapper string) string {
	if tok, ok := wrapperColorTokens[wrapper]; ok {
		return tok
	}
	return allocationFallbackColor(wrapper)
}

func normalizeAllocationWrapper(raw string) string {
	w := strings.ToUpper(strings.TrimSpace(raw))
	if taxWrappers[w] {
		return w
	}
	return "STANDARD"
}

func normalizeAllocationCurrency(raw string) string {
	c := strings.ToUpper(strings.TrimSpace(raw))
	if c == "" {
		return "PLN"
	}
	return c
}

type categoryMeta struct {
	label      string
	href       string
	colorToken string
}

var categoryMetaByID = map[AssetCategory]categoryMeta{
	CategoryInvestments: {"Investments", "/investments", "--color-series-indigo"},
	CategoryBonds:       {"Treasury Bonds", "/bonds", "--color-series-plum"},
	CategoryCash:        {"Cash & Deposits", "/cash-balances", "--color-series-ochre"},
}

var categoryOrder = []AssetCategory{CategoryInvestments, CategoryBonds, CategoryCash}

type NetWorthCategoryBreakdown struct {
	Category   AssetCategory   `json:"category"`
	Label      string          `json:"label"`
	Value      decimal.Decimal `json:"value"`
	WeightPct  decimal.Decimal `json:"weight_pct"`
	Count      int             `json:"count"`
	Href       string          `json:"href"`
	ColorToken string          `json:"color_token"`
}

type TreemapTile struct {
	ID            string          `json:"id"`
	Label         string          `json:"label"`
	Subtitle      string          `json:"subtitle"`
	Category      AssetCategory   `json:"category"`
	CategoryLabel string          `json:"category_label"`
	Value         decimal.Decimal `json:"value"`
	WeightPct     decimal.Decimal `json:"weight_pct"`
	Href          string          `json:"href"`
	ColorToken    string          `json:"color_token"`
	PaletteIndex  int             `json:"palette_index"`
	X             float64         `json:"x"`
	Y             float64         `json:"y"`
	Width         float64         `json:"width"`
	Height        float64         `json:"height"`
	GroupedCount  int             `json:"grouped_count"`
	LotCount      int             `json:"lot_count"`
}

type DonutSlice struct {
	ID            string          `json:"id"`
	Label         string          `json:"label"`
	Subtitle      string          `json:"subtitle"`
	Category      AssetCategory   `json:"category"`
	CategoryLabel string          `json:"category_label"`
	Value         decimal.Decimal `json:"value"`
	WeightPct     decimal.Decimal `json:"weight_pct"`
	Href          string          `json:"href"`
	ColorToken    string          `json:"color_token"`
	PathD         string          `json:"path_d"`
	StartAngleDeg float64         `json:"start_angle_deg"`
	EndAngleDeg   float64         `json:"end_angle_deg"`
	GroupedCount  int             `json:"grouped_count"`
	LotCount      int             `json:"lot_count"`
}

type AllocationSlice struct {
	ID            string          `json:"id"`
	Label         string          `json:"label"`
	Value         decimal.Decimal `json:"value"`
	WeightPct     decimal.Decimal `json:"weight_pct"`
	Href          string          `json:"href"`
	ColorToken    string          `json:"color_token"`
	PathD         string          `json:"path_d"`
	StartAngleDeg float64         `json:"start_angle_deg"`
	EndAngleDeg   float64         `json:"end_angle_deg"`
}

// FreshnessInfo holds market-data, NBP FX, ETL sync, and CPI freshness.
type FreshnessInfo struct {
	LatestMarketPriceDate *time.Time `json:"latest_market_price_date"`
	LatestFXRateDate      *time.Time `json:"latest_fx_rate_date"`
	LatestETLFinishedAt   *string    `json:"latest_etl_finished_at"`
	LatestETLStatus       *string    `json:"latest_etl_status"`
	LatestETLJobType      *string    `json:"latest_etl_job_type"`
	MissingCPILotsCount   int        `json:"missing_cpi_lots_count"`
	MissingFXCurrencies   []string   `json:"missing_fx_currencies"`
}

// NetWorthHistoryPoint is one dated observation in the history series.
// CostBasis is nominal (cash + investment cost + bond cost).
type NetWorthHistoryPoint struct {
	Date        time.Time        `json:"date"`
	Total       decimal.Decimal  `json:"total"`
	Cash        decimal.Decimal  `json:"cash"`
	Investments decimal.Decimal  `json:"investments"`
	Bonds       decimal.Decimal  `json:"bonds"`
	CostBasis   decimal.Decimal  `json:"cost_basis"`
	TwrPct      *decimal.Decimal `json:"twr_pct,omitempty"`
}

// NetWorthSnapshot is the complete dashboard payload (compute_net_worth_snapshot).
type NetWorthSnapshot struct {
	AsOfDate           time.Time         `json:"as_of_date"`
	ReportingCurrency  ReportingCurrency `json:"reporting_currency"`
	TotalNetWorth      decimal.Decimal   `json:"total_net_worth"`
	CashTotal          decimal.Decimal   `json:"cash_total"`
	InvestmentsTotal   decimal.Decimal   `json:"investments_total"`
	BondsTotal         decimal.Decimal   `json:"bonds_total"`
	DeltaAmount        *decimal.Decimal  `json:"delta_amount"`
	DeltaPct           *decimal.Decimal  `json:"delta_pct"`
	DeltaReferenceDate *time.Time        `json:"delta_reference_date"`
	// Whole-portfolio (investments + bonds + cash) time-weighted
	// return and its annualized CAGR, as decimal fractions (pin-p4ea).
	// Nil when undefined (empty/zero/short history) — rendered as "—".
	TWR               *decimal.Decimal            `json:"twr"`
	CAGR              *decimal.Decimal            `json:"cagr"`
	Categories        []NetWorthCategoryBreakdown `json:"categories"`
	PillarBreakdown   []AllocationSlice           `json:"pillar_breakdown"`
	CurrencyBreakdown []AllocationSlice           `json:"currency_breakdown"`
	WrapperBreakdown  []AllocationSlice           `json:"wrapper_breakdown"`
	TreemapTiles      []TreemapTile               `json:"treemap_tiles"`
	DonutSlices       []DonutSlice                `json:"donut_slices"`
	Freshness         FreshnessInfo               `json:"freshness"`
	HasData           bool                        `json:"has_data"`
	DBAvailable       bool                        `json:"db_available"`
}

// NetWorthOptions mirrors the keyword options of compute_net_worth_history /
// compute_net_worth_snapshot. Empty currency selects PLN; nil AsOfDate
// selects today (date only, UTC).
type NetWorthOptions struct {
	ReportingCurrency string
	AsOfDate          *time.Time
	Now               func() time.Time
}

// LoadCPIMonthlyMap loads the RAW recorded monthly YoY CPI readings
// (YYYY-MM -> yoy_bps), with no MF preliminary January substitution.
// Mirrors load_cpi_monthly_map. Returns an empty (non-nil) map when the
// table has no rows or q is nil.
func LoadCPIMonthlyMap(ctx context.Context, q *sqlcdb.Queries) (map[string]int64, error) {
	if q == nil {
		return map[string]int64{}, nil
	}
	rows, err := q.ListCpiMonthlyAsc(ctx)
	if err != nil {
		return nil, fmt.Errorf("list cpi monthly: %w", err)
	}
	out := make(map[string]int64, len(rows))
	for _, r := range rows {
		out[r.YearMonth] = r.YoyBps
	}
	return out, nil
}

// --- internal loaded data -------------------------------------------------

type cashKey struct {
	accountID int64
	currency  string
}

type cashSeries struct {
	accountName string
	dates       []time.Time
	balances    []decimal.Decimal
}

type cashBucket struct {
	accountID   int64
	accountName string
	currency    string
	asOfDate    time.Time
	balance     decimal.Decimal
}

type netWorthData struct {
	fx          *fxConverter
	asOf        time.Time
	currency    ReportingCurrency
	cashHistory map[cashKey]cashSeries
	// manualCashKeys marks cashHistory keys backed by manual
	// cash_balances snapshots (vs derived from brokerage transactions);
	// whole-portfolio external flows treat the two differently
	// (pin-p4ea). flowTxs are the transactions behind the derived keys.
	manualCashKeys map[cashKey]bool
	flowTxs        []txRow
	bondLots       []bonds.BondLot
	bondEvaluators []*bonds.BondLotEvaluator // parallel to bondLots; schedules precomputed once per load
	bondCPIMap     map[string]int64
	bondOverrides  map[int64]map[int64]int64
}

var cashFundingTxTypes = map[string]bool{
	"DEPOSIT": true, "WITHDRAWAL": true, "FX_IN": true, "FX_OUT": true,
}

func minorOf(d decimal.Decimal) int64 {
	// Shift(2) is exact multiplication by 100 (ScaleMinor) via the
	// exponent only, avoiding a big.Int multiply per transaction field.
	return d.Shift(2).Round(0).IntPart()
}

// transactionCashDeltaMinor mirrors _transaction_cash_delta_minor.
func transactionCashDeltaMinor(txType string, grossMinor, feeMinor, taxMinor, netMinor int64) int64 {
	switch txType {
	case "BUY":
		if netMinor < 0 {
			return netMinor
		}
		if grossMinor != 0 {
			return -(abs64(grossMinor) + feeMinor + taxMinor)
		}
		return -abs64(netMinor)
	case "SELL":
		if netMinor != 0 {
			return abs64(netMinor)
		}
		if v := abs64(grossMinor) - feeMinor - taxMinor; v > 0 {
			return v
		}
		return 0
	case "DEPOSIT", "FX_IN", "INTEREST":
		if netMinor != 0 {
			return abs64(netMinor)
		}
		return abs64(grossMinor)
	case "WITHDRAWAL", "FX_OUT":
		if netMinor != 0 {
			return -abs64(netMinor)
		}
		return -abs64(grossMinor)
	case "DIVIDEND":
		if netMinor != 0 {
			return abs64(netMinor)
		}
		if v := abs64(grossMinor) - feeMinor - taxMinor; v > 0 {
			return v
		}
		return 0
	case "DIVIDEND_REVERSAL":
		if netMinor != 0 {
			return -abs64(netMinor)
		}
		if v := abs64(grossMinor) - feeMinor - taxMinor; v > 0 {
			return -v
		}
		return 0
	case "FEE":
		if netMinor != 0 {
			return -abs64(netMinor)
		}
		if feeMinor > 0 {
			return -feeMinor
		}
		return -abs64(grossMinor)
	case "TAX":
		if netMinor != 0 {
			return -abs64(netMinor)
		}
		if taxMinor > 0 {
			return -taxMinor
		}
		return -abs64(grossMinor)
	case "ADJUSTMENT":
		return netMinor
	}
	return 0
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// derivedBrokerageCashSeries mirrors _query_derived_brokerage_cash_series.
// txs are all <= asOf (loadTransactions bound). Keys in excluded (manual
// cash keys) are skipped.
func derivedBrokerageCashSeries(txs []txRow, activeTypes map[int64]string, excluded map[cashKey]bool) map[cashKey]cashSeries {
	names := map[cashKey]string{}
	hasFunding := map[cashKey]bool{}
	daily := map[cashKey]map[time.Time]int64{}
	for _, tx := range txs {
		if activeTypes[tx.accountID] != "BROKERAGE" {
			continue
		}
		key := cashKey{tx.accountID, tx.currency}
		if excluded[key] {
			continue
		}
		names[key] = tx.accountName
		if cashFundingTxTypes[tx.txType] {
			hasFunding[key] = true
		}
		delta := transactionCashDeltaMinor(tx.txType, minorOf(tx.grossAmount), minorOf(tx.fee), minorOf(tx.tax), minorOf(tx.netAmount))
		if delta != 0 {
			byDate, ok := daily[key]
			if !ok {
				byDate = map[time.Time]int64{}
				daily[key] = byDate
			}
			byDate[dateOnly(tx.tradeDate)] += delta
		}
	}
	out := make(map[cashKey]cashSeries, len(daily))
	scale := decimal.NewFromInt(money.ScaleMinor)
	for key, byDate := range daily {
		if len(byDate) == 0 {
			continue
		}
		dates := make([]time.Time, 0, len(byDate))
		for d := range byDate {
			dates = append(dates, d)
		}
		sort.Slice(dates, func(i, j int) bool { return dates[i].Before(dates[j]) })
		running := int64(0)
		balances := make([]decimal.Decimal, 0, len(dates))
		allNonNegative := true
		for _, d := range dates {
			running += byDate[d]
			if running < 0 {
				allNonNegative = false
			}
			balances = append(balances, decimal.NewFromInt(running).Div(scale))
		}
		if !hasFunding[key] && !allNonNegative {
			continue
		}
		out[key] = cashSeries{accountName: names[key], dates: dates, balances: balances}
	}
	return out
}

// loadNetWorthData bulk-loads FX, cash (manual + derived), bonds, CPI map,
// and period overrides once, mirroring the Python read-only queries.
// Archived-account bond lots are excluded (Python LEFT JOIN ... IS NULL OR
// is_archived = 0).
// loadNetWorthDataShared bulk-loads the net-worth-only inputs (cash,
// bonds, CPI, overrides) reusing an optional shared reportData
// (fx converter, all accounts, and ALL-filtered transactions loaded
// once by the caller), avoiding duplicate queries when
// snapshot/history/report are computed in one request.
func loadNetWorthDataShared(ctx context.Context, q *sqlcdb.Queries, asOf time.Time, currency ReportingCurrency, shared *reportData) (*netWorthData, error) {
	var fx *fxConverter
	var allAccounts []sqlcdb.Account
	if shared != nil {
		fx = shared.fx
		allAccounts = shared.allAccounts
	} else {
		var err error
		fx, err = loadFXConverter(ctx, q, asOf)
		if err != nil {
			return nil, err
		}
		allAccounts, err = q.ListAccounts(ctx)
		if err != nil {
			return nil, fmt.Errorf("list accounts: %w", err)
		}
	}
	archived := map[int64]bool{}
	activeTypes := map[int64]string{}
	for _, a := range allAccounts {
		if a.IsArchived != 0 {
			archived[a.ID] = true
		} else {
			activeTypes[a.ID] = a.AccountType
		}
	}

	// Manual cash balances (ListCashBalances has no date/archived filter;
	// applied in memory to mirror _query_cash_history).
	cashRows, err := q.ListCashBalances(ctx)
	if err != nil {
		return nil, fmt.Errorf("list cash balances: %w", err)
	}
	type manualRow struct {
		name    string
		date    time.Time
		balance decimal.Decimal
		id      int64
	}
	manual := map[cashKey][]manualRow{}
	manualNames := map[cashKey]string{}
	for _, r := range cashRows {
		if archived[r.AccountID] {
			continue
		}
		d, err := parseDate(r.AsOfDate)
		if err != nil {
			return nil, err
		}
		if d.After(asOf) {
			continue
		}
		key := cashKey{r.AccountID, r.Currency}
		manual[key] = append(manual[key], manualRow{name: r.AccountName, date: d, balance: money.ScaledIntToDecimal(r.BalanceMinor, money.ScaleMinor), id: r.ID})
		manualNames[key] = r.AccountName
	}
	cashHistory := make(map[cashKey]cashSeries, len(manual))
	for key, rows := range manual {
		sort.SliceStable(rows, func(i, j int) bool {
			if !rows[i].date.Equal(rows[j].date) {
				return rows[i].date.Before(rows[j].date)
			}
			return rows[i].id < rows[j].id
		})
		s := cashSeries{accountName: manualNames[key]}
		for _, row := range rows {
			if len(s.dates) > 0 && s.dates[len(s.dates)-1].Equal(row.date) {
				s.balances[len(s.balances)-1] = row.balance
			} else {
				s.dates = append(s.dates, row.date)
				s.balances = append(s.balances, row.balance)
			}
		}
		cashHistory[key] = s
	}

	// Derived brokerage cash for keys without a manual series.
	var txs []txRow
	if shared != nil {
		txs = shared.txs
	} else {
		var err error
		txs, err = loadTransactions(ctx, q, asOf, nil, "ALL", nil)
		if err != nil {
			return nil, err
		}
	}
	excluded := make(map[cashKey]bool, len(cashHistory))
	for k := range cashHistory {
		excluded[k] = true
	}
	for k, s := range derivedBrokerageCashSeries(txs, activeTypes, excluded) {
		cashHistory[k] = s
	}

	// Bonds (early-redemption net valuations need the MF-prelim CPI map).
	lots, err := bonds.ListBondLots(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list bond lots: %w", err)
	}
	filtered := make([]bonds.BondLot, 0, len(lots))
	for _, lot := range lots {
		if lot.AccountID != nil && archived[*lot.AccountID] {
			continue
		}
		filtered = append(filtered, lot)
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		if !filtered[i].PurchaseDate.Equal(filtered[j].PurchaseDate) {
			return filtered[i].PurchaseDate.Before(filtered[j].PurchaseDate)
		}
		return filtered[i].ID < filtered[j].ID
	})

	bondCPIMap, err := bonds.GetCPIMap(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list cpi monthly: %w", err)
	}

	overrides, err := bonds.ListBondPeriodRates(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list bond period rates: %w", err)
	}

	evaluators := make([]*bonds.BondLotEvaluator, len(filtered))
	for i, lot := range filtered {
		evaluators[i] = bonds.NewBondLotEvaluator(lot, bonds.ValuateOptions{
			CPIMonthly: bondCPIMap, PeriodRateOverrides: overrides[lot.ID],
			IncludeMaturityProjection: false,
		})
	}

	manualKeys := make(map[cashKey]bool, len(manual))
	for k := range manual {
		manualKeys[k] = true
	}
	return &netWorthData{
		fx:             fx,
		asOf:           asOf,
		currency:       currency,
		cashHistory:    cashHistory,
		manualCashKeys: manualKeys,
		flowTxs:        txs,
		bondLots:       filtered,
		bondEvaluators: evaluators,
		bondCPIMap:     bondCPIMap,
		bondOverrides:  overrides,
	}, nil
}

func (d *netWorthData) latestCashBuckets() []cashBucket {
	buckets := make([]cashBucket, 0, len(d.cashHistory))
	for key, s := range d.cashHistory {
		if len(s.dates) == 0 {
			continue
		}
		i := len(s.dates) - 1
		buckets = append(buckets, cashBucket{accountID: key.accountID, accountName: s.accountName, currency: key.currency, asOfDate: s.dates[i], balance: s.balances[i]})
	}
	sort.Slice(buckets, func(i, j int) bool {
		if li, lj := strings.ToLower(buckets[i].accountName), strings.ToLower(buckets[j].accountName); li != lj {
			return li < lj
		}
		return buckets[i].currency < buckets[j].currency
	})
	return buckets
}

func bisectRight(dates []time.Time, d time.Time) int {
	return sort.Search(len(dates), func(i int) bool { return dates[i].After(d) }) - 1
}

// --- history ---------------------------------------------------------------

func sampleDatesForHistory(earliest, asOf time.Time, anchors map[time.Time]bool) []time.Time {
	set := map[time.Time]bool{}
	for d := range anchors {
		if !d.Before(earliest) && !d.After(asOf) {
			set[d] = true
		}
	}
	set[earliest] = true
	set[asOf] = true
	deltaRef := asOf.AddDate(0, 0, -30)
	if !deltaRef.Before(earliest) && !deltaRef.After(asOf) {
		set[deltaRef] = true
	}
	totalDays := int(asOf.Sub(earliest).Hours() / 24)
	step := 1
	if totalDays > 180 && totalDays <= 730 {
		step = 7
	} else if totalDays > 730 {
		step = 14
	}
	for cursor := earliest; !cursor.After(asOf); cursor = cursor.AddDate(0, 0, step) {
		set[cursor] = true
	}
	out := make([]time.Time, 0, len(set))
	for d := range set {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out
}

type bondSeriesData struct {
	lot      bonds.BondLot
	purchase time.Time // dateOnly(lot.PurchaseDate), precomputed
	eval     *bonds.BondLotEvaluator
}

func (d *netWorthData) buildHistoryWith(invPoints []PerformancePoint) []NetWorthHistoryPoint {
	anchors := map[time.Time]bool{}
	for _, s := range d.cashHistory {
		for _, dt := range s.dates {
			anchors[dt] = true
		}
	}
	for _, pt := range invPoints {
		anchors[dateOnly(pt.Date)] = true
	}
	active := make([]bondSeriesData, 0, len(d.bondLots))
	for i, lot := range d.bondLots {
		purchase := dateOnly(lot.PurchaseDate)
		if !purchase.After(d.asOf) {
			active = append(active, bondSeriesData{lot: lot, purchase: purchase, eval: d.bondEvaluators[i]})
			anchors[purchase] = true
			for _, red := range lot.Redemptions {
				if rd := dateOnly(red.RedemptionDate); !rd.After(d.asOf) {
					anchors[rd] = true
				}
			}
		}
	}
	if len(anchors) == 0 {
		return []NetWorthHistoryPoint{}
	}
	var earliest time.Time
	for dt := range anchors {
		if earliest.IsZero() || dt.Before(earliest) {
			earliest = dt
		}
	}
	timeline := sampleDatesForHistory(earliest, d.asOf, anchors)

	// Python precomputes a daily bond series per lot and bisects it. The
	// timeline is sparse (anchors + 1/7/14-day sampling), so valuating each
	// lot only at timeline dates yields identical values (daily series
	// points are per-day valuations) at a fraction of the cost. Each lot's
	// schedule (period dates/rates/compounded bases) is precomputed once in
	// its BondLotEvaluator at load time, so each timeline valuation is O(1)
	// periods instead of a full re-valuation from purchase.

	invDates := make([]time.Time, len(invPoints))
	invValues := make([]decimal.Decimal, len(invPoints))
	invCosts := make([]decimal.Decimal, len(invPoints))
	for i, pt := range invPoints {
		invDates[i] = dateOnly(pt.Date)
		invValues[i] = pt.Value
		invCosts[i] = pt.CostBasis
	}

	result := make([]NetWorthHistoryPoint, 0, len(timeline))
	for _, cur := range timeline {
		cashVal := decZero
		for key, s := range d.cashHistory {
			if idx := bisectRight(s.dates, cur); idx >= 0 {
				if d.currency == CurrencyPLN && key.currency == "PLN" {
					// Identity conversion of an already-grosz-exact balance.
					cashVal = cashVal.Add(s.balances[idx])
				} else {
					cashVal = cashVal.Add(quantizeMoney(d.fx.convert(s.balances[idx], key.currency, string(d.currency), cur, nil)))
				}
			}
		}
		cashVal = quantizeMoney(cashVal)

		invVal, invCost := decZero, decZero
		if idx := bisectRight(invDates, cur); idx >= 0 {
			invVal = quantizeMoney(invValues[idx])
			invCost = quantizeMoney(invCosts[idx])
		}

		bondsVal, bondsCost := decZero, decZero
		var netMinorSum, costMinorSum int64
		plnReporting := d.currency == CurrencyPLN
		for _, sd := range active {
			if cur.Before(sd.purchase) {
				continue
			}
			val := sd.eval.Valuate(cur)
			if plnReporting {
				// Identity FX: accumulate exact grosze, convert once.
				netMinorSum += val.EarlyRedemptionNetValueMinor
				costMinorSum += val.CostBasisMinor
				continue
			}
			if val.EarlyRedemptionNetValueMinor != 0 {
				lotPln := decimal.NewFromInt(val.EarlyRedemptionNetValueMinor).Shift(-2)
				bondsVal = bondsVal.Add(quantizeMoney(d.fx.convert(lotPln, "PLN", string(d.currency), cur, nil)))
			}
			if val.CostBasisMinor != 0 {
				costPln := decimal.NewFromInt(val.CostBasisMinor).Shift(-2)
				bondsCost = bondsCost.Add(quantizeMoney(d.fx.convert(costPln, "PLN", string(d.currency), cur, nil)))
			}
		}
		if plnReporting {
			bondsVal = decimal.NewFromInt(netMinorSum).Shift(-2)
			bondsCost = decimal.NewFromInt(costMinorSum).Shift(-2)
		}
		bondsVal = quantizeMoney(bondsVal)
		bondsCost = quantizeMoney(bondsCost)

		result = append(result, NetWorthHistoryPoint{
			Date:        cur,
			Total:       quantizeMoney(cashVal.Add(invVal).Add(bondsVal)),
			Cash:        cashVal,
			Investments: invVal,
			Bonds:       bondsVal,
			CostBasis:   quantizeMoney(cashVal.Add(invCost).Add(bondsCost)),
		})
	}
	return result
}

// ComputeNetWorthHistory mirrors compute_net_worth_history. A nil q
// (unavailable DB) yields an empty slice, matching Python's missing-DB path.
func ComputeNetWorthHistory(ctx context.Context, q *sqlcdb.Queries, opts NetWorthOptions) ([]NetWorthHistoryPoint, error) {
	if q == nil {
		return []NetWorthHistoryPoint{}, nil
	}
	now := resolveNow(opts.Now)
	asOf := normalizeAsOfAt(opts.AsOfDate, now)
	currency := normalizeReportingCurrency(opts.ReportingCurrency)
	d, err := loadReportData(ctx, q, asOf, now, nil, "ALL")
	if err != nil {
		return nil, err
	}
	data, err := loadNetWorthDataShared(ctx, q, asOf, currency, d)
	if err != nil {
		return nil, err
	}
	_, invPoints, err := computeReportFromData(ctx, q, d, ReportOptions{ReportingCurrency: string(currency), AsOfDate: opts.AsOfDate, Now: opts.Now})
	if err != nil {
		return nil, err
	}
	return data.buildHistoryWith(invPoints), nil
}

// --- whole-portfolio performance (pin-p4ea) ---------------------------------
//
// External cash flows cross the boundary of the whole tracked
// portfolio (investments + bonds + cash). Internal moves never do:
// buys/sells/dividends/fees between derived brokerage cash and
// holdings, FX_IN/FX_OUT conversions between cash currencies, and
// income already reflected in a cash pillar value are return, not
// flows. The external flows are therefore:
//
//   - derived brokerage cash keys: DEPOSIT (+) and WITHDRAWAL (-)
//     transactions only, converted at their trade date;
//   - brokerage/investment keys NOT backed by derived cash (a manual
//     cash_balances override for that currency, or no derived series
//     at all — e.g. a buy-only account whose derived cash would go
//     negative): investment cashflows from ledgerBook.applyTransaction
//     (buys +cost, sells/dividends/interest −proceeds/income, standalone
//     fees/taxes), because those purchases never debit a cash series
//     in the additive pillar model — the same treatment bond lots
//     already get. If the user also lowers a manual snapshot by the
//     buy amount on the same day, the −X snapshot delta and +X buy
//     flow cancel to zero automatically;
//   - manual cash_balances keys: the first snapshot as initial
//     funding, then each snapshot-to-snapshot delta (a manual series
//     has no ledger, so interest/accruals inside a delta are
//     indistinguishable from contributions — an accepted limitation);
//   - bond lots: purchase cost (+) on the purchase date and redemption
//     payout (-) on each redemption date, mirroring the additive
//     pillar model in which a purchase raises total net worth without
//     debiting any cash series (and vice versa for a redemption).
//
// Flows are bucketed onto the (sparse, anchor-inclusive) history
// timeline: every flow date is a history anchor, so a flow lands in
// the period ending on its own date. CalculateTWR chains the
// periods, including its pin-m5j4 zero-holdings guard (a standalone
// outflow on a zero-value day must not zero the cumulative return).

func (d *netWorthData) convertFlowAt(amount decimal.Decimal, fromCurrency string, date time.Time) decimal.Decimal {
	if amount.IsZero() {
		return decZero
	}
	return quantizeMoney(d.fx.convert(amount, fromCurrency, string(d.currency), date, nil))
}

func (d *netWorthData) wholePortfolioExternalFlows() map[time.Time]decimal.Decimal {
	flows := map[time.Time]decimal.Decimal{}
	add := func(date time.Time, amount decimal.Decimal) {
		if amount.IsZero() {
			return
		}
		dt := dateOnly(date)
		flows[dt] = flows[dt].Add(amount)
	}

	// Manual cash snapshots: initial funding + deltas.
	for key, s := range d.cashHistory {
		if !d.manualCashKeys[key] {
			continue
		}
		prev := decZero
		for i, dt := range s.dates {
			delta := s.balances[i].Sub(prev)
			add(dt, d.convertFlowAt(delta, key.currency, dt))
			prev = s.balances[i]
		}
	}

	// Transaction flows, split by how the (account, currency) cash
	// key is backed:
	//
	//   - Derived brokerage cash (key in cashHistory and not manual):
	//     DEPOSIT/WITHDRAWAL only — buys/sells/etc. move money between
	//     the derived cash series and holdings inside the total, and
	//     FX conversions are internal. Counting them would double-count.
	//   - Not backed by derived cash (manual override key, or missing
	//     from cashHistory entirely — buy-only accounts whose derived
	//     series is omitted, or a currency with trades but no cash
	//     series): a BUY raises the investments pillar without
	//     debiting any cash series, so its ledger external flow counts
	//     as an inflow into the pillar (additive-pillar model, same as
	//     bond purchases below); sells/dividends/interest symmetrically
	//     leave it. DEPOSIT/WITHDRAWAL return 0 from applyTransaction:
	//     for manual keys the snapshot delta above already captures
	//     them, and for missing keys no cash pillar moved.
	book := newLedgerBook(d.fx, d.currency, nil)
	for _, tx := range d.flowTxs {
		key := cashKey{tx.accountID, tx.currency}
		_, inHistory := d.cashHistory[key]
		if inHistory && !d.manualCashKeys[key] {
			if tx.txType != "DEPOSIT" && tx.txType != "WITHDRAWAL" {
				continue
			}
			deltaMinor := transactionCashDeltaMinor(tx.txType, minorOf(tx.grossAmount), minorOf(tx.fee), minorOf(tx.tax), minorOf(tx.netAmount))
			if deltaMinor == 0 {
				continue
			}
			add(tx.tradeDate, d.convertFlowAt(decimal.NewFromInt(deltaMinor).Shift(-2), tx.currency, dateOnly(tx.tradeDate)))
			continue
		}
		extCF, _ := book.applyTransaction(tx)
		if !extCF.IsZero() {
			add(tx.tradeDate, quantizeMoney(extCF))
		}
	}

	// Bond purchases (+) and redemption payouts (-).
	for _, lot := range d.bondLots {
		purchase := dateOnly(lot.PurchaseDate)
		if purchase.After(d.asOf) {
			continue
		}
		costPln := decimal.NewFromInt(lot.Quantity * lot.PurchasePriceMinor).Shift(-2)
		add(purchase, d.convertFlowAt(costPln, "PLN", purchase))
		for _, red := range lot.Redemptions {
			rd := dateOnly(red.RedemptionDate)
			if rd.After(d.asOf) {
				continue
			}
			var payoutPln decimal.Decimal
			if red.PayoutNetMinor != nil {
				payoutPln = decimal.NewFromInt(*red.PayoutNetMinor).Shift(-2)
			} else {
				// No recorded payout: value exactly the redeemed
				// quantity on the redemption date. Valuating on rd
				// itself (rather than differencing rd-1 vs rd) applies
				// the maturity rules on the maturity date — no
				// early-redemption fee once matured, and OTS interest
				// included instead of the pre-maturity nominal-only
				// value — and each same-day redemption is valued
				// independently, so multiple redemptions on one date
				// never double-count a shared before/after drop.
				qty := red.Quantity
				v := bonds.ValuateBondLotWithOptions(lot, rd, bonds.ValuateOptions{
					CPIMonthly: d.bondCPIMap, PeriodRateOverrides: d.bondOverrides[lot.ID],
					QuantityOverride: &qty, IncludeMaturityProjection: false,
					OmitPeriodBreakdown: true,
				})
				if v.EarlyRedemptionNetValueMinor > 0 {
					payoutPln = decimal.NewFromInt(v.EarlyRedemptionNetValueMinor).Shift(-2)
				}
			}
			add(rd, d.convertFlowAt(payoutPln.Neg(), "PLN", rd))
		}
	}
	return flows
}

// wholePortfolioPerformanceFromFlows chains history totals with the
// per-date external flows into whole-portfolio TWR and CAGR (decimal
// fractions). CAGR mirrors the /investments guard (report.go): it is
// nil for a zero-length horizon or a non-positive growth base, and
// both values are nil when TWR has no active period (empty history,
// all-zero values, or only standalone outflows on zero-value days).
func attachWholePortfolioTWRSeries(history []NetWorthHistoryPoint, periods []TwrPeriod) {
	cumulative := decOne
	priorValue := decZero
	hasActive := false
	for i, period := range periods {
		endVal := period.EndingValue
		cf := period.NetCashFlow
		if priorValue.GreaterThan(decZero) {
			preCfVal := endVal.Sub(cf)
			if preCfVal.GreaterThanOrEqual(decZero) {
				cumulative = cumulative.Mul(preCfVal.Div(priorValue))
				hasActive = true
			}
		} else if cf.GreaterThan(decZero) && endVal.GreaterThan(decZero) {
			cumulative = cumulative.Mul(endVal.Div(cf))
			hasActive = true
		}
		priorValue = endVal
		if hasActive && i < len(history) {
			pct := quantizePct(cumulative.Sub(decOne).Mul(decHundred))
			history[i].TwrPct = &pct
		}
	}
}

func wholePortfolioPerformanceFromFlows(history []NetWorthHistoryPoint, flows map[time.Time]decimal.Decimal) (*decimal.Decimal, *decimal.Decimal) {
	if len(history) == 0 {
		return nil, nil
	}
	dates := make([]time.Time, 0, len(flows))
	for dt := range flows {
		dates = append(dates, dt)
	}
	sort.Slice(dates, func(i, j int) bool { return dates[i].Before(dates[j]) })

	periods := make([]TwrPeriod, 0, len(history))
	flowIdx := 0
	var prev time.Time
	for i, pt := range history {
		ptDate := dateOnly(pt.Date)
		cf := decZero
		for flowIdx < len(dates) && !dates[flowIdx].After(ptDate) {
			if i == 0 || dates[flowIdx].After(prev) {
				cf = cf.Add(flows[dates[flowIdx]])
			}
			flowIdx++
		}
		periods = append(periods, TwrPeriod{Date: ptDate, EndingValue: pt.Total, NetCashFlow: cf})
		prev = ptDate
	}
	attachWholePortfolioTWRSeries(history, periods)
	twr := CalculateTWR(periods)
	if twr == nil {
		return nil, nil
	}
	// CAGR horizon starts at the first active period — the date
	// capital first existed — not at history[0]. An inactive prefix
	// (zero-value points before funding, e.g. a zero beginning
	// snapshot or a standalone outflow on a zero-holdings day) is
	// skipped by CalculateTWR's chaining, so annualizing over it
	// would artificially deflate CAGR. "Active" mirrors
	// CalculateTWR's chaining exactly: either an initial deployment
	// (prior 0, cf > 0, end > 0 — active from that period's date) or
	// the first period chained off a positive prior value (active
	// from the prior period's date, when that value was observed).
	firstDate := dateOnly(history[0].Date)
	{
		priorValue := decZero
		var prevDate time.Time
		for _, p := range periods {
			activeFrom := time.Time{}
			if priorValue.GreaterThan(decZero) {
				if p.EndingValue.Sub(p.NetCashFlow).GreaterThanOrEqual(decZero) {
					activeFrom = prevDate
				}
			} else if p.NetCashFlow.GreaterThan(decZero) && p.EndingValue.GreaterThan(decZero) {
				activeFrom = p.Date
			}
			if !activeFrom.IsZero() {
				firstDate = activeFrom
				break
			}
			priorValue = p.EndingValue
			prevDate = p.Date
		}
	}
	var cagr *decimal.Decimal
	lastDate := dateOnly(history[len(history)-1].Date)
	if days := int(lastDate.Sub(firstDate).Hours() / 24); days > 0 {
		if decOne.Add(*twr).GreaterThan(decZero) {
			cagr = CalculateCAGR(decOne, decOne.Add(*twr), firstDate, lastDate)
		}
	}
	return twr, cagr
}

func (d *netWorthData) wholePortfolioPerformance(history []NetWorthHistoryPoint) (*decimal.Decimal, *decimal.Decimal) {
	return wholePortfolioPerformanceFromFlows(history, d.wholePortfolioExternalFlows())
}

// --- treemap / donut --------------------------------------------------------

type rawTreemapItem struct {
	id            string
	label         string
	subtitle      string
	category      AssetCategory
	categoryLabel string
	value         decimal.Decimal
	href          string
	colorToken    string
	paletteIndex  int
	groupedCount  int
	lotCount      int
}

func groupTreemapTail(sortedItems []rawTreemapItem, maxTiles int) []rawTreemapItem {
	if maxTiles < 2 || len(sortedItems) <= maxTiles {
		out := make([]rawTreemapItem, len(sortedItems))
		copy(out, sortedItems)
		return out
	}
	head := append([]rawTreemapItem{}, sortedItems[:maxTiles-1]...)
	tail := sortedItems[maxTiles-1:]
	tailValue := decZero
	catTotals := map[AssetCategory]decimal.Decimal{}
	catOrder := []AssetCategory{}
	for _, item := range tail {
		tailValue = tailValue.Add(item.value)
		if _, seen := catTotals[item.category]; !seen {
			catOrder = append(catOrder, item.category)
		}
		catTotals[item.category] = catTotals[item.category].Add(item.value)
	}
	// Python: max(cat_totals.items(), key=value) — first maximal in
	// insertion order wins ties.
	dominant := catOrder[0]
	for _, c := range catOrder[1:] {
		if catTotals[c].GreaterThan(catTotals[dominant]) {
			dominant = c
		}
	}
	meta := categoryMetaByID[dominant]
	names := make([]string, 0, len(tail))
	for _, item := range tail {
		names = append(names, item.label)
	}
	preview := strings.Join(names[:min(5, len(names))], ", ")
	if len(tail) > 5 {
		preview += "…"
	}
	other := rawTreemapItem{
		id: "treemap-other", label: "Other", subtitle: preview,
		category: dominant, categoryLabel: meta.label,
		value: quantizeMoney(tailValue), href: meta.href,
		colorToken: PaletteTokens[3], paletteIndex: 3, groupedCount: len(tail),
	}
	return append(head, other)
}

func paletteForCategory(cat AssetCategory) []string {
	switch cat {
	case CategoryBonds:
		return bondColorTokens
	case CategoryCash:
		return cashColorTokens
	default:
		return investmentColorTokens
	}
}

func assignCategoryShades(items []rawTreemapItem) []rawTreemapItem {
	counters := map[AssetCategory]int{}
	out := make([]rawTreemapItem, 0, len(items))
	for _, item := range items {
		if item.groupedCount > 1 {
			out = append(out, item)
			continue
		}
		shades := paletteForCategory(item.category)
		idx := counters[item.category]
		counters[item.category] = idx + 1
		shaded := item
		shaded.colorToken = shades[idx%len(shades)]
		shaded.paletteIndex = idx % len(shades)
		out = append(out, shaded)
	}
	return out
}

// worstFromStats computes the squarified-treemap worst aspect ratio
// over pre-aggregated row stats (sum/max/min), so the layout can
// trial-add a candidate area by updating the stats in O(1) instead of
// copying the row slice per iteration (pin-9293). Summation order
// matches the previous slice-based computation exactly.
func worstFromStats(rowSum, maxArea, minArea, sideLength float64) float64 {
	if sideLength <= 0 || rowSum <= 0 {
		return math.Inf(1)
	}
	sideSq := sideLength * sideLength
	sumSq := rowSum * rowSum
	return math.Max((sideSq*maxArea)/sumSq, sumSq/(sideSq*minArea))
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func layoutSquarifiedTreemap(items []rawTreemapItem, totalPositive decimal.Decimal) []TreemapTile {
	aspectRatio := TreemapAspectRatio
	positive := make([]rawTreemapItem, 0, len(items))
	for _, it := range items {
		if it.value.GreaterThan(decZero) {
			positive = append(positive, it)
		}
	}
	if len(positive) == 0 || totalPositive.LessThanOrEqual(decZero) {
		return []TreemapTile{}
	}
	sortedItems := append([]rawTreemapItem{}, positive...)
	sort.SliceStable(sortedItems, func(i, j int) bool {
		if !sortedItems[i].value.Equal(sortedItems[j].value) {
			return sortedItems[i].value.GreaterThan(sortedItems[j].value)
		}
		if li, lj := strings.ToLower(sortedItems[i].label), strings.ToLower(sortedItems[j].label); li != lj {
			return li < lj
		}
		return sortedItems[i].id < sortedItems[j].id
	})
	sortedItems = assignCategoryShades(groupTreemapTail(sortedItems, TreemapMaxTiles))

	totalFloat := 0.0
	for _, it := range sortedItems {
		v, _ := it.value.Float64()
		totalFloat += v
	}
	if totalFloat <= 0 {
		return []TreemapTile{}
	}
	virtualWidth := 100.0 * aspectRatio
	virtualHeight := 100.0
	totalArea := virtualWidth * virtualHeight
	areas := make([]float64, len(sortedItems))
	for i, it := range sortedItems {
		v, _ := it.value.Float64()
		areas[i] = v / totalFloat * totalArea
	}

	rx, ry, rw, rh := 0.0, 0.0, virtualWidth, virtualHeight
	placed := []TreemapTile{}
	idx := 0
	n := len(sortedItems)
	for idx < n && rw > 0 && rh > 0 {
		shortSide := math.Min(rw, rh)
		rowIndices := []int{idx}
		// Incremental row stats (pin-9293): trial candidates update
		// sum/max/min directly instead of copying rowAreas per loop.
		rowSum, rowMax, rowMin := areas[idx], areas[idx], areas[idx]
		idx++
		for idx < n {
			curWorst := worstFromStats(rowSum, rowMax, rowMin, shortSide)
			a := areas[idx]
			nextWorst := worstFromStats(rowSum+a, math.Max(rowMax, a), math.Min(rowMin, a), shortSide)
			if nextWorst <= curWorst {
				rowIndices = append(rowIndices, idx)
				rowSum += a
				if a > rowMax {
					rowMax = a
				}
				if a < rowMin {
					rowMin = a
				}
				idx++
			} else {
				break
			}
		}
		isLastStrip := idx == n
		if rw >= rh {
			stripW := rw
			if !isLastStrip && rh > 0 {
				stripW = math.Min(rw, rowSum/rh)
			}
			cursorY := ry
			for pos, itemI := range rowIndices {
				tileH := 0.0
				if stripW > 0 {
					tileH = areas[itemI] / stripW
				}
				if pos == len(rowIndices)-1 {
					tileH = math.Max(0, (ry+rh)-cursorY)
				}
				raw := sortedItems[itemI]
				placed = append(placed, TreemapTile{
					ID: raw.id, Label: raw.label, Subtitle: raw.subtitle,
					Category: raw.category, CategoryLabel: raw.categoryLabel,
					Value: raw.value, WeightPct: quantizePct(raw.value.Div(totalPositive).Mul(decHundred)),
					Href: raw.href, ColorToken: raw.colorToken, PaletteIndex: raw.paletteIndex,
					X: round4(rx / aspectRatio), Y: round4(cursorY),
					Width: round4(stripW / aspectRatio), Height: round4(tileH),
					GroupedCount: raw.groupedCount, LotCount: raw.lotCount,
				})
				cursorY += tileH
			}
			rx += stripW
			if rw -= stripW; rw < 0 {
				rw = 0
			}
		} else {
			stripH := rh
			if !isLastStrip && rw > 0 {
				stripH = math.Min(rh, rowSum/rw)
			}
			cursorX := rx
			for pos, itemI := range rowIndices {
				tileW := 0.0
				if stripH > 0 {
					tileW = areas[itemI] / stripH
				}
				if pos == len(rowIndices)-1 {
					tileW = math.Max(0, (rx+rw)-cursorX)
				}
				raw := sortedItems[itemI]
				placed = append(placed, TreemapTile{
					ID: raw.id, Label: raw.label, Subtitle: raw.subtitle,
					Category: raw.category, CategoryLabel: raw.categoryLabel,
					Value: raw.value, WeightPct: quantizePct(raw.value.Div(totalPositive).Mul(decHundred)),
					Href: raw.href, ColorToken: raw.colorToken, PaletteIndex: raw.paletteIndex,
					X: round4(cursorX / aspectRatio), Y: round4(ry),
					Width: round4(tileW / aspectRatio), Height: round4(stripH),
					GroupedCount: raw.groupedCount, LotCount: raw.lotCount,
				})
				cursorX += tileW
			}
			ry += stripH
			if rh -= stripH; rh < 0 {
				rh = 0
			}
		}
	}
	return placed
}

func donutAnnularSectorPath(cx, cy, rOuter, rInner, startRad, endRad float64) string {
	sweep := endRad - startRad
	if sweep >= (2.0*math.Pi - 1e-4) {
		return fmt.Sprintf(
			"M %.2f %.2f A %.2f %.2f 0 1 1 %.2f %.2f A %.2f %.2f 0 1 1 %.2f %.2f Z "+
				"M %.2f %.2f A %.2f %.2f 0 1 0 %.2f %.2f A %.2f %.2f 0 1 0 %.2f %.2f Z",
			cx, cy-rOuter, rOuter, rOuter, cx, cy+rOuter, rOuter, rOuter, cx, cy-rOuter,
			cx, cy-rInner, rInner, rInner, cx, cy+rInner, rInner, rInner, cx, cy-rInner)
	}
	ox1 := cx + rOuter*math.Cos(startRad)
	oy1 := cy + rOuter*math.Sin(startRad)
	ox2 := cx + rOuter*math.Cos(endRad)
	oy2 := cy + rOuter*math.Sin(endRad)
	ix2 := cx + rInner*math.Cos(endRad)
	iy2 := cy + rInner*math.Sin(endRad)
	ix1 := cx + rInner*math.Cos(startRad)
	iy1 := cy + rInner*math.Sin(startRad)
	largeArc := 0
	if sweep > math.Pi {
		largeArc = 1
	}
	return fmt.Sprintf(
		"M %.2f %.2f A %.2f %.2f 0 %d 1 %.2f %.2f L %.2f %.2f A %.2f %.2f 0 %d 0 %.2f %.2f Z",
		ox1, oy1, rOuter, rOuter, largeArc, ox2, oy2, ix2, iy2, rInner, rInner, largeArc, ix1, iy1)
}

func orderTilesForDonut(tiles []TreemapTile) []TreemapTile {
	other := []TreemapTile{}
	byCategory := map[AssetCategory][]TreemapTile{}
	catTotals := map[AssetCategory]decimal.Decimal{}
	for _, tile := range tiles {
		if tile.GroupedCount > 1 {
			other = append(other, tile)
			continue
		}
		byCategory[tile.Category] = append(byCategory[tile.Category], tile)
		catTotals[tile.Category] = catTotals[tile.Category].Add(tile.Value)
	}
	cats := make([]AssetCategory, 0, len(byCategory))
	for c := range byCategory {
		cats = append(cats, c)
	}
	sort.Slice(cats, func(i, j int) bool {
		if !catTotals[cats[i]].Equal(catTotals[cats[j]]) {
			return catTotals[cats[i]].GreaterThan(catTotals[cats[j]])
		}
		return cats[i] < cats[j]
	})
	ordered := make([]TreemapTile, 0, len(tiles))
	for _, cat := range cats {
		group := append([]TreemapTile{}, byCategory[cat]...)
		sort.SliceStable(group, func(i, j int) bool {
			if !group[i].Value.Equal(group[j].Value) {
				return group[i].Value.GreaterThan(group[j].Value)
			}
			if li, lj := strings.ToLower(group[i].Label), strings.ToLower(group[j].Label); li != lj {
				return li < lj
			}
			return group[i].ID < group[j].ID
		})
		ordered = append(ordered, group...)
	}
	return append(ordered, other...)
}

func buildDonutSlices(tiles []TreemapTile) []DonutSlice {
	if len(tiles) == 0 {
		return []DonutSlice{}
	}
	ordered := orderTilesForDonut(tiles)
	totalFloat := 0.0
	for _, t := range ordered {
		v, _ := t.Value.Float64()
		totalFloat += v
	}
	if totalFloat <= 0 {
		return []DonutSlice{}
	}
	cx, cy := DonutViewboxSize/2.0, DonutViewboxSize/2.0
	startOffset := -math.Pi / 2.0
	twoPi := 2.0 * math.Pi
	slices := make([]DonutSlice, 0, len(ordered))
	cumFraction := 0.0
	for idx, tile := range ordered {
		v, _ := tile.Value.Float64()
		fraction := v / totalFloat
		nextFraction := cumFraction + fraction
		if idx == len(ordered)-1 {
			nextFraction = 1.0
		} else if nextFraction > 1.0 {
			nextFraction = 1.0
		}
		startRad := startOffset + cumFraction*twoPi
		endRad := startOffset + nextFraction*twoPi
		slices = append(slices, DonutSlice{
			ID: tile.ID, Label: tile.Label, Subtitle: tile.Subtitle,
			Category: tile.Category, CategoryLabel: tile.CategoryLabel,
			Value: tile.Value, WeightPct: tile.WeightPct, Href: tile.Href, ColorToken: tile.ColorToken,
			PathD:         donutAnnularSectorPath(cx, cy, DonutOuterRadius, DonutInnerRadius, startRad, endRad),
			StartAngleDeg: round4(cumFraction * 360.0),
			EndAngleDeg:   round4(nextFraction * 360.0),
			GroupedCount:  tile.GroupedCount,
			LotCount:      tile.LotCount,
		})
		cumFraction = nextFraction
	}
	return slices
}

type allocationEntry struct {
	id         string
	label      string
	href       string
	colorToken string
	value      decimal.Decimal
}

func buildAllocationSlices(entries []allocationEntry, weightDenom decimal.Decimal) []AllocationSlice {
	positive := make([]allocationEntry, 0, len(entries))
	for _, e := range entries {
		if e.value.GreaterThan(decZero) {
			positive = append(positive, e)
		}
	}
	if len(positive) == 0 {
		return []AllocationSlice{}
	}
	sort.SliceStable(positive, func(i, j int) bool {
		if !positive[i].value.Equal(positive[j].value) {
			return positive[i].value.GreaterThan(positive[j].value)
		}
		if li, lj := strings.ToLower(positive[i].label), strings.ToLower(positive[j].label); li != lj {
			return li < lj
		}
		return positive[i].id < positive[j].id
	})
	totalFloat := 0.0
	for _, e := range positive {
		v, _ := e.value.Float64()
		totalFloat += v
	}
	if totalFloat <= 0 {
		return []AllocationSlice{}
	}
	cx, cy := DonutViewboxSize/2.0, DonutViewboxSize/2.0
	startOffset := -math.Pi / 2.0
	twoPi := 2.0 * math.Pi
	out := make([]AllocationSlice, 0, len(positive))
	cumFraction := 0.0
	for idx, e := range positive {
		v, _ := e.value.Float64()
		fraction := v / totalFloat
		nextFraction := cumFraction + fraction
		if idx == len(positive)-1 || nextFraction > 1.0 {
			nextFraction = 1.0
		}
		startRad := startOffset + cumFraction*twoPi
		endRad := startOffset + nextFraction*twoPi
		weight := quantizePct(decZero)
		if weightDenom.GreaterThan(decZero) {
			weight = quantizePct(e.value.Div(weightDenom).Mul(decHundred))
		}
		out = append(out, AllocationSlice{
			ID: e.id, Label: e.label, Value: e.value, WeightPct: weight,
			Href: e.href, ColorToken: e.colorToken,
			PathD:         donutAnnularSectorPath(cx, cy, DonutOuterRadius, DonutInnerRadius, startRad, endRad),
			StartAngleDeg: round4(cumFraction * 360.0),
			EndAngleDeg:   round4(nextFraction * 360.0),
		})
		cumFraction = nextFraction
	}
	return out
}

// --- snapshot ----------------------------------------------------------------

func emptyNetWorthSnapshot(asOf time.Time, currency ReportingCurrency, dbAvailable bool) *NetWorthSnapshot {
	categories := make([]NetWorthCategoryBreakdown, 0, len(categoryOrder))
	for _, cat := range categoryOrder {
		meta := categoryMetaByID[cat]
		categories = append(categories, NetWorthCategoryBreakdown{
			Category: cat, Label: meta.label,
			Value: quantizeMoney(decZero), WeightPct: quantizePct(decZero),
			Count: 0, Href: meta.href, ColorToken: meta.colorToken,
		})
	}
	return &NetWorthSnapshot{
		AsOfDate: asOf, ReportingCurrency: currency,
		TotalNetWorth: quantizeMoney(decZero), CashTotal: quantizeMoney(decZero),
		InvestmentsTotal: quantizeMoney(decZero), BondsTotal: quantizeMoney(decZero),
		Categories: categories, PillarBreakdown: []AllocationSlice{},
		CurrencyBreakdown: []AllocationSlice{}, WrapperBreakdown: []AllocationSlice{},
		TreemapTiles: []TreemapTile{}, DonutSlices: []DonutSlice{},
		Freshness:   FreshnessInfo{MissingCPILotsCount: 0, MissingFXCurrencies: []string{}},
		HasData:     false,
		DBAvailable: dbAvailable,
	}
}

func selectDeltaReference(history []NetWorthHistoryPoint, asOf time.Time) *NetWorthHistoryPoint {
	var prior []NetWorthHistoryPoint
	for _, pt := range history {
		if pt.Date.Before(asOf) {
			prior = append(prior, pt)
		}
	}
	if len(prior) == 0 {
		return nil
	}
	target := asOf.AddDate(0, 0, -30)
	var chosen *NetWorthHistoryPoint
	for i := range prior {
		if !prior[i].Date.After(target) {
			chosen = &prior[i]
		}
	}
	if chosen != nil {
		return chosen
	}
	return &prior[0]
}

// latestMarketPriceDate returns MAX(market_prices.price_date) <= asOf via
// idx_market_prices_date (O(log N) seek instead of scanning the whole
// effective price history). Matches Python's market-only semantics; on
// the golden fixture this equals the previous effective-history maximum.
func latestMarketPriceDate(ctx context.Context, q *sqlcdb.Queries, asOf time.Time) (*time.Time, error) {
	v, err := q.GetLatestMarketPriceDateAsOf(ctx, asOf.Format("2006-01-02"))
	if err != nil {
		return nil, fmt.Errorf("latest market price date: %w", err)
	}
	var s string
	switch t := v.(type) {
	case nil:
		return nil, nil
	case string:
		s = t
	case []byte:
		s = string(t)
	default:
		return nil, fmt.Errorf("latest market price date: unexpected type %T", v)
	}
	d, err := parseDate(s)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// ComputeNetWorthSnapshot mirrors compute_net_worth_snapshot. A nil q
// (unavailable DB) yields the graceful empty snapshot with DBAvailable=false.
func ComputeNetWorthSnapshot(ctx context.Context, q *sqlcdb.Queries, opts NetWorthOptions) (*NetWorthSnapshot, error) {
	snap, _, err := ComputeNetWorthSnapshotAndHistory(ctx, q, opts)
	return snap, err
}

// ComputeNetWorthSnapshotAndHistory computes the snapshot and the
// history series from one shared data load and one FIFO replay (the
// history feeds both the snapshot delta and, for the web layer, the
// /dashboard/history.json payload from the same computation).
func ComputeNetWorthSnapshotAndHistory(ctx context.Context, q *sqlcdb.Queries, opts NetWorthOptions) (*NetWorthSnapshot, []NetWorthHistoryPoint, error) {
	snap, hist, _, _, err := ComputeNetWorthSnapshotAndHistoryReport(ctx, q, opts, nil, nil)
	return snap, hist, err
}

// ComputeNetWorthSnapshotAndHistoryReport is
// ComputeNetWorthSnapshotAndHistory plus the underlying default
// (unfiltered, position-grouped) portfolio report and performance
// series from the same single replay, so the web layer can share
// one cold computation between GET / and GET /investments
// (pin-k6cz). Conversely, a caller that already computed that
// default report/series may pass them as preReport/preSeries to
// skip the price-history replay entirely; the snapshot/history
// derivation from them is identical.
func ComputeNetWorthSnapshotAndHistoryReport(ctx context.Context, q *sqlcdb.Queries, opts NetWorthOptions, preReport *PortfolioReport, preSeries []PerformancePoint) (*NetWorthSnapshot, []NetWorthHistoryPoint, *PortfolioReport, []PerformancePoint, error) {
	now := resolveNow(opts.Now)
	asOf := normalizeAsOfAt(opts.AsOfDate, now)
	currency := normalizeReportingCurrency(opts.ReportingCurrency)
	if q == nil {
		return emptyNetWorthSnapshot(asOf, currency, false), []NetWorthHistoryPoint{}, nil, nil, nil
	}
	rd, err := loadReportData(ctx, q, asOf, now, nil, "ALL")
	if err != nil {
		return nil, nil, nil, nil, err
	}
	data, err := loadNetWorthDataShared(ctx, q, asOf, currency, rd)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	fx := data.fx

	var report *PortfolioReport
	var series []PerformancePoint
	if preReport != nil {
		report, series = preReport, preSeries
	} else {
		report, series, err = computeReportFromData(ctx, q, rd, ReportOptions{
			ReportingCurrency: string(currency), AsOfDate: opts.AsOfDate, Now: opts.Now,
		})
		if err != nil {
			return nil, nil, nil, nil, err
		}
	}
	latestPriceDate, err := latestMarketPriceDate(ctx, q, asOf)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	etlRow, etlErr := q.GetLatestEtlRun(ctx)
	var etlFinishedAt, etlStatus, etlJobType *string
	if etlErr == nil {
		if etlRow.FinishedAt.Valid {
			v := etlRow.FinishedAt.String
			etlFinishedAt = &v
		} else {
			v := etlRow.StartedAt
			etlFinishedAt = &v
		}
		s := etlRow.Status
		j := etlRow.JobType
		etlStatus, etlJobType = &s, &j
	} else if !errors.Is(etlErr, sql.ErrNoRows) {
		return nil, nil, nil, nil, fmt.Errorf("get latest etl run: %w", etlErr)
	}

	rawTiles := []rawTreemapItem{}
	currencyValues := map[string]decimal.Decimal{}
	wrapperValues := map[string]decimal.Decimal{}
	addCurrencyValue := func(code string, val decimal.Decimal) {
		if val.IsZero() {
			return
		}
		c := normalizeAllocationCurrency(code)
		currencyValues[c] = currencyValues[c].Add(val)
	}
	addWrapperValue := func(wrapper string, val decimal.Decimal) {
		if val.IsZero() {
			return
		}
		w := normalizeAllocationWrapper(wrapper)
		wrapperValues[w] = wrapperValues[w].Add(val)
	}

	// 1. Investments pillar.
	investmentsTotal := quantizeMoney(report.Summary.TotalValue)
	invCount := len(report.Positions)
	invMeta := categoryMetaByID[CategoryInvestments]
	if len(report.WrapperMarketValues) == 0 && investmentsTotal.GreaterThan(decZero) {
		addWrapperValue("STANDARD", investmentsTotal)
	} else {
		for w, v := range report.WrapperMarketValues {
			addWrapperValue(w, v)
		}
	}
	for posIdx, pos := range report.Positions {
		addCurrencyValue(pos.NativeCurrency, pos.MarketValue)
		if pos.MarketValue.LessThanOrEqual(decZero) {
			continue
		}
		palIdx := posIdx % len(investmentColorTokens)
		rawTiles = append(rawTiles, rawTreemapItem{
			id: fmt.Sprintf("inv-%d", pos.InstrumentID), label: pos.Ticker, subtitle: pos.Name,
			category: CategoryInvestments, categoryLabel: invMeta.label,
			value: pos.MarketValue, href: fmt.Sprintf("/investments/positions/%d?currency=%s", pos.InstrumentID, string(currency)),
			colorToken: investmentColorTokens[palIdx], paletteIndex: palIdx, groupedCount: 1, lotCount: 1,
		})
	}

	// 2. Treasury bonds pillar (early-redemption net, grouped by series).
	bondsTotal := decZero
	activeBondCount := 0
	missingCPILots := 0
	seriesTotals := map[string]decimal.Decimal{}
	seriesLots := map[string][]bonds.BondLot{}
	bondMeta := categoryMetaByID[CategoryBonds]
	for i, lot := range data.bondLots {
		if dateOnly(lot.PurchaseDate).After(asOf) {
			continue
		}
		valuation := data.bondEvaluators[i].Valuate(asOf)
		if valuation.RemainingQuantity <= 0 {
			continue
		}
		activeBondCount++
		if valuation.HasMissingCPI {
			missingCPILots++
		}
		lotPln := decimal.NewFromInt(valuation.EarlyRedemptionNetValueMinor).Shift(-2)
		lotVal := quantizeMoney(fx.convert(lotPln, "PLN", string(currency), asOf, nil))
		bondsTotal = bondsTotal.Add(lotVal)
		addCurrencyValue("PLN", lotVal)
		addWrapperValue(string(lot.TaxWrapper), lotVal)
		if lotVal.GreaterThan(decZero) {
			st := string(lot.SeriesType)
			seriesTotals[st] = seriesTotals[st].Add(lotVal)
			seriesLots[st] = append(seriesLots[st], lot)
		}
	}
	bondsTotal = quantizeMoney(bondsTotal)
	seriesKeys := make([]string, 0, len(seriesTotals))
	for k := range seriesTotals {
		seriesKeys = append(seriesKeys, k)
	}
	sort.Strings(seriesKeys)
	for _, st := range seriesKeys {
		seriesVal := quantizeMoney(seriesTotals[st])
		if seriesVal.LessThanOrEqual(decZero) {
			continue
		}
		lotsInSeries := seriesLots[st]
		var subtitle, href string
		if len(lotsInSeries) == 1 {
			only := lotsInSeries[0]
			subtitle = fmt.Sprintf("%s · %s", only.EmissionCode, string(only.TaxWrapper))
			if only.ID != 0 {
				href = fmt.Sprintf("/bonds/%d", only.ID)
			} else {
				href = "/bonds"
			}
		} else {
			subtitle = fmt.Sprintf("%d lots", len(lotsInSeries))
			href = "/bonds"
		}
		rawTiles = append(rawTiles, rawTreemapItem{
			id: "bond-series-" + st, label: st, subtitle: subtitle,
			category: CategoryBonds, categoryLabel: bondMeta.label,
			value: seriesVal, href: href,
			colorToken: PaletteTokens[1], paletteIndex: 1, groupedCount: 1, lotCount: len(lotsInSeries),
		})
	}

	// 3. Cash pillar (single aggregated tile over positive buckets).
	cashTotal := decZero
	activeCashCount := 0
	positiveCashTotal := decZero
	var positiveBuckets []cashBucket
	cashMeta := categoryMetaByID[CategoryCash]
	for _, bucket := range data.latestCashBuckets() {
		converted := quantizeMoney(fx.convert(bucket.balance, bucket.currency, string(currency), asOf, nil))
		if !bucket.balance.IsZero() {
			activeCashCount++
		}
		cashTotal = cashTotal.Add(converted)
		addCurrencyValue(bucket.currency, converted)
		if converted.GreaterThan(decZero) {
			positiveCashTotal = positiveCashTotal.Add(converted)
			positiveBuckets = append(positiveBuckets, bucket)
		}
	}
	cashTotal = quantizeMoney(cashTotal)
	addWrapperValue("STANDARD", cashTotal)
	positiveCashTotal = quantizeMoney(positiveCashTotal)
	if positiveCashTotal.GreaterThan(decZero) {
		var subtitle string
		if len(positiveBuckets) == 1 {
			b := positiveBuckets[0]
			subtitle = fmt.Sprintf("%s (%s)", b.accountName, b.currency)
		} else {
			ccySet := map[string]bool{}
			for _, b := range positiveBuckets {
				ccySet[b.currency] = true
			}
			ccys := make([]string, 0, len(ccySet))
			for c := range ccySet {
				ccys = append(ccys, c)
			}
			sort.Strings(ccys)
			subtitle = strings.Join(ccys, ", ")
		}
		rawTiles = append(rawTiles, rawTreemapItem{
			id: "cash-total", label: "Cash", subtitle: subtitle,
			category: CategoryCash, categoryLabel: cashMeta.label,
			value: positiveCashTotal, href: "/cash-balances",
			colorToken: PaletteTokens[2], paletteIndex: 2, groupedCount: 1, lotCount: len(positiveBuckets),
		})
	}

	totalNetWorth := quantizeMoney(cashTotal.Add(investmentsTotal).Add(bondsTotal))
	positiveTotal := decZero
	for _, t := range rawTiles {
		positiveTotal = positiveTotal.Add(t.value)
	}
	weightDenom := totalNetWorth
	if !weightDenom.GreaterThan(decZero) {
		weightDenom = positiveTotal
	}
	pillarValues := map[AssetCategory]struct {
		value decimal.Decimal
		count int
	}{
		CategoryInvestments: {investmentsTotal, invCount},
		CategoryBonds:       {bondsTotal, activeBondCount},
		CategoryCash:        {cashTotal, activeCashCount},
	}
	categories := make([]NetWorthCategoryBreakdown, 0, len(categoryOrder))
	for _, cat := range categoryOrder {
		meta := categoryMetaByID[cat]
		pv := pillarValues[cat]
		weight := quantizePct(decZero)
		if weightDenom.GreaterThan(decZero) && pv.value.GreaterThan(decZero) {
			weight = quantizePct(pv.value.Div(weightDenom).Mul(decHundred))
		}
		categories = append(categories, NetWorthCategoryBreakdown{
			Category: cat, Label: meta.label,
			Value: pv.value, WeightPct: weight, Count: pv.count,
			Href: meta.href, ColorToken: meta.colorToken,
		})
	}

	pillarEntries := make([]allocationEntry, 0, len(categories))
	for _, cat := range categories {
		pillarEntries = append(pillarEntries, allocationEntry{
			id: "pillar-" + strings.ToLower(string(cat.Category)), label: cat.Label,
			href: cat.Href, colorToken: cat.ColorToken, value: cat.Value,
		})
	}
	currencyEntries := make([]allocationEntry, 0, len(currencyValues))
	for code, val := range currencyValues {
		currencyEntries = append(currencyEntries, allocationEntry{
			id: code, label: code, colorToken: currencyColorToken(code), value: quantizeMoney(val),
		})
	}
	wrapperEntries := make([]allocationEntry, 0, len(wrapperValues))
	for wrapper, val := range wrapperValues {
		wrapperEntries = append(wrapperEntries, allocationEntry{
			id: wrapper, label: wrapper, colorToken: wrapperColorToken(wrapper), value: quantizeMoney(val),
		})
	}
	pillarBreakdown := buildAllocationSlices(pillarEntries, weightDenom)
	currencyBreakdown := buildAllocationSlices(currencyEntries, weightDenom)
	wrapperBreakdown := buildAllocationSlices(wrapperEntries, weightDenom)

	treemapTiles := layoutSquarifiedTreemap(rawTiles, positiveTotal)
	donutSlices := buildDonutSlices(treemapTiles)

	// Calm delta vs prior history point (~30d ago or earliest prior point).
	history := data.buildHistoryWith(series)
	perfTWR, perfCAGR := data.wholePortfolioPerformance(history)
	var deltaAmount, deltaPct *decimal.Decimal
	var deltaRefDate *time.Time
	if ref := selectDeltaReference(history, asOf); ref != nil {
		v := quantizeMoney(totalNetWorth.Sub(ref.Total))
		deltaAmount = &v
		deltaPct = safePct(v, ref.Total)
		d := ref.Date
		deltaRefDate = &d
	}

	missingSet := map[string]bool{}
	for _, c := range report.MissingFXCurrencies {
		missingSet[c] = true
	}
	for _, c := range fx.missingSorted() {
		missingSet[c] = true
	}
	missingFX := make([]string, 0, len(missingSet))
	for c := range missingSet {
		missingFX = append(missingFX, c)
	}
	sort.Strings(missingFX)

	return &NetWorthSnapshot{
		AsOfDate: asOf, ReportingCurrency: currency,
		TotalNetWorth: totalNetWorth, CashTotal: cashTotal,
		InvestmentsTotal: investmentsTotal, BondsTotal: bondsTotal,
		DeltaAmount: deltaAmount, DeltaPct: deltaPct, DeltaReferenceDate: deltaRefDate,
		TWR: perfTWR, CAGR: perfCAGR,
		Categories: categories, PillarBreakdown: pillarBreakdown,
		CurrencyBreakdown: currencyBreakdown, WrapperBreakdown: wrapperBreakdown,
		TreemapTiles: treemapTiles, DonutSlices: donutSlices,
		Freshness: FreshnessInfo{
			LatestMarketPriceDate: latestPriceDate,
			LatestFXRateDate:      fx.latestFXDate,
			LatestETLFinishedAt:   etlFinishedAt,
			LatestETLStatus:       etlStatus,
			LatestETLJobType:      etlJobType,
			MissingCPILotsCount:   missingCPILots,
			MissingFXCurrencies:   missingFX,
		},
		HasData:     invCount > 0 || activeBondCount > 0 || activeCashCount > 0,
		DBAvailable: true,
	}, history, report, series, nil
}
