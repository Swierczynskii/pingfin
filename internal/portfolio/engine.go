// Package portfolio is the Go port of the Python prototype's portfolio/engine.py:
// SQLite-first portfolio analytics with exact-decimal FIFO lot matching,
// derived position rows, and TWR/MWR (XIRR) performance metrics, matching
// the Python prototype's outputs (see testdata/golden/portfolio.json).
//
// Deviation from the Python prototype, per the pin-1rq9 brief: market
// splits are applied chronologically to open lots (quantity scaled by the
// split ratio, unit cost divided by it). The golden fixture is invariant
// under this rule (MSFT is sold before its split; AAPL is bought after
// its split), so parity with the Python oracle is preserved. Derived
// brokerage cash balances live in net_worth.py and are ported in pin-9oc5.
package portfolio

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
)

// ReportingCurrency is a supported reporting currency.
type ReportingCurrency string

// Supported reporting currencies (REPORTING_CURRENCIES).
const (
	CurrencyPLN ReportingCurrency = "PLN"
	CurrencyUSD ReportingCurrency = "USD"
)

// GroupByMode selects how position groups are built.
type GroupByMode string

// Group-by modes (GROUP_BY_OPTIONS).
const (
	GroupByPosition   GroupByMode = "position"
	GroupByAccount    GroupByMode = "account"
	GroupByTaxWrapper GroupByMode = "tax_wrapper"
	GroupByAssetClass GroupByMode = "asset_class"
)

// PriceSourceLabel identifies where a valuation price came from.
type PriceSourceLabel string

// Price source labels.
const (
	PriceSourceManual   PriceSourceLabel = "MANUAL"
	PriceSourceYFinance PriceSourceLabel = "YFINANCE"
	PriceSourceStooq    PriceSourceLabel = "STOOQ"
	PriceSourceCost     PriceSourceLabel = "COST"
)

var (
	decZero    = decimal.Zero
	decOne     = decimal.NewFromInt(1)
	decHundred = decimal.NewFromInt(100)
)

// taxWrappers mirrors crud.TAX_WRAPPERS / db.TaxWrappers.
var taxWrappers = map[string]bool{"STANDARD": true, "IKE": true, "IKZE": true, "OKI": true}

// txTypeOrder mirrors _TX_TYPE_ORDER in engine.py.
var txTypeOrder = map[string]int{
	"DEPOSIT": 0, "FX_IN": 1, "BUY": 2, "DIVIDEND": 3, "DIVIDEND_REVERSAL": 4,
	"INTEREST": 5, "SELL": 6, "FEE": 7, "TAX": 8, "FX_OUT": 9, "WITHDRAWAL": 10,
	"ADJUSTMENT": 11,
}

// ReportOptions mirrors the keyword options of compute_portfolio_report /
// get_performance_series / get_position_detail. Empty strings and nil
// pointers select the Python defaults (PLN, ALL, position, today, and
// performance included).
type ReportOptions struct {
	ReportingCurrency  string
	AccountID          *int64
	TaxWrapper         string
	GroupBy            string
	AsOfDate           *time.Time
	IncludePerformance *bool
	Now                func() time.Time
}

func (o ReportOptions) includePerformance() bool {
	return o.IncludePerformance == nil || *o.IncludePerformance
}

// AccountOption is a lightweight account summary for filter controls.
type AccountOption struct {
	ID         int64
	Name       string
	Broker     string
	TaxWrapper string
	Currency   string
}

type EffectivePriceRecord struct {
	InstrumentID    int64
	PriceDate       time.Time
	Price           decimal.Decimal
	Currency        string
	Source          string
	IsManual        bool
	IsLive          bool
	QuotedAt        *time.Time
	PrevCloseMicros *int64
}

// OpenLotView is a remaining open FIFO acquisition lot.
type OpenLotView struct {
	TxID              int64
	AccountID         int64
	AccountName       string
	TaxWrapper        string
	InstrumentID      int64
	TradeDate         time.Time
	OriginalQuantity  decimal.Decimal
	RemainingQuantity decimal.Decimal
	UnitCost          decimal.Decimal
	CostBasis         decimal.Decimal
	MarketValue       decimal.Decimal
	UnrealizedGain    decimal.Decimal
	UnrealizedGainPct *decimal.Decimal
	NativeCurrency    string
}

