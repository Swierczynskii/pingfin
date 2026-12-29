package portfolio

import (
	"context"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
)

func buildPositionRow(inst instrumentRow, accountIDs []int64, accountNames, wrappers []string, lots []*mutableLot, realized, dividends, fees decimal.Decimal, effPrice *EffectivePriceRecord, fx *fxConverter, reporting ReportingCurrency, asOf time.Time) PositionRow {
	quantity := decZero
	costBasis := decZero
	for _, lot := range lots {
		quantity = quantity.Add(lot.remainingQuantity)
		costBasis = costBasis.Add(lot.remainingQuantity.Mul(lot.unitCostReporting))
	}
	avgUnitCost := decZero
	if quantity.GreaterThan(decZero) {
		avgUnitCost = costBasis.Div(quantity)
	}

	var unitPriceRep *decimal.Decimal
	marketValue := costBasis
	priceSource := PriceSourceCost
	var priceDate *time.Time
	isManual := false
	isLive := false
	var quotedAt *time.Time
	var prevClose *int64
	if effPrice != nil {
		v := fx.convert(effPrice.Price, effPrice.Currency, string(reporting), asOf, nil)
		unitPriceRep = &v
		marketValue = quantity.Mul(v)
		priceSource = PriceSourceLabel(effPrice.Source)
		d := effPrice.PriceDate
		priceDate = &d
		isManual = effPrice.IsManual
		isLive = effPrice.IsLive
		if effPrice.QuotedAt != nil {
			q := *effPrice.QuotedAt
			quotedAt = &q
		}
		if effPrice.PrevCloseMicros != nil {
			p := *effPrice.PrevCloseMicros
			prevClose = &p
		}
	}
	unrealized := marketValue.Sub(costBasis)

	row := PositionRow{
		InstrumentID: inst.id, Ticker: inst.ticker, Name: inst.name, ExchangeMIC: inst.exchangeMIC,
		AssetClass: inst.assetClass, NativeCurrency: inst.currency, QuantityUnit: inst.quantityUnit,
		AccountIDs: accountIDs, AccountNames: accountNames, TaxWrappers: wrappers,
		Quantity: quantity, AvgUnitCost: quantizeMoney(avgUnitCost), CostBasis: quantizeMoney(costBasis),
		MarketValue: quantizeMoney(marketValue), UnrealizedGain: quantizeMoney(unrealized),
		UnrealizedGainPct: safePct(unrealized, costBasis),
		RealizedGain:      quantizeMoney(realized), DividendsNet: quantizeMoney(dividends), Fees: quantizeMoney(fees),
		WeightPct: decZero, PriceSource: priceSource, PriceDate: priceDate, IsManualPrice: isManual,
		IsLive: isLive, QuotedAt: quotedAt, PrevCloseMicros: prevClose,
	}
	if unitPriceRep != nil {
		v := quantizeMoney(*unitPriceRep)
		row.UnitPrice = &v
	}
	return row
}

func withWeights(rows []PositionRow, totalValue decimal.Decimal) []PositionRow {
	for i := range rows {
		if totalValue.GreaterThan(decZero) {
			rows[i].WeightPct = quantizePct(rows[i].MarketValue.Div(totalValue).Mul(decHundred))
		} else {
			rows[i].WeightPct = decZero
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if !rows[i].MarketValue.Equal(rows[j].MarketValue) {
			return rows[i].MarketValue.GreaterThan(rows[j].MarketValue)
		}
		if li, lj := strings.ToLower(rows[i].Ticker), strings.ToLower(rows[j].Ticker); li != lj {
			return li < lj
		}
		return rows[i].ExchangeMIC < rows[j].ExchangeMIC
	})
	return rows
}

func groupTotals(rows []PositionRow) (cost, value, unrealized decimal.Decimal) {
	for _, r := range rows {
		value = value.Add(r.MarketValue)
		cost = cost.Add(r.CostBasis)
	}
	return cost, value, value.Sub(cost)
}

func groupWeight(value, total decimal.Decimal) decimal.Decimal {
	if total.GreaterThan(decZero) {
		return quantizePct(value.Div(total).Mul(decHundred))
	}
	return decZero
}

