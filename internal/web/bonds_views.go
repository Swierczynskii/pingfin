package web

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	bondsPkg "pingfin/internal/bonds"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/sqlutil"
	"pingfin/internal/timeutil"
)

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

type bondsCPIView struct {
	YearMonth string
	YoyBps    int64
	YoyFmt    string
	Notes     string
}

type bondsNBPRateView struct {
	EffectiveDate string
	RateBps       int64
	RateFmt       string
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

type bondsCollected struct {
	rows             []bondRowView
	redemptions      []bondRedemptionRowView
	cpiRecords       []bondsPkg.CPIMonthlyRecord
	totalCostMinor   int64
	totalGrossMinor  int64
	totalNetMinor    int64
	missingCPIMonths []string
}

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
			pct := decimal.NewFromInt(sum.NetProfitMinor).Mul(money.Hundred).Div(decimal.NewFromInt(sum.CostBasisMinor))
			sum.ReturnPctSort = pct.String()
		}
		if totalNetMinor > 0 {
			pct := decimal.NewFromInt(sum.NetMinor).Mul(money.Hundred).Div(decimal.NewFromInt(totalNetMinor))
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

func bondsCPIMapFromRecords(cpiRecords []bondsPkg.CPIMonthlyRecord) map[string]int64 {
	cpiRows := make([]bondsPkg.CPIMonthlyRow, 0, len(cpiRecords))
	for _, rec := range cpiRecords {
		cpiRows = append(cpiRows, bondsPkg.CPIMonthlyRow{YearMonth: rec.YearMonth, YoyBps: rec.YoyBps, Notes: rec.Notes})
	}
	return bondsPkg.BuildBondCPIMap(cpiRows)
}

func bondRedemptionView(lot bondsPkg.BondLot, red bondsPkg.BondRedemption) bondRedemptionRowView {
	payout := "-"
	if red.PayoutNetMinor != nil {
		payout = bondsFormatPln(*red.PayoutNetMinor)
	}
	return bondRedemptionRowView{
		LotID: lot.ID, EmissionCode: lot.EmissionCode, SeriesType: lot.SeriesType,
		Redemption: red, PayoutFmt: payout, DateFmt: red.RedemptionDate.Format(timeutil.DateLayout),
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
			PurchaseDateFmt: lot.PurchaseDate.Format(timeutil.DateLayout),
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
	asOfStr := asOf.Format(timeutil.DateLayout)
	seriesSummaries := bondsSeriesSummaries(collected.rows, asOfStr, collected.totalNetMinor)
	var latestCPI *bondsCPIView
	if len(collected.cpiRecords) > 0 {
		rec := collected.cpiRecords[0]
		latestCPI = &bondsCPIView{YearMonth: rec.YearMonth, YoyBps: rec.YoyBps, YoyFmt: bondsFormatBps(rec.YoyBps), Notes: rec.Notes}
	}
	var latestNBPRate *bondsNBPRateView
	if row, nerr := h.readQueries().LatestNBPReferenceRateAsOf(ctx, asOfStr); nerr == nil {
		latestNBPRate = &bondsNBPRateView{
			EffectiveDate: row.EffectiveDate,
			RateBps:       row.RateBps,
			RateFmt:       bondsFormatBps(row.RateBps),
		}
	} else if !errors.Is(nerr, sql.ErrNoRows) && !sqlutil.IsNoSuchTable(nerr) {
		return nil, nerr
	}
	data := map[string]any{
		"Title":                  "PingFin | Treasury Bonds",
		"ActiveNav":              "bonds",
		"as_of":                  asOfStr,
		"series_summaries":       seriesSummaries,
		"total_quantity":         totalQuantity,
		"total_weight_fmt":       bondsFormatWeightPct(collected.totalNetMinor, collected.totalNetMinor),
		"cpi_records":            bondsCPIViews(collected.cpiRecords),
		"latest_cpi":             latestCPI,
		"latest_nbp_rate":        latestNBPRate,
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
	setBanner(data, banner, "banner")
	return data, nil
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
		cpiFmt := "-"
		if p.CPIYoyBps != nil {
			cpiFmt = bondsFormatBps(*p.CPIYoyBps)
		}
		periods = append(periods, bondsPeriodRowView{
			PeriodNo:     p.PeriodNo,
			StartDateFmt: p.StartDate.Format(timeutil.DateLayout), EndDateFmt: p.EndDate.Format(timeutil.DateLayout),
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
		"Title":                          fmt.Sprintf("PingFin | %s", lot.EmissionCode),
		"ActiveNav":                      "bonds",
		"as_of":                          asOf.Format(timeutil.DateLayout),
		"lot":                            *lot,
		"lot_purchase_price_fmt":         bondsFormatPln(lot.PurchasePriceMinor),
		"lot_early_fee_fmt":              bondsFormatPln(lot.EarlyRedemptionFeeMinor),
		"lot_purchase_date_fmt":          lot.PurchaseDate.Format(timeutil.DateLayout),
		"valuation":                      valuation,
		"periods":                        periods,
		"lot_redemptions":                redRows,
		"error_message":                  errorMessage,
		"val_maturity_date_fmt":          valuation.MaturityDate.Format(timeutil.DateLayout),
		"val_effective_date_fmt":         valuation.EffectiveValuationDate.Format(timeutil.DateLayout),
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
