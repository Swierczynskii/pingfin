package web

import (
	"fmt"
	"html/template"
	"strings"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
	"pingfin/internal/portfolio"
	"pingfin/internal/timeutil"
)

type dashCurrencyOptionView struct {
	Code    string
	Href    string
	Pressed string
}

type dashTileView struct {
	ID           string
	Href         string
	ColorToken   string
	HeatmapClass string
	Label        string
	Subtitle     string
	TitleDetail  string
	CategoryKey  string
	ValueStr     string
	WeightStr    string
	Change1MStr  string
	HasChange1M  bool
	Style        template.CSS
	SizeClass    string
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
	TwrStr            string
	TwrDelta          string
	CagrStr           string
	CagrDelta         string
	HasMissingFX      bool
	MissingFXJoined   string
	Freshness         dashFreshnessView
	CurrencyOptions   []dashCurrencyOptionView
	HasTiles          bool
	Tiles             []dashTileView
	Slices            []dashSliceView
	Legend            []dashLegendView
	Categories        []dashCategoryView
	Pillars           dashAllocationBreakdownView
	Currency          dashAllocationBreakdownView
	Wrapper           dashAllocationBreakdownView
	HistoryURL        string
	MonthlyReturns    monthlyReturnsView
	Rebalance         dashRebalanceView
	QuoteFreshness    quoteFreshnessView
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

func dashAllocationLabel(tr *Translator, lang, columnKey, id, label string) string {
	if strings.HasPrefix(id, "pillar-") {
		return tr.Translate(lang, "category."+strings.TrimPrefix(id, "pillar-"))
	}
	if columnKey == "common.tax_wrapper" {
		return tr.TranslateEnum(lang, "tax_wrapper", label)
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
			ID: sl.ID, Href: sl.Href, Label: dashAllocationLabel(tr, lang, columnKey, sl.ID, sl.Label),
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
		LatestMarketPriceDateStr: "-",
		LatestFXRateDateStr:      "-",
		ETLStatus:                "",
		MissingCPICount:          f.MissingCPILotsCount,
		HasMissingCPI:            f.MissingCPILotsCount > 0,
	}
	if f.LatestMarketPriceDate != nil {
		fresh.LatestMarketPriceDateStr = f.LatestMarketPriceDate.Format(timeutil.DateLayout)
	}
	if f.LatestFXRateDate != nil {
		fresh.LatestFXRateDateStr = f.LatestFXRateDate.Format(timeutil.DateLayout)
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
	if snap.TotalNetWorth.GreaterThan(decimal.Zero) {
		totalWeight = invFormatPctDec(money.Hundred, false)
	}

	v := dashDashboardView{
		ReportingCurrency: ccy,
		AsOfDateStr:       snap.AsOfDate.Format(timeutil.DateLayout),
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
			v.DeltaReferenceStr = snap.DeltaReferenceDate.Format(timeutil.DateLayout)
		}
	}
	for _, opt := range reportingCurrencies {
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
		tier := tile.HeatmapTier
		if tier == "" {
			tier = portfolio.HeatmapTierForChange(tile.Change1MPct)
		}
		var change1MStr string
		hasChange1M := tile.Change1MPct != nil
		if hasChange1M {
			change1MStr = invFormatPct(tile.Change1MPct, true)
		}
		v.Tiles = append(v.Tiles, dashTileView{
			ID: tile.ID, Href: tile.Href, ColorToken: tile.ColorToken,
			HeatmapClass: "heatmap-tier--" + tier,
			Label:        label, Subtitle: sub, TitleDetail: detail, CategoryKey: catKey,
			ValueStr:    invFormatMoneyDec(tile.Value, ccy),
			WeightStr:   invFormatPctDec(tile.WeightPct, false),
			Change1MStr: change1MStr,
			HasChange1M: hasChange1M,
			Style: template.CSS(fmt.Sprintf("left: %.4f%%; top: %.4f%%; width: %.4f%%; height: %.4f%%;",
				tile.X, tile.Y, tile.Width, tile.Height)),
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