func ComputeReportAndSeries(ctx context.Context, q *sqlcdb.Queries, opts ReportOptions) (*PortfolioReport, []PerformancePoint, error) {
	now := resolveNow(opts.Now)
	asOf := normalizeAsOfAt(opts.AsOfDate, now)
	d, err := loadReportData(ctx, q, asOf, now, opts.AccountID, normalizeTaxWrapper(opts.TaxWrapper))
	if err != nil {
		return nil, nil, err
	}
	return computeReportFromData(ctx, q, d, opts)
}

func ComputeReport(ctx context.Context, q *sqlcdb.Queries, opts ReportOptions) (*PortfolioReport, error) {
	rep, _, err := ComputeReportAndSeries(ctx, q, opts)
	return rep, err
}

func computeReportFromData(ctx context.Context, q *sqlcdb.Queries, d *reportData, opts ReportOptions) (*PortfolioReport, []PerformancePoint, error) {
	asOf := d.asOf
	currency := normalizeReportingCurrency(opts.ReportingCurrency)
	wrapper := normalizeTaxWrapper(opts.TaxWrapper)
	groupMode := normalizeGroupBy(opts.GroupBy)
	includePerformance := opts.includePerformance()

	accountsMap := d.accounts
	instrumentsMap := d.instruments
	fx := d.fx
	txs := d.txs
	if includePerformance && len(txs) > 0 {
		if err := d.ensurePriceHistory(ctx, q, asOf); err != nil {
			return nil, nil, err
		}
	} else if len(txs) > 0 {
		if err := d.ensureLatestPrices(ctx, q, asOf); err != nil {
			return nil, nil, err
		}
	}
	effectivePrices := d.latestPrices

	accountOptions := make([]AccountOption, 0, len(accountsMap))
	for _, a := range accountsMap {
		accountOptions = append(accountOptions, AccountOption{ID: a.id, Name: a.name, Broker: a.broker, TaxWrapper: a.taxWrapper, Currency: a.currency})
	}
	sort.Slice(accountOptions, func(i, j int) bool {
		if li, lj := strings.ToLower(accountOptions[i].Name), strings.ToLower(accountOptions[j].Name); li != lj {
			return li < lj
		}
		return accountOptions[i].ID < accountOptions[j].ID
	})

	book, xirrCashFlows, unassignedFees, series := replayLedger(d, currency, asOf, includePerformance)

	type instAgg struct {
		lots            []*mutableLot
		accounts        map[int64]bool
		realized        decimal.Decimal
		dividends       decimal.Decimal
		interest        decimal.Decimal
		tradeFees       decimal.Decimal
		standaloneFees  decimal.Decimal
		totalBoughtCost decimal.Decimal
		firstBuyDate    time.Time
		lastSellDate    time.Time
		hasSell         bool
		ledgerWrappers  map[string]bool
	}
	byInstrument := map[int64]*instAgg{}
	for key, acc := range book.ledgers {
		agg, ok := byInstrument[key.instrumentID]
		if !ok {
			agg = &instAgg{accounts: map[int64]bool{}, ledgerWrappers: map[string]bool{}}
			byInstrument[key.instrumentID] = agg
		}
		agg.lots = append(agg.lots, acc.lots...)
		agg.accounts[key.accountID] = true
		agg.realized = agg.realized.Add(acc.realizedGain)
		agg.dividends = agg.dividends.Add(acc.dividendsNet)
		agg.interest = agg.interest.Add(acc.interestNet)
		agg.tradeFees = agg.tradeFees.Add(acc.tradeFees)
		agg.standaloneFees = agg.standaloneFees.Add(acc.standaloneFees)
		agg.totalBoughtCost = agg.totalBoughtCost.Add(acc.totalBoughtCost)
		if acc.taxWrapper != "" {
			agg.ledgerWrappers[acc.taxWrapper] = true
		}
		if !acc.firstBuyDate.IsZero() && (agg.firstBuyDate.IsZero() || acc.firstBuyDate.Before(agg.firstBuyDate)) {
			agg.firstBuyDate = acc.firstBuyDate
		}
		if acc.hasSell {
			agg.hasSell = true
			if acc.lastSellDate.After(agg.lastSellDate) {
				agg.lastSellDate = acc.lastSellDate
			}
		}
	}

	rawPositions := make([]PositionRow, 0, len(byInstrument))
	closedPositions := []ClosedPositionSummary{}
	totalValue := decZero
	totalCostBasis := decZero
	totalRealized := decZero
	totalDividends := decZero
	totalInterest := decZero
	totalTradeFees := decZero
	totalStandaloneFees := unassignedFees
	var latestPriceDate *time.Time
	wrapperRaw := map[string]decimal.Decimal{}

	for _, instID := range sortedKeys(byInstrument) {
		inst, ok := instrumentsMap[instID]
		if !ok {
			continue
		}
		agg := byInstrument[instID]
		var effPrice *EffectivePriceRecord
		if ep, ok := effectivePrices[instID]; ok {
			e := ep
			effPrice = &e
		}

		totalRealized = totalRealized.Add(agg.realized)
		totalDividends = totalDividends.Add(agg.dividends)
		totalInterest = totalInterest.Add(agg.interest)
		totalTradeFees = totalTradeFees.Add(agg.tradeFees)
		totalStandaloneFees = totalStandaloneFees.Add(agg.standaloneFees)

		openQty := decZero
		for _, lot := range agg.lots {
			openQty = openQty.Add(lot.remainingQuantity)
		}

		var unitPriceRep *decimal.Decimal
		if effPrice != nil {
			v := fx.convert(effPrice.Price, effPrice.Currency, string(currency), asOf, nil)
			unitPriceRep = &v
		}
		for _, lot := range agg.lots {
			if lot.remainingQuantity.LessThanOrEqual(decZero) {
				continue
			}
			val := lot.remainingQuantity.Mul(lot.unitCostReporting)
			if unitPriceRep != nil {
				val = lot.remainingQuantity.Mul(*unitPriceRep)
			}
			w := strings.ToUpper(strings.TrimSpace(lot.taxWrapper))
			if !taxWrappers[w] {
				w = "STANDARD"
			}
			wrapperRaw[w] = wrapperRaw[w].Add(val)
		}

		accIDs := slices.Sorted(maps.Keys(agg.accounts))
		accNames := []string{}
		wrapperSet := map[string]bool{}
		for _, id := range accIDs {
			if a, ok := accountsMap[id]; ok {
				accNames = append(accNames, a.name)
				wrapperSet[a.taxWrapper] = true
			}
		}
		if len(wrapperSet) == 0 {
			for w := range agg.ledgerWrappers {
				wrapperSet[w] = true
			}
		}
		wrappers := slices.Sorted(maps.Keys(wrapperSet))
		if wrappers == nil {
			wrappers = []string{}
		}

		if openQty.LessThanOrEqual(decZero) {
			if !agg.hasSell {
				continue
			}
			totalReturn := agg.realized.Add(agg.dividends).Sub(agg.standaloneFees)
			closedPositions = append(closedPositions, ClosedPositionSummary{
				InstrumentID: inst.id, Ticker: inst.ticker, Name: inst.name, ExchangeMIC: inst.exchangeMIC,
				TaxWrappers: wrappers, FirstBuyDate: agg.firstBuyDate, LastSellDate: agg.lastSellDate,
				TotalBoughtCost:   quantizeMoney(agg.totalBoughtCost),
				RealizedPL:        quantizeMoney(agg.realized),
				NetDividends:      quantizeMoney(agg.dividends),
				Fees:              quantizeMoney(agg.tradeFees.Add(agg.standaloneFees)),
				TotalReturnAmount: quantizeMoney(totalReturn),
				TotalReturnPct:    safePct(totalReturn, agg.totalBoughtCost),
			})
			continue
		}

		if effPrice != nil && (latestPriceDate == nil || effPrice.PriceDate.After(*latestPriceDate)) {
			d := effPrice.PriceDate
			latestPriceDate = &d
		}
		row := buildPositionRow(inst, accIDs, accNames, wrappers, agg.lots, agg.realized, agg.dividends, agg.tradeFees.Add(agg.standaloneFees), effPrice, fx, currency, asOf)
		rawPositions = append(rawPositions, row)
		totalValue = totalValue.Add(row.MarketValue)
		totalCostBasis = totalCostBasis.Add(row.CostBasis)
	}

	sort.SliceStable(closedPositions, func(i, j int) bool {
		if !closedPositions[i].LastSellDate.Equal(closedPositions[j].LastSellDate) {
			return closedPositions[i].LastSellDate.After(closedPositions[j].LastSellDate)
		}
		if li, lj := strings.ToLower(closedPositions[i].Ticker), strings.ToLower(closedPositions[j].Ticker); li != lj {
			return li < lj
		}
		return closedPositions[i].ExchangeMIC < closedPositions[j].ExchangeMIC
	})

	positions := withWeights(rawPositions, totalValue)
	wrapperMarketValues := reconcileWrapperMarketValues(wrapperRaw, totalValue)
	groups := buildPositionGroups(groupMode, book, accountsMap, instrumentsMap, effectivePrices, positions, totalValue, fx, currency, asOf)

	var xirr *decimal.Decimal
	if includePerformance {
		if totalValue.GreaterThan(decZero) {
			xirrCashFlows = append(xirrCashFlows, CashFlow{Date: asOf, Amount: totalValue})
		}
		xirr = CalculateXIRR(xirrCashFlows, 100, 1e-9)
	}
	var twr, cagr *decimal.Decimal
	if len(series) > 0 {
		v := quantizeRate(series[len(series)-1].TwrPct.Div(decHundred))
		twr = &v
		cagr = cagrFromTWR(*twr, series[0].Date, series[len(series)-1].Date)
	}

	totalRealized = totalRealized.Add(book.accountAdjustments)
	totalInterest = totalInterest.Add(book.accountInterest)

	totalUnrealized := totalValue.Sub(totalCostBasis)
	totalFees := totalTradeFees.Add(totalStandaloneFees)
	totalReturn := totalUnrealized.Add(totalRealized).Add(totalDividends).Add(totalInterest).Sub(totalStandaloneFees)

	return &PortfolioReport{
		AsOfDate:          asOf,
		ReportingCurrency: currency,
		AccountID:         opts.AccountID,
		TaxWrapper:        wrapper,
		GroupBy:           groupMode,
		Summary: PortfolioSummary{
			Currency: currency, TotalValue: quantizeMoney(totalValue), CostBasis: quantizeMoney(totalCostBasis),
			UnrealizedGain: quantizeMoney(totalUnrealized), UnrealizedGainPct: safePct(totalUnrealized, totalCostBasis),
			RealizedGain: quantizeMoney(totalRealized), DividendsNet: quantizeMoney(totalDividends),
			Fees: quantizeMoney(totalFees), TotalReturn: quantizeMoney(totalReturn),
			XIRR: xirr, CAGR: cagr, TWR: twr, OpenPositionsCount: len(positions),
		},
		Positions: positions, ClosedPositions: closedPositions, Groups: groups, Accounts: accountOptions,
		LatestPriceDate: latestPriceDate, LatestFXDate: fx.latestFXDate,
		MissingFXCurrencies: fx.missingSorted(), WrapperMarketValues: wrapperMarketValues,
	}, series, nil
}

func reconcileWrapperMarketValues(wrapperRaw map[string]decimal.Decimal, totalValue decimal.Decimal) map[string]decimal.Decimal {
	wrapperMarketValues := map[string]decimal.Decimal{}
	wrapperKeys := slices.Sorted(maps.Keys(wrapperRaw))
	sumWrapper := decZero
	for _, w := range wrapperKeys {
		if wrapperRaw[w].IsZero() {
			continue
		}
		q := quantizeMoney(wrapperRaw[w])
		wrapperMarketValues[w] = q
		sumWrapper = sumWrapper.Add(q)
	}
	if residual := totalValue.Sub(sumWrapper); !residual.IsZero() {
		target := ""
		for _, w := range wrapperKeys {
			q, ok := wrapperMarketValues[w]
			if !ok {
				continue
			}
			if target == "" || q.Abs().GreaterThan(wrapperMarketValues[target].Abs()) {
				target = w
			}
		}
		if target != "" {
			wrapperMarketValues[target] = wrapperMarketValues[target].Add(residual)
		}
	}
	return wrapperMarketValues
}
