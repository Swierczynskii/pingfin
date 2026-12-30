package portfolio

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/bonds"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/timeutil"
)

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

func latestMarketPriceDate(ctx context.Context, q *sqlcdb.Queries, asOf time.Time) (*time.Time, error) {
	v, err := q.GetLatestMarketPriceDateAsOf(ctx, timeutil.FormatISODate(asOf))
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

func investmentChange1MPct(rd *reportData, fx *fxConverter, instrumentID int64, currency ReportingCurrency, refDate, asOf time.Time) *decimal.Decimal {
	ptRef, dRef, okRef := lookupHistoricalPriceAt(rd.priceHistory, instrumentID, refDate)
	ptAsOf, dAsOf, okAsOf := lookupHistoricalPriceAt(rd.priceHistory, instrumentID, asOf)
	if !okRef || !okAsOf || ptRef.price.LessThanOrEqual(decZero) || ptAsOf.price.LessThanOrEqual(decZero) {
		return nil
	}
	pRefRep := fx.convert(ptRef.price, ptRef.currency, string(currency), refDate, nil)
	pAsOfRep := fx.convert(ptAsOf.price, ptAsOf.currency, string(currency), asOf, nil)
	if pRefRep.LessThanOrEqual(decZero) || pAsOfRep.LessThanOrEqual(decZero) {
		return nil
	}
	instSplits := rd.splits[instrumentID]
	adjRef := pRefRep.Div(cumulativeSplitFactorAfter(instSplits, dRef))
	adjAsOf := pAsOfRep.Div(cumulativeSplitFactorAfter(instSplits, dAsOf))
	return safePct(adjAsOf.Sub(adjRef), adjRef)
}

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
	if len(rd.txs) > 0 {
		if err := rd.ensurePriceHistory(ctx, q, asOf); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	refDate := asOf.AddDate(0, 0, -30)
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
			colorToken: investmentColorTokens[palIdx], paletteIndex: palIdx,
			change1MPct:  investmentChange1MPct(rd, fx, pos.InstrumentID, currency, refDate, asOf),
			groupedCount: 1, lotCount: 1,
		})
	}

	bondsTotal := decZero
	activeBondCount := 0
	missingCPILots := 0
	seriesTotals := map[string]decimal.Decimal{}
	seriesRefTotals := map[string]decimal.Decimal{}
	seriesAsOfHeldTotals := map[string]decimal.Decimal{}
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
		lotPln := money.MinorToDecimal(valuation.EarlyRedemptionNetValueMinor)
		lotVal := quantizeMoney(fx.convert(lotPln, "PLN", string(currency), asOf, nil))
		bondsTotal = bondsTotal.Add(lotVal)
		addCurrencyValue("PLN", lotVal)
		addWrapperValue(string(lot.TaxWrapper), lotVal)
		if lotVal.GreaterThan(decZero) {
			st := string(lot.SeriesType)
			seriesTotals[st] = seriesTotals[st].Add(lotVal)
			seriesLots[st] = append(seriesLots[st], lot)
			if !dateOnly(lot.PurchaseDate).After(refDate) {
				valRef := data.bondEvaluators[i].Valuate(refDate)
				if valRef.RemainingQuantity > 0 {
					qty := decimal.NewFromInt(int64(valuation.RemainingQuantity))
					refUnitPln := money.MinorToDecimal(valRef.EarlyRedemptionNetValueMinor).Div(decimal.NewFromInt(int64(valRef.RemainingQuantity)))
					asOfUnitPln := money.MinorToDecimal(valuation.EarlyRedemptionNetValueMinor).Div(qty)
					seriesRefTotals[st] = seriesRefTotals[st].Add(fx.convert(refUnitPln.Mul(qty), "PLN", string(currency), refDate, nil))
					seriesAsOfHeldTotals[st] = seriesAsOfHeldTotals[st].Add(fx.convert(asOfUnitPln.Mul(qty), "PLN", string(currency), asOf, nil))
				}
			}
		}
	}
	bondsTotal = quantizeMoney(bondsTotal)
	for _, st := range slices.Sorted(maps.Keys(seriesTotals)) {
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
		var bondChange1M *decimal.Decimal
		if refTotal := seriesRefTotals[st]; refTotal.GreaterThan(decZero) {
			bondChange1M = safePct(seriesAsOfHeldTotals[st].Sub(refTotal), refTotal)
		}
		rawTiles = append(rawTiles, rawTreemapItem{
			id: "bond-series-" + st, label: st, subtitle: subtitle,
			category: CategoryBonds, categoryLabel: bondMeta.label,
			value: seriesVal, href: href,
			colorToken: PaletteTokens[1], paletteIndex: 1, change1MPct: bondChange1M, groupedCount: 1, lotCount: len(lotsInSeries),
		})
	}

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
			subtitle = strings.Join(slices.Sorted(maps.Keys(ccySet)), ", ")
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
	missingFX := slices.Sorted(maps.Keys(missingSet))
	if missingFX == nil {
		missingFX = []string{}
	}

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
