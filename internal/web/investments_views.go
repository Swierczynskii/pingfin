package web

import (
	"fmt"
	"html/template"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
	"pingfin/internal/portfolio"
	"pingfin/internal/timeutil"
)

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
	Currency              string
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
	unitPrice := "-"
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
		PositionHref:     template.URL(fmt.Sprintf("/investments/positions/%d?%s", p.InstrumentID, filterQS)),
		InstrumentID:     p.InstrumentID,
		Ticker:           p.Ticker,
		Name:             p.Name,
		ExchangeMIC:      p.ExchangeMIC,
		TaxWrappers:      wrappers,
		QuantityStr:      invFormatQtyWithUnit(p.Quantity, p.QuantityUnit),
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
		Currency:              ccy,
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
	case "GOLD":
		return tr.Translate(lang, "investments.asset_class_gold")
	case "CRYPTO":
		return tr.Translate(lang, "investments.asset_class_crypto")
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
		footerWeight = money.Hundred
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
		AsOfDateStr:          report.AsOfDate.Format(timeutil.DateLayout),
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
