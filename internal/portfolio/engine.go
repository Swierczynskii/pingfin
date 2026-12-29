package portfolio

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
	"pingfin/internal/timeutil"
)

type ReportingCurrency string

const (
	CurrencyPLN ReportingCurrency = "PLN"
	CurrencyUSD ReportingCurrency = "USD"
)

type GroupByMode string

const (
	GroupByPosition   GroupByMode = "position"
	GroupByAccount    GroupByMode = "account"
	GroupByTaxWrapper GroupByMode = "tax_wrapper"
	GroupByAssetClass GroupByMode = "asset_class"
)

type PriceSourceLabel string

const (
	PriceSourceManual   PriceSourceLabel = "MANUAL"
	PriceSourceYFinance PriceSourceLabel = "YFINANCE"
	PriceSourceCost     PriceSourceLabel = "COST"
)

var (
	decZero    = money.Zero
	decOne     = money.One
	decHundred = money.Hundred
)

var taxWrappers = map[string]bool{"STANDARD": true, "IKE": true, "IKZE": true, "OKI": true}

var txTypeOrder = map[string]int{
	"DEPOSIT": 0, "FX_IN": 1, "BUY": 2, "DIVIDEND": 3, "DIVIDEND_REVERSAL": 4,
	"INTEREST": 5, "SELL": 6, "FEE": 7, "TAX": 8, "FX_OUT": 9, "WITHDRAWAL": 10,
	"ADJUSTMENT": 11,
}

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

type PositionRow struct {
	InstrumentID      int64
	Ticker            string
	Name              string
	ExchangeMIC       string
	AssetClass        string
	NativeCurrency    string
	QuantityUnit      string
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

type PerformancePoint struct {
	Date      time.Time
	Value     decimal.Decimal
	CostBasis decimal.Decimal
	TwrPct    decimal.Decimal
}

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
	QuantityUnit        string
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

type TwrPeriod struct {
	Date        time.Time
	EndingValue decimal.Decimal
	NetCashFlow decimal.Decimal
}

type CashFlow struct {
	Date   time.Time
	Amount decimal.Decimal
}

type instrumentRow struct {
	id           int64
	isin         *string
	exchangeMIC  string
	ticker       string
	name         string
	assetClass   string
	currency     string
	quantityUnit string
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

func quantizeMoney(value decimal.Decimal) decimal.Decimal {
	if value.Exponent() == -2 {
		return value
	}
	return money.QuantizeMoney(value)
}

func quantizePct(value decimal.Decimal) decimal.Decimal {
	return money.QuantizePct(value)
}

func quantizeRate(value decimal.Decimal) decimal.Decimal {
	return money.QuantizeRate(value)
}

func safePct(numerator, denominator decimal.Decimal) *decimal.Decimal {
	if denominator.LessThanOrEqual(decZero) {
		return nil
	}
	v := quantizePct(numerator.Div(denominator).Mul(decHundred))
	return &v
}

func dateOnly(t time.Time) time.Time {
	return timeutil.Date(t.Year(), t.Month(), t.Day())
}

func parseDate(s string) (time.Time, error) {
	t, err := timeutil.ParseISODate(s)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse date %q: %w", s, err)
	}
	return t, nil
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
	return slices.Sorted(maps.Keys(m))
}
