package portfolio

import (
	"context"
	"sort"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
)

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
		NativeCurrency: inst.currency, QuantityUnit: inst.quantityUnit,
		EffectivePrice: effPrice, UnitPriceReporting: unitPriceReporting,
		PriceSource: priceSource, Quantity: totalQty, AvgUnitCost: quantizeMoney(avgUnitCost),
		CostBasis: quantizeMoney(totalCost), MarketValue: quantizeMoney(totalMV),
		UnrealizedGain: quantizeMoney(totalUnr), UnrealizedGainPct: safePct(totalUnr, totalCost),
		RealizedGain: quantizeMoney(totalRealized), DividendsNet: quantizeMoney(totalDividends),
		Fees: quantizeMoney(totalFees), OpenLots: openLots, Transactions: txViews,
		MissingFXCurrencies: fx.missingSorted(),
	}, nil
}