// PositionRow is an aggregated position row in reporting currency.
type PositionRow struct {
	InstrumentID      int64
	Ticker            string
	Name              string
	ExchangeMIC       string
	AssetClass        string
	NativeCurrency    string
	AccountIDs        []int64
	AccountNames      []string
	TaxWrappers       []string
	Quantity          decimal.Decimal
	AvgUnitCost       decimal.Decimal
	CostBasis         decimal.Decimal
	UnitPrice         *decimal.Decimal
	MarketValue       decimal.Decimal
	UnrealizedGain    decimal.Decimal
	UnrealizedGainPct *decimal.Decimal
	RealizedGain      decimal.Decimal
	DividendsNet      decimal.Decimal
	Fees              decimal.Decimal
	WeightPct         decimal.Decimal
	PriceSource       PriceSourceLabel
	PriceDate         *time.Time
	IsManualPrice     bool
	IsLive            bool
	QuotedAt          *time.Time
	PrevCloseMicros   *int64
}

type ClosedPositionSummary struct {
	InstrumentID      int64
	Ticker            string
	Name              string
	ExchangeMIC       string
	TaxWrappers       []string
	FirstBuyDate      time.Time
	LastSellDate      time.Time
	TotalBoughtCost   decimal.Decimal
	RealizedPL        decimal.Decimal
	NetDividends      decimal.Decimal
	Fees              decimal.Decimal
	TotalReturnAmount decimal.Decimal
	TotalReturnPct    *decimal.Decimal
}

// PositionGroup is a group of positions (by account or tax wrapper).
type PositionGroup struct {
	Key               string
	Label             string
	Subtitle          string
	TaxWrapper        *string
	Positions         []PositionRow
	CostBasis         decimal.Decimal
	MarketValue       decimal.Decimal
	UnrealizedGain    decimal.Decimal
	UnrealizedGainPct *decimal.Decimal
	RealizedGain      decimal.Decimal
	DividendsNet      decimal.Decimal
	Fees              decimal.Decimal
	WeightPct         decimal.Decimal
}

// PortfolioSummary holds headline portfolio totals and performance rates.
type PortfolioSummary struct {
	Currency           ReportingCurrency
	TotalValue         decimal.Decimal
	CostBasis          decimal.Decimal
	UnrealizedGain     decimal.Decimal
	UnrealizedGainPct  *decimal.Decimal
	RealizedGain       decimal.Decimal
	DividendsNet       decimal.Decimal
	Fees               decimal.Decimal
	TotalReturn        decimal.Decimal
	XIRR               *decimal.Decimal
	CAGR               *decimal.Decimal
	TWR                *decimal.Decimal
	OpenPositionsCount int
}

// PerformancePoint is a dated portfolio valuation & TWR index point.
type PerformancePoint struct {
	Date      time.Time
	Value     decimal.Decimal
	CostBasis decimal.Decimal
	TwrPct    decimal.Decimal
}

// PortfolioReport is the complete Investments overview payload.
type PortfolioReport struct {
	AsOfDate            time.Time
	ReportingCurrency   ReportingCurrency
	AccountID           *int64
	TaxWrapper          string
	GroupBy             GroupByMode
	Summary             PortfolioSummary
	Positions           []PositionRow
	ClosedPositions     []ClosedPositionSummary
	Groups              []PositionGroup
	Accounts            []AccountOption
	LatestPriceDate     *time.Time
	LatestFXDate        *time.Time
	MissingFXCurrencies []string
	WrapperMarketValues map[string]decimal.Decimal
}

// PositionTransactionView is one transaction in a position drill-down.
type PositionTransactionView struct {
	ID              int64
	TradeDate       time.Time
	AccountID       int64
	AccountName     string
	TaxWrapper      string
	TxType          string
	Quantity        decimal.Decimal
	UnitPrice       decimal.Decimal
	GrossAmount     decimal.Decimal
	Fee             decimal.Decimal
	Tax             decimal.Decimal
	NetAmount       decimal.Decimal
	Currency        string
	ReportingAmount decimal.Decimal
	Notes           string
}

// PositionDetail is the full drill-down payload for one instrument.
type PositionDetail struct {
	AsOfDate            time.Time
	ReportingCurrency   ReportingCurrency
	InstrumentID        int64
	Ticker              string
	Name                string
	ExchangeMIC         string
	ISIN                *string
	AssetClass          string
	NativeCurrency      string
	EffectivePrice      *EffectivePriceRecord
	UnitPriceReporting  *decimal.Decimal
	PriceSource         PriceSourceLabel
	Quantity            decimal.Decimal
	AvgUnitCost         decimal.Decimal
	CostBasis           decimal.Decimal
	MarketValue         decimal.Decimal
	UnrealizedGain      decimal.Decimal
	UnrealizedGainPct   *decimal.Decimal
	RealizedGain        decimal.Decimal
	DividendsNet        decimal.Decimal
	Fees                decimal.Decimal
	OpenLots            []OpenLotView
	Transactions        []PositionTransactionView
	MissingFXCurrencies []string
}

