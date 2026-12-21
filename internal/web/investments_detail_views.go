package web

import (
	"fmt"
	"html/template"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
	"pingfin/internal/portfolio"
	"pingfin/internal/timeutil"
)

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

func invDetailViewFrom(d *portfolio.PositionDetail) invDetailView {
	ccy := string(d.ReportingCurrency)
	view := invDetailView{
		AsOfDateStr:            d.AsOfDate.Format(timeutil.DateLayout),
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
		view.EffectivePriceDateStr = d.EffectivePrice.PriceDate.Format(timeutil.DateLayout)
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
			TradeDateStr:           lot.TradeDate.Format(timeutil.DateLayout),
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
			TradeDateStr:   tx.TradeDate.Format(timeutil.DateLayout),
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
	if status.OverLimit || width.GreaterThan(money.Hundred) {
		width = money.Hundred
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
		FirstBuyDateStr:    p.FirstBuyDate.Format(timeutil.DateLayout),
		LastSellDateStr:    p.LastSellDate.Format(timeutil.DateLayout),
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
