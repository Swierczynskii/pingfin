package portfolio

import (
	"context"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
	"pingfin/internal/timeutil"
)

type PositionPricePoint struct {
	Date  time.Time
	Price decimal.Decimal
}

type PositionTradeMarker struct {
	Date        time.Time
	Type        string
	Price       decimal.Decimal
	Quantity    decimal.Decimal
	AccountName string
}

type PositionChartData struct {
	InstrumentID int64
	Ticker       string
	Currency     string
	AsOfDate     time.Time
	Prices       []PositionPricePoint
	Markers      []PositionTradeMarker
	AvgCost      *decimal.Decimal
}

func cumulativeSplitFactorAfter(events []splitEvent, d time.Time) decimal.Decimal {
	factor := decOne
	for _, s := range events {
		if d.Before(s.date) && s.ratio.GreaterThan(decZero) && !s.ratio.Equal(decOne) {
			factor = factor.Mul(s.ratio)
		}
	}
	return factor
}

func GetPositionChartData(ctx context.Context, q *sqlcdb.Queries, instrumentID int64, opts ReportOptions) (*PositionChartData, error) {
	now := resolveNow(opts.Now)
	asOf := normalizeAsOfAt(opts.AsOfDate, now)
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
	txs, err := loadTransactions(ctx, q, asOf, opts.AccountID, wrapper, &instrumentID)
	if err != nil {
		return nil, err
	}
	splits, err := loadSplits(ctx, q, asOf)
	if err != nil {
		return nil, err
	}
	instSplits := splits[instrumentID]

	fromDate := timeutil.Date(1900, time.January, 1)
	historyMap, _, err := loadPriceHistoryWithLatest(ctx, q, []int64{instrumentID}, fromDate, asOf, now)
	if err != nil {
		return nil, err
	}

	prices := []PositionPricePoint{}
	if h, ok := historyMap[instrumentID]; ok {
		prices = make([]PositionPricePoint, 0, len(h.dates))
		for i, d := range h.dates {
			pt := h.vals[i]
			nativePrice := fx.convert(pt.price, pt.currency, inst.currency, d, nil)
			factor := cumulativeSplitFactorAfter(instSplits, d)
			adjusted := money.RoundHalfUp(nativePrice.Div(factor), 6)
			prices = append(prices, PositionPricePoint{
				Date:  d,
				Price: adjusted,
			})
		}
	}

	book := newLedgerBook(fx, ReportingCurrency(inst.currency), splits)
	markers := []PositionTradeMarker{}
	for _, tx := range txs {
		_, _ = book.applyTransaction(tx)
		if tx.txType == "BUY" || tx.txType == "SELL" {
			nativePrice := fx.convert(tx.unitPrice, tx.currency, inst.currency, tx.tradeDate, tx.fxRate)
			factor := cumulativeSplitFactorAfter(instSplits, tx.tradeDate)
			adjusted := money.RoundHalfUp(nativePrice.Div(factor), 6)
			markers = append(markers, PositionTradeMarker{
				Date:        tx.tradeDate,
				Type:        tx.txType,
				Price:       adjusted,
				Quantity:    tx.quantity,
				AccountName: tx.accountName,
			})
		}
	}
	book.applySplitsUpToAll(asOf)

	totalQty := decZero
	totalCost := decZero
	for _, acc := range book.ledgers {
		for _, lot := range acc.lots {
			totalQty = totalQty.Add(lot.remainingQuantity)
			totalCost = totalCost.Add(lot.remainingQuantity.Mul(lot.unitCostReporting))
		}
	}

	var avgCost *decimal.Decimal
	if totalQty.GreaterThan(decZero) {
		v := money.RoundHalfUp(totalCost.Div(totalQty), 6)
		avgCost = &v
	}

	return &PositionChartData{
		InstrumentID: inst.id,
		Ticker:       inst.ticker,
		Currency:     inst.currency,
		AsOfDate:     asOf,
		Prices:       prices,
		Markers:      markers,
		AvgCost:      avgCost,
	}, nil
}