// TwrPeriod is one valuation observation with net external cash flow.
type TwrPeriod struct {
	Date        time.Time
	EndingValue decimal.Decimal
	NetCashFlow decimal.Decimal // > 0 net inflows (buys), < 0 outflows (sells/dividends)
}

// CashFlow is a dated amount for XIRR (negative = investor outflow).
type CashFlow struct {
	Date   time.Time
	Amount decimal.Decimal
}

// --- internal row containers ---------------------------------------------

type instrumentRow struct {
	id          int64
	isin        *string
	exchangeMIC string
	ticker      string
	name        string
	assetClass  string
	currency    string
}

type accountRow struct {
	id         int64
	name       string
	broker     string
	taxWrapper string
	currency   string
}

type txRow struct {
	id           int64
	accountID    int64
	accountName  string
	taxWrapper   string
	instrumentID *int64
	txType       string
	tradeDate    time.Time
	quantity     decimal.Decimal
	unitPrice    decimal.Decimal
	grossAmount  decimal.Decimal
	fee          decimal.Decimal
	tax          decimal.Decimal
	netAmount    decimal.Decimal
	currency     string
	fxRate       *decimal.Decimal
	notes        string
}

type splitEvent struct {
	date  time.Time
	ratio decimal.Decimal
}

// --- helpers ---------------------------------------------------------------

func quantizeMoney(value decimal.Decimal) decimal.Decimal {
	// Values already at grosz precision (exponent -2) are unchanged by
	// RoundHalfUp(2), including their string representation; skip the
	// big.Int rescale round in hot history loops.
	if value.Exponent() == -2 {
		return value
	}
	return money.RoundHalfUp(value, 2)
}

func quantizePct(value decimal.Decimal) decimal.Decimal {
	return money.RoundHalfUp(value, 2)
}

func quantizeRate(value decimal.Decimal) decimal.Decimal {
	return money.RoundHalfUp(value, 6)
}

func safePct(numerator, denominator decimal.Decimal) *decimal.Decimal {
	if denominator.LessThanOrEqual(decZero) {
		return nil
	}
	v := quantizePct(numerator.Div(denominator).Mul(decHundred))
	return &v
}

func dateOnly(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func parseDate(s string) (time.Time, error) {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse date %q: %w", s, err)
	}
	return dateOnly(t), nil
}

func normalizeAsOfAt(asOf *time.Time, now time.Time) time.Time {
	if asOf == nil {
		return dateOnly(now)
	}
	return dateOnly(*asOf)
}

func normalizeAsOf(asOf *time.Time) time.Time {
	return normalizeAsOfAt(asOf, time.Now())
}

func resolveNow(now func() time.Time) time.Time {
	if now == nil {
		return time.Now()
	}
	return now()
}

func normalizeReportingCurrency(raw string) ReportingCurrency {
	if strings.EqualFold(strings.TrimSpace(raw), "USD") {
		return CurrencyUSD
	}
	return CurrencyPLN
}

func normalizeTaxWrapper(raw string) string {
	cleaned := strings.ToUpper(strings.TrimSpace(raw))
	if cleaned == "" {
		cleaned = "ALL"
	}
	if taxWrappers[cleaned] {
		return cleaned
	}
	return "ALL"
}

func normalizeGroupBy(raw string) GroupByMode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "account":
		return GroupByAccount
	case "tax_wrapper":
		return GroupByTaxWrapper
	case "asset_class":
		return GroupByAssetClass
	default:
		return GroupByPosition
	}
}

