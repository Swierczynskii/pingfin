package portfolio

import (
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

func buildPositionGroups(
	groupMode GroupByMode,
	book *ledgerBook,
	accountsMap map[int64]accountRow,
	instrumentsMap map[int64]instrumentRow,
	effectivePrices map[int64]EffectivePriceRecord,
	positions []PositionRow,
	totalValue decimal.Decimal,
	fx *fxConverter,
	currency ReportingCurrency,
	asOf time.Time,
) []PositionGroup {
	switch groupMode {
	case GroupByAccount:
		return buildAccountGroups(book, accountsMap, instrumentsMap, effectivePrices, totalValue, fx, currency, asOf)
	case GroupByTaxWrapper:
		return buildTaxWrapperGroups(book, accountsMap, instrumentsMap, effectivePrices, totalValue, fx, currency, asOf)
	case GroupByAssetClass:
		return buildAssetClassGroups(book, instrumentsMap, positions, totalValue)
	default:
		return []PositionGroup{}
	}
}

func buildAccountGroups(
	book *ledgerBook,
	accountsMap map[int64]accountRow,
	instrumentsMap map[int64]instrumentRow,
	effectivePrices map[int64]EffectivePriceRecord,
	totalValue decimal.Decimal,
	fx *fxConverter,
	currency ReportingCurrency,
	asOf time.Time,
) []PositionGroup {
	groups := []PositionGroup{}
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
	return groups
}

func buildTaxWrapperGroups(
	book *ledgerBook,
	accountsMap map[int64]accountRow,
	instrumentsMap map[int64]instrumentRow,
	effectivePrices map[int64]EffectivePriceRecord,
	totalValue decimal.Decimal,
	fx *fxConverter,
	currency ReportingCurrency,
	asOf time.Time,
) []PositionGroup {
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
	activeWrappers := slices.Sorted(maps.Keys(activeSet))

	groups := []PositionGroup{}
	for _, w := range activeWrappers {
		rowsForW := []PositionRow{}
		var instIDs []int64
		for wk := range perWrapperLots {
			if wk.wrapper == w {
				instIDs = append(instIDs, wk.instID)
			}
		}
		slices.Sort(instIDs)
		for _, instID := range instIDs {
			wk := wrapperInstKey{wrapper: w, instID: instID}
			inst, ok := instrumentsMap[instID]
			if !ok {
				continue
			}
			accIDs := slices.Sorted(maps.Keys(perWrapperAccounts[wk]))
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
	return groups
}

func buildAssetClassGroups(
	book *ledgerBook,
	instrumentsMap map[int64]instrumentRow,
	positions []PositionRow,
	totalValue decimal.Decimal,
) []PositionGroup {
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
	groups := []PositionGroup{}
	for _, cls := range slices.Sorted(maps.Keys(perClass)) {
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
	return groups
}
