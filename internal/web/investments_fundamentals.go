package web

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/portfolio"
)

type invFundamentalsView struct {
	IsFund               bool
	PeTrailingStr        string
	PeForwardStr         string
	PbRatioStr           string
	DividendYieldStr     string
	MarketCapStr         string
	BetaStr              string
	SectorStr            string
	IndustryStr          string
	NextEarningsDateStr  string
	ExpenseRatioStr      string
	DistributionYieldStr string
	CategoryStr          string
	MarketCapAumStr      string
	RangeLowStr          string
	RangeHighStr         string
	HasRangeBar          bool
	HasRangeMarker       bool
	RangeMarkerStyle     template.CSS
	CurrentPriceStr      string
	HasFetchedAt         bool
	FetchedAtStr         string
}

func invIsFundAssetClass(assetClass string) bool {
	switch strings.ToUpper(strings.TrimSpace(assetClass)) {
	case "ETF", "BOND_ETF":
		return true
	default:
		return false
	}
}

func invFormatNullableRatioE4(value sql.NullInt64) string {
	if !value.Valid {
		return "—"
	}
	ratio := decimal.NewFromInt(value.Int64).Div(decimal.NewFromInt(10000))
	return ratio.StringFixed(2)
}

func invFormatNullableBps(value sql.NullInt64) string {
	if !value.Valid {
		return "—"
	}
	pct := decimal.NewFromInt(value.Int64).Div(decimal.NewFromInt(100))
	return invFormatPctDec(pct, false)
}

func invFormatNullableMarketCap(value sql.NullInt64, currency sql.NullString, fallback string) string {
	if !value.Valid {
		return "—"
	}
	ccy := fallback
	if currency.Valid && strings.TrimSpace(currency.String) != "" {
		ccy = strings.ToUpper(strings.TrimSpace(currency.String))
	}
	amount := decimal.NewFromInt(value.Int64).Div(decimal.NewFromInt(100))
	return invFormatMoneyDec(amount, ccy)
}

func invFormatNullablePriceMicros(value sql.NullInt64, currency string) string {
	if !value.Valid {
		return "—"
	}
	price := decimal.NewFromInt(value.Int64).Div(decimal.NewFromInt(1000000))
	return invFormatMoneyDec(price, currency)
}

func invFormatNullableText(value sql.NullString) string {
	if !value.Valid || strings.TrimSpace(value.String) == "" {
		return "—"
	}
	return strings.TrimSpace(value.String)
}

func invFormatFetchedDate(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
		if parsed, err := time.Parse(layout, trimmed); err == nil {
			return parsed.Format("2006-01-02")
		}
	}
	if len(trimmed) >= 10 {
		return trimmed[:10]
	}
	return trimmed
}

func invRangeMarkerStyle(price, low, high decimal.Decimal) template.CSS {
	pct := decimal.NewFromInt(50)
	if high.GreaterThan(low) {
		pct = price.Sub(low).Div(high.Sub(low)).Mul(decimal.NewFromInt(100))
	}
	pctFloat, _ := pct.Float64()
	if pctFloat < 0 {
		pctFloat = 0
	}
	if pctFloat > 100 {
		pctFloat = 100
	}
	return template.CSS(fmt.Sprintf("left: %.2f%%;", pctFloat))
}

func invFundamentalsViewFrom(detail *portfolio.PositionDetail, row sqlcdb.InstrumentFundamental, hasRow bool) invFundamentalsView {
	if !hasRow {
		row = sqlcdb.InstrumentFundamental{}
	}
	marketCap := invFormatNullableMarketCap(row.MarketCapMinor, row.MarketCapCurrency, detail.NativeCurrency)
	dividendYield := invFormatNullableBps(row.DividendYieldBps)
	view := invFundamentalsView{
		IsFund:               invIsFundAssetClass(detail.AssetClass),
		PeTrailingStr:        invFormatNullableRatioE4(row.PeTrailingE4),
		PeForwardStr:         invFormatNullableRatioE4(row.PeForwardE4),
		PbRatioStr:           invFormatNullableRatioE4(row.PbRatioE4),
		DividendYieldStr:     dividendYield,
		MarketCapStr:         marketCap,
		BetaStr:              invFormatNullableRatioE4(row.BetaE4),
		SectorStr:            invFormatNullableText(row.Sector),
		IndustryStr:          invFormatNullableText(row.Industry),
		NextEarningsDateStr:  invFormatNullableText(row.NextEarningsDate),
		ExpenseRatioStr:      invFormatNullableBps(row.ExpenseRatioBps),
		DistributionYieldStr: dividendYield,
		CategoryStr:          invFormatNullableText(row.Category),
		MarketCapAumStr:      marketCap,
		RangeLowStr:          invFormatNullablePriceMicros(row.Week52LowMicros, detail.NativeCurrency),
		RangeHighStr:         invFormatNullablePriceMicros(row.Week52HighMicros, detail.NativeCurrency),
	}
	if !hasRow {
		return view
	}
	if row.Week52LowMicros.Valid && row.Week52HighMicros.Valid && row.Week52HighMicros.Int64 >= row.Week52LowMicros.Int64 && row.Week52HighMicros.Int64 > 0 {
		view.HasRangeBar = true
		if detail.EffectivePrice != nil {
			low := decimal.NewFromInt(row.Week52LowMicros.Int64).Div(decimal.NewFromInt(1000000))
			high := decimal.NewFromInt(row.Week52HighMicros.Int64).Div(decimal.NewFromInt(1000000))
			view.HasRangeMarker = true
			view.RangeMarkerStyle = invRangeMarkerStyle(detail.EffectivePrice.Price, low, high)
			view.CurrentPriceStr = invFormatMoneyDec(detail.EffectivePrice.Price, detail.EffectivePrice.Currency)
		}
	}
	fetched := invFormatFetchedDate(row.FetchedAt)
	if fetched != "" {
		view.HasFetchedAt = true
		view.FetchedAtStr = fetched
	}
	return view
}

func invLoadFundamentalsView(ctx context.Context, mgr *db.DBManager, detail *portfolio.PositionDetail) (invFundamentalsView, error) {
	row, err := mgr.ReadQueries().GetInstrumentFundamentals(ctx, detail.InstrumentID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return invFundamentalsViewFrom(detail, sqlcdb.InstrumentFundamental{}, false), nil
		}
		return invFundamentalsView{}, err
	}
	return invFundamentalsViewFrom(detail, row, true), nil
}