func sortedKeys[V any](m map[int64]V) []int64 {
	keys := make([]int64, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}

// --- FX converter ----------------------------------------------------------

type fxConverter struct {
	rates             map[string]fxSeries
	latestFXDate      *time.Time
	missingCurrencies map[string]bool
}

type fxSeries struct {
	dates  []time.Time
	values []decimal.Decimal
}

func newFXConverter(rates map[string]fxSeries, latest *time.Time) *fxConverter {
	return &fxConverter{rates: rates, latestFXDate: latest, missingCurrencies: map[string]bool{}}
}

func (fx *fxConverter) plnPerUnit(currency string, asOf time.Time, txRate *decimal.Decimal) *decimal.Decimal {
	if currency == "PLN" {
		v := decOne
		return &v
	}
	entry, ok := fx.rates[currency]
	if ok {
		// bisect_right(dates, asOf) - 1
		idx := sort.Search(len(entry.dates), func(i int) bool { return entry.dates[i].After(asOf) }) - 1
		if idx >= 0 {
			v := entry.values[idx]
			return &v
		}
		if txRate != nil && txRate.GreaterThan(decZero) {
			return txRate
		}
		if len(entry.values) > 0 {
			v := entry.values[0]
			return &v
		}
	}
	if txRate != nil && txRate.GreaterThan(decZero) {
		return txRate
	}
	fx.missingCurrencies[currency] = true
	return nil
}

// convert converts amount from src to dst on asOf (Python _FxConverter.convert).
func (fx *fxConverter) convert(amount decimal.Decimal, srcCurrency, dstCurrency string, asOf time.Time, txRate *decimal.Decimal) decimal.Decimal {
	if amount.IsZero() || srcCurrency == dstCurrency {
		return amount
	}
	srcToPLN := fx.plnPerUnit(srcCurrency, asOf, txRate)
	dstToPLN := fx.plnPerUnit(dstCurrency, asOf, nil)
	if srcToPLN == nil || dstToPLN == nil || dstToPLN.IsZero() {
		return decZero
	}
	return amount.Mul(*srcToPLN).Div(*dstToPLN)
}

func (fx *fxConverter) missingSorted() []string {
	out := make([]string, 0, len(fx.missingCurrencies))
	for c := range fx.missingCurrencies {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// --- bulk loaders (sqlc) ---------------------------------------------------

func loadInstruments(ctx context.Context, q *sqlcdb.Queries) (map[int64]instrumentRow, error) {
	rows, err := q.ListInstruments(ctx)
	if err != nil {
		return nil, fmt.Errorf("list instruments: %w", err)
	}
	out := make(map[int64]instrumentRow, len(rows))
	for _, r := range rows {
		var isin *string
		if r.Isin.Valid {
			v := r.Isin.String
			isin = &v
		}
		out[r.ID] = instrumentRow{id: r.ID, isin: isin, exchangeMIC: r.ExchangeMic, ticker: r.Ticker, name: r.Name, assetClass: r.AssetClass, currency: r.Currency}
	}
	return out, nil
}

type fxRateRecord struct {
	currency string
	rateDate string
	rateE6   int64
}

func earliestFXDate(ctx context.Context, q *sqlcdb.Queries) (time.Time, error) {
	var earliest time.Time
	lookups := []func(context.Context) (string, error){
		q.GetMinTransactionTradeDate,
		q.GetMinCashBalanceDate,
		q.GetMinBondPurchaseDate,
	}
	for _, lookup := range lookups {
		raw, err := lookup(ctx)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return time.Time{}, fmt.Errorf("earliest fx date: %w", err)
		}
		d, err := parseDate(raw)
		if err != nil {
			return time.Time{}, err
		}
		if earliest.IsZero() || d.Before(earliest) {
			earliest = d
		}
	}
	return earliest, nil
}

func buildFXConverter(rows []fxRateRecord) (*fxConverter, error) {
	counts := map[string]int{}
	for _, r := range rows {
		counts[r.currency]++
	}
	rates := make(map[string]fxSeries, len(counts))
	for ccy, n := range counts {
		rates[ccy] = fxSeries{dates: make([]time.Time, n), values: make([]decimal.Decimal, n)}
	}
	cursor := make(map[string]int, len(counts))
	var latest *time.Time
	for _, r := range rows {
		d, err := parseDate(r.rateDate)
		if err != nil {
			return nil, err
		}
		s := rates[r.currency]
		i := cursor[r.currency]
		s.dates[i] = d
		s.values[i] = money.ScaledIntToDecimal(r.rateE6, money.ScaleE6)
		cursor[r.currency] = i + 1
		if latest == nil || d.After(*latest) {
			dd := d
			latest = &dd
		}
	}
	return newFXConverter(rates, latest), nil
}

func loadFXConverter(ctx context.Context, q *sqlcdb.Queries, asOf time.Time) (*fxConverter, error) {
	asOfStr := asOf.Format("2006-01-02")
	fromDate, err := earliestFXDate(ctx, q)
	if err != nil {
		return nil, err
	}
	if fromDate.IsZero() {
		rows, err := q.ListFxRatesUpTo(ctx, asOfStr)
		if err != nil {
			return nil, fmt.Errorf("list fx rates: %w", err)
		}
		records := make([]fxRateRecord, len(rows))
		for i, r := range rows {
			records[i] = fxRateRecord{currency: r.Currency, rateDate: r.RateDate, rateE6: r.RateE6}
		}
		return buildFXConverter(records)
	}
	if fromDate.After(asOf) {
		fromDate = asOf
	}
	fromStr := fromDate.Format("2006-01-02")
	seeds, err := q.ListLatestFxRatesAsOf(ctx, fromStr)
	if err != nil {
		return nil, fmt.Errorf("list latest fx rates: %w", err)
	}
	rangeRows, err := q.ListFxRatesRange(ctx, sqlcdb.ListFxRatesRangeParams{RateDate: fromStr, RateDate_2: asOfStr})
	if err != nil {
		return nil, fmt.Errorf("list fx rates range: %w", err)
	}
	records := make([]fxRateRecord, 0, len(seeds)+len(rangeRows))
	for _, r := range seeds {
		records = append(records, fxRateRecord{currency: r.Currency, rateDate: r.RateDate, rateE6: r.RateE6})
	}
	for _, r := range rangeRows {
		records = append(records, fxRateRecord{currency: r.Currency, rateDate: r.RateDate, rateE6: r.RateE6})
	}
	return buildFXConverter(records)
}

func loadLatestEffectivePrices(ctx context.Context, q *sqlcdb.Queries, asOf time.Time, now time.Time) (map[int64]EffectivePriceRecord, error) {
	asOfStr := asOf.Format("2006-01-02")
	rows, err := q.GetLatestEffectivePricesAsOf(ctx, sqlcdb.GetLatestEffectivePricesAsOfParams{PriceDate: asOfStr, PriceDate_2: asOfStr})
	if err != nil {
		return nil, fmt.Errorf("latest effective prices: %w", err)
	}
	out := make(map[int64]EffectivePriceRecord, len(rows))
	for _, r := range rows {
		d, err := parseDate(r.PriceDate)
		if err != nil {
			return nil, err
		}
		src := ""
		switch v := r.Source.(type) {
		case string:
			src = v
		case []byte:
			src = string(v)
		}
		out[r.InstrumentID] = EffectivePriceRecord{
			InstrumentID: r.InstrumentID,
			PriceDate:    d,
			Price:        money.ScaledIntToDecimal(r.PriceMicros, money.ScaleMicros),
			Currency:     r.Currency,
			Source:       src,
			IsManual:     r.IsManual != 0,
		}
	}

	live, err := loadLiveQuoteOverlays(ctx, q, asOf, now)
	if err != nil {
		return nil, err
	}
	for _, id := range sortedKeys(live) {
		lq := live[id]
		rec, exists := out[id]
		if !exists {
			out[id] = effectivePriceFromLive(lq)
			continue
		}
		if updated, ok := overlayLiveQuote(rec, lq); ok {
			out[id] = updated
		}
	}
	return out, nil
}

const LiveQuoteMaxAge = 24 * time.Hour

type liveQuoteOverlay struct {
	InstrumentID    int64
	QuoteDate       time.Time
	QuotedAt        time.Time
	Price           decimal.Decimal
	Currency        string
	Source          string
	PrevCloseMicros *int64
}

func parseLiveQuoteTime(raw string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, raw)
	if err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339Nano, raw)
}

