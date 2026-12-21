package portfolio

import (
	"context"
	"sort"
	"strconv"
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
		AssetClass: inst.assetClass, NativeCurrency: inst.currency,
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

// withWeights sets WeightPct on rows in place, sorts them by value
// (ticker/MIC tiebreaks), and returns the same slice. All callers pass
// freshly built row slices they do not reuse afterwards, so the previous
// defensive clone only cost an extra slice allocation/copy per call.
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

// ComputeReport computes the full Investments overview: positions,
// groups, summary, and performance rates.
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

	// Account options: accountsMap iteration is
	// unordered, so sort by (name nocase, id) like _query_accounts.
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

	// Aggregate by instrument for the flat position view.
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

		accIDs := make([]int64, 0, len(agg.accounts))
		for id := range agg.accounts {
			accIDs = append(accIDs, id)
		}
		sort.Slice(accIDs, func(i, j int) bool { return accIDs[i] < accIDs[j] })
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
		wrappers := make([]string, 0, len(wrapperSet))
		for w := range wrapperSet {
			wrappers = append(wrappers, w)
		}
		sort.Strings(wrappers)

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

	wrapperMarketValues := map[string]decimal.Decimal{}
	wrapperKeys := make([]string, 0, len(wrapperRaw))
	for w := range wrapperRaw {
		wrapperKeys = append(wrapperKeys, w)
	}
	sort.Strings(wrapperKeys)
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

	groups := []PositionGroup{}
	switch groupMode {
	case GroupByAccount:
		perAccount := map[int64][]PositionRow{}
		perAccountRealized := map[int64]decimal.Decimal{}
		perAccountDividends := map[int64]decimal.Decimal{}
		perAccountFees := map[int64]decimal.Decimal{}
		for key, acc := range book.ledgers {
			inst, okI := instrumentsMap[key.instrumentID]
			account, okA := accountsMap[key.accountID]
			if !okI || !okA {
				continue
			}
			perAccountRealized[key.accountID] = perAccountRealized[key.accountID].Add(acc.realizedGain)
			perAccountDividends[key.accountID] = perAccountDividends[key.accountID].Add(acc.dividendsNet)
			perAccountFees[key.accountID] = perAccountFees[key.accountID].Add(acc.tradeFees).Add(acc.standaloneFees)
			if len(acc.lots) == 0 {
				continue
			}
			var effPrice *EffectivePriceRecord
			if ep, ok := effectivePrices[key.instrumentID]; ok {
				e := ep
				effPrice = &e
			}
			row := buildPositionRow(inst, []int64{key.accountID}, []string{account.name}, []string{account.taxWrapper}, acc.lots, acc.realizedGain, acc.dividendsNet, acc.tradeFees.Add(acc.standaloneFees), effPrice, fx, currency, asOf)
			perAccount[key.accountID] = append(perAccount[key.accountID], row)
		}
		for _, accID := range sortedKeys(perAccount) {
			account := accountsMap[accID]
			weightedRows := withWeights(perAccount[accID], totalValue)
			gCost, gVal, gUnr := groupTotals(weightedRows)
			tw := account.taxWrapper
			groups = append(groups, PositionGroup{
				Key: "account-" + strconv.FormatInt(accID, 10), Label: account.name,
				Subtitle: account.broker + " · " + account.currency, TaxWrapper: &tw,
				Positions: weightedRows,
				CostBasis: quantizeMoney(gCost), MarketValue: quantizeMoney(gVal), UnrealizedGain: quantizeMoney(gUnr),
				UnrealizedGainPct: safePct(gUnr, gCost),
				RealizedGain:      quantizeMoney(perAccountRealized[accID]),
				DividendsNet:      quantizeMoney(perAccountDividends[accID]),
				Fees:              quantizeMoney(perAccountFees[accID]),
				WeightPct:         groupWeight(gVal, totalValue),
			})
		}
		sort.SliceStable(groups, func(i, j int) bool {
			if !groups[i].MarketValue.Equal(groups[j].MarketValue) {
				return groups[i].MarketValue.GreaterThan(groups[j].MarketValue)
			}
			return strings.ToLower(groups[i].Label) < strings.ToLower(groups[j].Label)
		})

	case GroupByTaxWrapper:
		type wrapperInstKey struct {
			wrapper string
			instID  int64
		}
		perWrapperLots := map[wrapperInstKey][]*mutableLot{}
		perWrapperAccounts := map[wrapperInstKey]map[int64]bool{}
		perWrapperRealized := map[wrapperInstKey]decimal.Decimal{}
		perWrapperDividends := map[wrapperInstKey]decimal.Decimal{}
		perWrapperFees := map[wrapperInstKey]decimal.Decimal{}
		wrapperRealizedTotal := map[string]decimal.Decimal{}
		wrapperDivTotal := map[string]decimal.Decimal{}
		wrapperFeeTotal := map[string]decimal.Decimal{}

		for key, acc := range book.ledgers {
			account, ok := accountsMap[key.accountID]
			if !ok {
				continue
			}
			w := account.taxWrapper
			wrapperRealizedTotal[w] = wrapperRealizedTotal[w].Add(acc.realizedGain)
			wrapperDivTotal[w] = wrapperDivTotal[w].Add(acc.dividendsNet)
			wrapperFeeTotal[w] = wrapperFeeTotal[w].Add(acc.tradeFees).Add(acc.standaloneFees)
			if len(acc.lots) > 0 {
				wk := wrapperInstKey{wrapper: w, instID: key.instrumentID}
				perWrapperLots[wk] = append(perWrapperLots[wk], acc.lots...)
				if perWrapperAccounts[wk] == nil {
					perWrapperAccounts[wk] = map[int64]bool{}
				}
				perWrapperAccounts[wk][key.accountID] = true
				perWrapperRealized[wk] = perWrapperRealized[wk].Add(acc.realizedGain)
				perWrapperDividends[wk] = perWrapperDividends[wk].Add(acc.dividendsNet)
				perWrapperFees[wk] = perWrapperFees[wk].Add(acc.tradeFees).Add(acc.standaloneFees)
			}
		}

		activeSet := map[string]bool{}
		for wk := range perWrapperLots {
			activeSet[wk.wrapper] = true
		}
		activeWrappers := make([]string, 0, len(activeSet))
		for w := range activeSet {
			activeWrappers = append(activeWrappers, w)
		}
		sort.Strings(activeWrappers)

		for _, w := range activeWrappers {
			rowsForW := []PositionRow{}
			// Deterministic instrument order; _with_weights re-sorts.
			var instIDs []int64
			for wk := range perWrapperLots {
				if wk.wrapper == w {
					instIDs = append(instIDs, wk.instID)
				}
			}
			sort.Slice(instIDs, func(i, j int) bool { return instIDs[i] < instIDs[j] })
			for _, instID := range instIDs {
				wk := wrapperInstKey{wrapper: w, instID: instID}
				inst, ok := instrumentsMap[instID]
				if !ok {
					continue
				}
				accIDs := make([]int64, 0, len(perWrapperAccounts[wk]))
				for id := range perWrapperAccounts[wk] {
					accIDs = append(accIDs, id)
				}
				sort.Slice(accIDs, func(i, j int) bool { return accIDs[i] < accIDs[j] })
				accNames := []string{}
				for _, id := range accIDs {
					if a, ok := accountsMap[id]; ok {
						accNames = append(accNames, a.name)
					}
				}
				var effPrice *EffectivePriceRecord
				if ep, ok := effectivePrices[instID]; ok {
					e := ep
					effPrice = &e
				}
				rowsForW = append(rowsForW, buildPositionRow(inst, accIDs, accNames, []string{w}, perWrapperLots[wk], perWrapperRealized[wk], perWrapperDividends[wk], perWrapperFees[wk], effPrice, fx, currency, asOf))
			}
			weightedRows := withWeights(rowsForW, totalValue)
			gCost, gVal, gUnr := groupTotals(weightedRows)
			subtitle := "Taxable wrapper"
			if w == "IKE" || w == "IKZE" {
				subtitle = "Tax-exempt wrapper"
			}
			tw := w
			groups = append(groups, PositionGroup{
				Key: "wrapper-" + w, Label: w, Subtitle: subtitle, TaxWrapper: &tw,
				Positions: weightedRows,
				CostBasis: quantizeMoney(gCost), MarketValue: quantizeMoney(gVal), UnrealizedGain: quantizeMoney(gUnr),
				UnrealizedGainPct: safePct(gUnr, gCost),
				RealizedGain:      quantizeMoney(wrapperRealizedTotal[w]),
				DividendsNet:      quantizeMoney(wrapperDivTotal[w]),
				Fees:              quantizeMoney(wrapperFeeTotal[w]),
				WeightPct:         groupWeight(gVal, totalValue),
			})
		}
		sort.SliceStable(groups, func(i, j int) bool {
			if !groups[i].MarketValue.Equal(groups[j].MarketValue) {
				return groups[i].MarketValue.GreaterThan(groups[j].MarketValue)
			}
			return groups[i].Label < groups[j].Label
		})

	case GroupByAssetClass:
		perClass := map[string][]PositionRow{}
		classRealized := map[string]decimal.Decimal{}
		classDividends := map[string]decimal.Decimal{}
		classFees := map[string]decimal.Decimal{}
		for key, acc := range book.ledgers {
			inst, ok := instrumentsMap[key.instrumentID]
			if !ok {
				continue
			}
			cls := strings.ToUpper(strings.TrimSpace(inst.assetClass))
			if cls == "" {
				cls = "OTHER"
			}
			classRealized[cls] = classRealized[cls].Add(acc.realizedGain)
			classDividends[cls] = classDividends[cls].Add(acc.dividendsNet)
			classFees[cls] = classFees[cls].Add(acc.tradeFees).Add(acc.standaloneFees)
		}
		for _, pos := range positions {
			cls := strings.ToUpper(strings.TrimSpace(pos.AssetClass))
			if cls == "" {
				cls = "OTHER"
			}
			perClass[cls] = append(perClass[cls], pos)
		}
		classKeys := make([]string, 0, len(perClass))
		for cls := range perClass {
			classKeys = append(classKeys, cls)
		}
		sort.Strings(classKeys)
		for _, cls := range classKeys {
			rowsForCls := perClass[cls]
			gCost, gVal, gUnr := groupTotals(rowsForCls)
			groups = append(groups, PositionGroup{
				Key:               "asset_class-" + cls,
				Label:             cls,
				Positions:         rowsForCls,
				CostBasis:         quantizeMoney(gCost),
				MarketValue:       quantizeMoney(gVal),
				UnrealizedGain:    quantizeMoney(gUnr),
				UnrealizedGainPct: safePct(gUnr, gCost),
				RealizedGain:      quantizeMoney(classRealized[cls]),
				DividendsNet:      quantizeMoney(classDividends[cls]),
				Fees:              quantizeMoney(classFees[cls]),
				WeightPct:         groupWeight(gVal, totalValue),
			})
		}
		sort.SliceStable(groups, func(i, j int) bool {
			if !groups[i].MarketValue.Equal(groups[j].MarketValue) {
				return groups[i].MarketValue.GreaterThan(groups[j].MarketValue)
			}
			return groups[i].Label < groups[j].Label
		})
	}

	// Performance metrics: XIRR, CAGR, TWR.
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
		firstDate := series[0].Date
		lastDate := series[len(series)-1].Date
		if days := int(lastDate.Sub(firstDate).Hours() / 24); days > 0 {
			if decOne.Add(*twr).GreaterThan(decZero) {
				cagr = CalculateCAGR(decOne, decOne.Add(*twr), firstDate, lastDate)
			}
		}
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

// GetPositionDetail computes the position drill-down for one instrument.
// Returns (nil, nil) when the instrument does not exist.
func GetPositionDetail(ctx context.Context, q *sqlcdb.Queries, instrumentID int64, opts ReportOptions) (*PositionDetail, error) {
	now := resolveNow(opts.Now)
	asOf := normalizeAsOfAt(opts.AsOfDate, now)
	currency := normalizeReportingCurrency(opts.ReportingCurrency)
	wrapper := normalizeTaxWrapper(opts.TaxWrapper)

	instrumentsMap, err := loadInstruments(ctx, q)
	if err != nil {
		return nil, err
	}
	inst, ok := instrumentsMap[instrumentID]
	if !ok {
		return nil, nil
	}
	fx, err := loadFXConverter(ctx, q, asOf)
	if err != nil {
		return nil, err
	}
	effectivePrices, err := loadLatestEffectivePrices(ctx, q, asOf, now)
	if err != nil {
		return nil, err
	}
	txs, err := loadTransactions(ctx, q, asOf, opts.AccountID, wrapper, &instrumentID)
	if err != nil {
		return nil, err
	}
	splits, err := loadSplits(ctx, q, asOf)
	if err != nil {
		return nil, err
	}

	var effPrice *EffectivePriceRecord
	if ep, ok := effectivePrices[instrumentID]; ok {
		e := ep
		effPrice = &e
	}
	var unitPriceRep *decimal.Decimal
	priceSource := PriceSourceCost
	if effPrice != nil {
		v := fx.convert(effPrice.Price, effPrice.Currency, string(currency), asOf, nil)
		unitPriceRep = &v
		priceSource = PriceSourceLabel(effPrice.Source)
	}

	book := newLedgerBook(fx, currency, splits)
	txViews := []PositionTransactionView{}
	for _, tx := range txs {
		extCF, _ := book.applyTransaction(tx)
		txViews = append(txViews, PositionTransactionView{
			ID: tx.id, TradeDate: tx.tradeDate, AccountID: tx.accountID, AccountName: tx.accountName,
			TaxWrapper: tx.taxWrapper, TxType: tx.txType, Quantity: tx.quantity, UnitPrice: tx.unitPrice,
			GrossAmount: tx.grossAmount, Fee: tx.fee, Tax: tx.tax, NetAmount: tx.netAmount,
			Currency: tx.currency, ReportingAmount: quantizeMoney(extCF.Neg()), Notes: tx.notes,
		})
	}
	book.applySplitsUpToAll(asOf)

	openLots := []OpenLotView{}
	totalQty := decZero
	totalCost := decZero
	totalMV := decZero
	totalRealized := decZero
	totalDividends := decZero
	totalFees := decZero
	for _, acc := range book.ledgers {
		totalRealized = totalRealized.Add(acc.realizedGain)
		totalDividends = totalDividends.Add(acc.dividendsNet)
		totalFees = totalFees.Add(acc.tradeFees).Add(acc.standaloneFees)
		for _, lot := range acc.lots {
			lotCost := lot.remainingQuantity.Mul(lot.unitCostReporting)
			lotMV := lotCost
			if unitPriceRep != nil {
				lotMV = lot.remainingQuantity.Mul(*unitPriceRep)
			}
			lotUnr := lotMV.Sub(lotCost)
			totalQty = totalQty.Add(lot.remainingQuantity)
			totalCost = totalCost.Add(lotCost)
			totalMV = totalMV.Add(lotMV)
			openLots = append(openLots, OpenLotView{
				TxID: lot.txID, AccountID: lot.accountID, AccountName: lot.accountName,
				TaxWrapper: lot.taxWrapper, InstrumentID: lot.instrumentID, TradeDate: lot.tradeDate,
				OriginalQuantity: lot.originalQuantity, RemainingQuantity: lot.remainingQuantity,
				UnitCost: quantizeMoney(lot.unitCostReporting), CostBasis: quantizeMoney(lotCost),
				MarketValue: quantizeMoney(lotMV), UnrealizedGain: quantizeMoney(lotUnr),
				UnrealizedGainPct: safePct(lotUnr, lotCost), NativeCurrency: lot.nativeCurrency,
			})
		}
	}
	sort.Slice(openLots, func(i, j int) bool {
		if !openLots[i].TradeDate.Equal(openLots[j].TradeDate) {
			return openLots[i].TradeDate.Before(openLots[j].TradeDate)
		}
		return openLots[i].TxID < openLots[j].TxID
	})
	sort.Slice(txViews, func(i, j int) bool {
		if !txViews[i].TradeDate.Equal(txViews[j].TradeDate) {
			return txViews[i].TradeDate.After(txViews[j].TradeDate)
		}
		return txViews[i].ID > txViews[j].ID
	})

	avgUnitCost := decZero
	if totalQty.GreaterThan(decZero) {
		avgUnitCost = totalCost.Div(totalQty)
	}
	totalUnr := totalMV.Sub(totalCost)

	var unitPriceReporting *decimal.Decimal
	if unitPriceRep != nil {
		v := quantizeMoney(*unitPriceRep)
		unitPriceReporting = &v
	}

	return &PositionDetail{
		AsOfDate: asOf, ReportingCurrency: currency, InstrumentID: inst.id, Ticker: inst.ticker,
		Name: inst.name, ExchangeMIC: inst.exchangeMIC, ISIN: inst.isin, AssetClass: inst.assetClass,
		NativeCurrency: inst.currency, EffectivePrice: effPrice, UnitPriceReporting: unitPriceReporting,
		PriceSource: priceSource, Quantity: totalQty, AvgUnitCost: quantizeMoney(avgUnitCost),
		CostBasis: quantizeMoney(totalCost), MarketValue: quantizeMoney(totalMV),
		UnrealizedGain: quantizeMoney(totalUnr), UnrealizedGainPct: safePct(totalUnr, totalCost),
		RealizedGain: quantizeMoney(totalRealized), DividendsNet: quantizeMoney(totalDividends),
		Fees: quantizeMoney(totalFees), OpenLots: openLots, Transactions: txViews,
		MissingFXCurrencies: fx.missingSorted(),
	}, nil
}