func isLiveQuoteFresh(quotedAt, fetchedAt, now time.Time) bool {
	if quotedAt.After(now) || fetchedAt.After(now) {
		return false
	}
	return now.Sub(quotedAt) <= LiveQuoteMaxAge
}

func loadLiveQuoteOverlays(ctx context.Context, q *sqlcdb.Queries, asOf time.Time, now time.Time) (map[int64]liveQuoteOverlay, error) {
	if !asOf.Equal(dateOnly(now)) {
		return nil, nil
	}
	rows, err := q.ListLiveQuotes(ctx)
	if err != nil {
		return nil, fmt.Errorf("list live quotes: %w", err)
	}
	nowUTC := now.UTC()
	loc := now.Location()
	out := make(map[int64]liveQuoteOverlay, len(rows))
	for _, r := range rows {
		quotedAt, err := parseLiveQuoteTime(r.QuotedAt)
		if err != nil {
			continue
		}
		fetchedAt, err := parseLiveQuoteTime(r.FetchedAt)
		if err != nil {
			continue
		}
		quotedUTC := quotedAt.UTC()
		fetchedUTC := fetchedAt.UTC()
		quoteDate := dateOnly(quotedAt.In(loc))
		if quoteDate.After(asOf) || !isLiveQuoteFresh(quotedUTC, fetchedUTC, nowUTC) {
			continue
		}
		var prev *int64
		if r.PrevCloseMicros.Valid {
			v := r.PrevCloseMicros.Int64
			prev = &v
		}
		out[r.InstrumentID] = liveQuoteOverlay{
			InstrumentID:    r.InstrumentID,
			QuoteDate:       quoteDate,
			QuotedAt:        quotedUTC,
			Price:           money.ScaledIntToDecimal(r.PriceMicros, money.ScaleMicros),
			Currency:        r.Currency,
			Source:          r.Source,
			PrevCloseMicros: prev,
		}
	}
	return out, nil
}

func effectivePriceFromLive(lq liveQuoteOverlay) EffectivePriceRecord {
	quotedAt := lq.QuotedAt
	var prev *int64
	if lq.PrevCloseMicros != nil {
		v := *lq.PrevCloseMicros
		prev = &v
	}
	return EffectivePriceRecord{
		InstrumentID:    lq.InstrumentID,
		PriceDate:       lq.QuoteDate,
		Price:           lq.Price,
		Currency:        lq.Currency,
		Source:          lq.Source,
		IsLive:          true,
		QuotedAt:        &quotedAt,
		PrevCloseMicros: prev,
	}
}

func overlayLiveQuote(rec EffectivePriceRecord, lq liveQuoteOverlay) (EffectivePriceRecord, bool) {
	if !lq.QuoteDate.After(rec.PriceDate) {
		return rec, false
	}
	return effectivePriceFromLive(lq), true
}

type pricePoint struct {
	price    decimal.Decimal
	currency string
}

type priceHistory struct {
	dates []time.Time
	vals  []pricePoint
}

func loadPriceHistoryWithLatest(ctx context.Context, q *sqlcdb.Queries, instrumentIDs []int64, fromDate, asOf time.Time, now time.Time) (map[int64]priceHistory, map[int64]EffectivePriceRecord, error) {
	out := make(map[int64]priceHistory, len(instrumentIDs))
	latestOut := make(map[int64]EffectivePriceRecord, len(instrumentIDs))
	if len(instrumentIDs) == 0 {
		return out, latestOut, nil
	}
	idsJSON, err := json.Marshal(instrumentIDs)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal instrument ids: %w", err)
	}
	idsArg := string(idsJSON)
	fromStr := fromDate.Format("2006-01-02")
	asOfStr := asOf.Format("2006-01-02")

	type seedRow struct {
		date     string
		micros   int64
		currency string
		source   string
		isManual bool
		ok       bool
	}
	seeds := make(map[int64]seedRow, len(instrumentIDs))

	seedMarketRows, err := q.ListLatestMarketPricesAsOfForInstruments(ctx, sqlcdb.ListLatestMarketPricesAsOfForInstrumentsParams{
		InstrumentIdsJson: idsArg,
		AsOf:              fromStr,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("market price seeds: %w", err)
	}
	for _, r := range seedMarketRows {
		seeds[r.InstrumentID] = seedRow{
			date:     r.PriceDate,
			micros:   r.PriceMicros,
			currency: r.Currency,
			source:   r.Source,
			isManual: false,
			ok:       true,
		}
	}

	seedManualRows, err := q.ListLatestManualPricesAsOfForInstruments(ctx, sqlcdb.ListLatestManualPricesAsOfForInstrumentsParams{
		InstrumentIdsJson: idsArg,
		AsOf:              fromStr,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("manual price seeds: %w", err)
	}
	for _, r := range seedManualRows {
		if prev, exists := seeds[r.InstrumentID]; !exists || r.PriceDate >= prev.date {
			seeds[r.InstrumentID] = seedRow{
				date:     r.PriceDate,
				micros:   r.PriceMicros,
				currency: r.Currency,
				source:   string(PriceSourceManual),
				isManual: true,
				ok:       true,
			}
		}
	}

	marketRows, err := q.ListMarketPriceHistoryRangeForInstruments(ctx, sqlcdb.ListMarketPriceHistoryRangeForInstrumentsParams{
		InstrumentIdsJson: idsArg,
		FromDate:          fromStr,
		AsOf:              asOfStr,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("market price history: %w", err)
	}

	manualRows, err := q.ListManualPriceHistoryRangeForInstruments(ctx, sqlcdb.ListManualPriceHistoryRangeForInstrumentsParams{
		InstrumentIdsJson: idsArg,
		FromDate:          fromStr,
		AsOf:              asOfStr,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("manual price history: %w", err)
	}

	type rowSpan struct {
		start int
		end   int
	}
	marketSpans := make(map[int64]rowSpan, len(instrumentIDs))
	for i := 0; i < len(marketRows); {
		id := marketRows[i].InstrumentID
		j := i + 1
		for j < len(marketRows) && marketRows[j].InstrumentID == id {
			j++
		}
		marketSpans[id] = rowSpan{start: i, end: j}
		i = j
	}

	manualSpans := make(map[int64]rowSpan, len(instrumentIDs))
	for i := 0; i < len(manualRows); {
		id := manualRows[i].InstrumentID
		j := i + 1
		for j < len(manualRows) && manualRows[j].InstrumentID == id {
			j++
		}
		manualSpans[id] = rowSpan{start: i, end: j}
		i = j
	}

	type tailPair struct {
		ID   int64  `json:"id"`
		Date string `json:"date"`
	}
	needSource := make([]tailPair, 0, len(instrumentIDs))

	for _, id := range instrumentIDs {
		seed := seeds[id]
		mkSpan := marketSpans[id]
		mnSpan := manualSpans[id]
		market := marketRows[mkSpan.start:mkSpan.end]
		manual := manualRows[mnSpan.start:mnSpan.end]
		n := len(market) + len(manual)
		if seed.ok {
			n++
		}
		if n == 0 {
			continue
		}
		h := priceHistory{dates: make([]time.Time, 0, n), vals: make([]pricePoint, 0, n)}
		var tailDate time.Time
		var tailDateStr string
		var tailPoint pricePoint
		var tailIsManual bool
		var tailFromSeed bool
		if seed.ok {
			d, err := parseDate(seed.date)
			if err != nil {
				return nil, nil, err
			}
			pt := pricePoint{price: money.ScaledIntToDecimal(seed.micros, money.ScaleMicros), currency: seed.currency}
			h.dates = append(h.dates, d)
			h.vals = append(h.vals, pt)
			tailDate, tailDateStr, tailPoint, tailIsManual, tailFromSeed = d, seed.date, pt, seed.isManual, true
		}
		mi, ni := 0, 0
		for mi < len(market) || ni < len(manual) {
			var rDate, ccy string
			var micros int64
			var isManual bool
			switch {
			case ni < len(manual) && (mi >= len(market) || manual[ni].PriceDate < market[mi].PriceDate):
				rDate, micros, ccy, isManual = manual[ni].PriceDate, manual[ni].PriceMicros, manual[ni].Currency, true
				ni++
			case mi < len(market) && ni < len(manual) && manual[ni].PriceDate == market[mi].PriceDate:
				rDate, micros, ccy, isManual = manual[ni].PriceDate, manual[ni].PriceMicros, manual[ni].Currency, true
				mi++
				ni++
			default:
				rDate, micros, ccy, isManual = market[mi].PriceDate, market[mi].PriceMicros, market[mi].Currency, false
				mi++
			}
			d, err := parseDate(rDate)
			if err != nil {
				return nil, nil, err
			}
			pt := pricePoint{price: money.ScaledIntToDecimal(micros, money.ScaleMicros), currency: ccy}
			h.dates = append(h.dates, d)
			h.vals = append(h.vals, pt)
			tailDate, tailDateStr, tailPoint, tailIsManual, tailFromSeed = d, rDate, pt, isManual, false
		}
		out[id] = h
		src := string(PriceSourceManual)
		if !tailIsManual {
			if tailFromSeed {
				src = seed.source
			} else {
				src = ""
				needSource = append(needSource, tailPair{ID: id, Date: tailDateStr})
			}
		}
		latestOut[id] = EffectivePriceRecord{
			InstrumentID: id,
			PriceDate:    tailDate,
			Price:        tailPoint.price,
			Currency:     tailPoint.currency,
			Source:       src,
			IsManual:     tailIsManual,
		}
	}

	if len(needSource) > 0 {
		pairsJSON, err := json.Marshal(needSource)
		if err != nil {
			return nil, nil, fmt.Errorf("marshal tail pairs: %w", err)
		}
		srcRows, err := q.ListMarketPriceSourcesForPairs(ctx, string(pairsJSON))
		if err != nil {
			return nil, nil, fmt.Errorf("market price tail sources: %w", err)
		}
		for _, r := range srcRows {
			rec := latestOut[r.InstrumentID]
			rec.Source = r.Source
			latestOut[r.InstrumentID] = rec
		}
	}

	live, err := loadLiveQuoteOverlays(ctx, q, asOf, now)
	if err != nil {
		return nil, nil, err
	}
	for _, id := range instrumentIDs {
		lq, ok := live[id]
		if !ok {
			continue
		}
		rec, exists := latestOut[id]
		if exists {
			updated, applied := overlayLiveQuote(rec, lq)
			if !applied {
				continue
			}
			latestOut[id] = updated
		} else {
			latestOut[id] = effectivePriceFromLive(lq)
		}
		pt := pricePoint{price: lq.Price, currency: lq.Currency}
		h := out[id]
		if n := len(h.dates); n > 0 && h.dates[n-1].Equal(asOf) {
			h.vals[n-1] = pt
		} else {
			h.dates = append(h.dates, asOf)
			h.vals = append(h.vals, pt)
		}
		out[id] = h
	}

	return out, latestOut, nil
}

func lookupHistoricalPrice(history map[int64]priceHistory, instrumentID int64, asOf time.Time) *pricePoint {
	h, ok := history[instrumentID]
	if !ok {
		return nil
	}
	idx := sort.Search(len(h.dates), func(i int) bool { return h.dates[i].After(asOf) }) - 1
	if idx < 0 {
		return nil
	}
	v := h.vals[idx]
	return &v
}

func loadTransactions(ctx context.Context, q *sqlcdb.Queries, asOf time.Time, accountID *int64, wrapper string, instrumentID *int64) ([]txRow, error) {
	var accountArg, wrapperArg, instrumentArg interface{}
	if accountID != nil {
		accountArg = *accountID
	}
	if wrapper != "ALL" && wrapper != "" {
		wrapperArg = wrapper
	}
	if instrumentID != nil {
		instrumentArg = *instrumentID
	}
	rows, err := q.ListPortfolioTransactions(ctx, sqlcdb.ListPortfolioTransactionsParams{
		TradeDate: asOf.Format("2006-01-02"), AccountID: accountArg, TaxWrapper: wrapperArg, InstrumentID: instrumentArg,
	})
	if err != nil {
		return nil, fmt.Errorf("list portfolio transactions: %w", err)
	}
	txs := make([]txRow, 0, len(rows))
	for _, r := range rows {
		d, err := parseDate(r.TradeDate)
		if err != nil {
			return nil, err
		}
		tx := txRow{
			id: r.ID, accountID: r.AccountID, accountName: r.AccountName, taxWrapper: r.TaxWrapper,
			txType: r.TxType, tradeDate: d,
			quantity:    money.ScaledIntToDecimal(r.QuantityE8, money.ScaleE8),
			unitPrice:   money.ScaledIntToDecimal(r.UnitPriceMicros, money.ScaleMicros),
			grossAmount: money.ScaledIntToDecimal(r.GrossAmountMinor, money.ScaleMinor),
			fee:         money.ScaledIntToDecimal(r.FeeMinor, money.ScaleMinor),
			tax:         money.ScaledIntToDecimal(r.TaxMinor, money.ScaleMinor),
			netAmount:   money.ScaledIntToDecimal(r.NetAmountMinor, money.ScaleMinor),
			currency:    r.Currency, notes: r.Notes,
		}
		if r.InstrumentID.Valid {
			v := r.InstrumentID.Int64
			tx.instrumentID = &v
		}
		if r.FxRateE6.Valid {
			v := money.ScaledIntToDecimal(r.FxRateE6.Int64, money.ScaleE6)
			tx.fxRate = &v
		}
		txs = append(txs, tx)
	}
	sort.SliceStable(txs, func(i, j int) bool {
		if !txs[i].tradeDate.Equal(txs[j].tradeDate) {
			return txs[i].tradeDate.Before(txs[j].tradeDate)
		}
		if txTypeOrd(txTypeOrder, txs[i].txType) != txTypeOrd(txTypeOrder, txs[j].txType) {
			return txTypeOrd(txTypeOrder, txs[i].txType) < txTypeOrd(txTypeOrder, txs[j].txType)
		}
		return txs[i].id < txs[j].id
	})
	return txs, nil
}

func txTypeOrd(m map[string]int, k string) int {
	if v, ok := m[k]; ok {
		return v
	}
	return 99
}

func loadSplits(ctx context.Context, q *sqlcdb.Queries, asOf time.Time) (map[int64][]splitEvent, error) {
	rows, err := q.ListMarketSplitsUpTo(ctx, asOf.Format("2006-01-02"))
	if err != nil {
		return nil, fmt.Errorf("list market splits: %w", err)
	}
	out := map[int64][]splitEvent{}
	for _, r := range rows {
		d, err := parseDate(r.SplitDate)
		if err != nil {
			return nil, err
		}
		out[r.InstrumentID] = append(out[r.InstrumentID], splitEvent{
			date: d, ratio: money.ScaledIntToDecimal(r.RatioE6, money.ScaleE6),
		})
	}
	return out, nil
}

func instrumentIDsOf(txs []txRow) []int64 {
	seen := map[int64]bool{}
	var ids []int64
	for _, tx := range txs {
		if tx.instrumentID != nil && !seen[*tx.instrumentID] {
			seen[*tx.instrumentID] = true
			ids = append(ids, *tx.instrumentID)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}
