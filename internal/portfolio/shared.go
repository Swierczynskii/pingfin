package portfolio

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/db/sqlcdb"
)

type reportData struct {
	accounts     map[int64]accountRow
	allAccounts  []sqlcdb.Account
	instruments  map[int64]instrumentRow
	fx           *fxConverter
	latestPrices map[int64]EffectivePriceRecord
	txs          []txRow
	splits       map[int64][]splitEvent
	asOf         time.Time
	now          time.Time

	priceHistory  map[int64]priceHistory
	loadedHistory bool
}

func loadReportData(ctx context.Context, q *sqlcdb.Queries, asOf time.Time, now time.Time, accountID *int64, wrapper string) (*reportData, error) {
	allAccounts, err := q.ListAccounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("list accounts: %w", err)
	}
	accounts := make(map[int64]accountRow, len(allAccounts))
	for _, a := range allAccounts {
		if a.IsArchived == 0 {
			accounts[a.ID] = accountRow{id: a.ID, name: a.Name, broker: a.Broker, taxWrapper: a.TaxWrapper, currency: a.Currency}
		}
	}
	instruments, err := loadInstruments(ctx, q)
	if err != nil {
		return nil, err
	}
	fx, err := loadFXConverter(ctx, q, asOf)
	if err != nil {
		return nil, err
	}
	txs, err := loadTransactions(ctx, q, asOf, accountID, wrapper, nil)
	if err != nil {
		return nil, err
	}
	splits, err := loadSplits(ctx, q, asOf)
	if err != nil {
		return nil, err
	}
	return &reportData{
		accounts: accounts, allAccounts: allAccounts, instruments: instruments,
		fx: fx, txs: txs, splits: splits, asOf: asOf, now: now,
	}, nil
}

func (d *reportData) ensureLatestPrices(ctx context.Context, q *sqlcdb.Queries, asOf time.Time) error {
	if d.latestPrices != nil {
		return nil
	}
	latestPrices, err := loadLatestEffectivePrices(ctx, q, asOf, d.now)
	if err != nil {
		return err
	}
	d.latestPrices = latestPrices
	return nil
}

func (d *reportData) ensurePriceHistory(ctx context.Context, q *sqlcdb.Queries, asOf time.Time) error {
	if d.loadedHistory {
		return nil
	}
	fromDate := asOf.AddDate(0, 0, -30)
	for _, tx := range d.txs {
		if tx.tradeDate.Before(fromDate) {
			fromDate = tx.tradeDate
		}
	}
	history, latestPrices, err := loadPriceHistoryWithLatest(ctx, q, instrumentIDsOf(d.txs), fromDate, asOf, d.now)
	if err != nil {
		return err
	}
	d.priceHistory = history
	d.latestPrices = latestPrices
	d.loadedHistory = true
	return nil
}

func replayLedger(d *reportData, currency ReportingCurrency, asOf time.Time, includePerformance bool) (*ledgerBook, []CashFlow, decimal.Decimal, []PerformancePoint) {
	book := newLedgerBook(d.fx, currency, d.splits)
	xirrCashFlows := make([]CashFlow, 0, len(d.txs))
	unassignedFees := decZero
	apply := func(tx txRow) {
		extCF, acctFee := book.applyTransaction(tx)
		if !extCF.IsZero() {
			xirrCashFlows = append(xirrCashFlows, CashFlow{Date: tx.tradeDate, Amount: extCF.Neg()})
		}
		unassignedFees = unassignedFees.Add(acctFee)
	}

	if !includePerformance || len(d.txs) == 0 {
		for _, tx := range d.txs {
			apply(tx)
		}
		book.applySplitsUpToAll(asOf)
		if includePerformance {
			return book, xirrCashFlows, unassignedFees, []PerformancePoint{}
		}
		return book, xirrCashFlows, unassignedFees, nil
	}

	firstDate := d.txs[0].tradeDate
	txsSorted := true
	for i := 1; i < len(d.txs); i++ {
		if d.txs[i].tradeDate.Before(d.txs[i-1].tradeDate) {
			txsSorted = false
			break
		}
	}
	var txByDate map[time.Time][]txRow
	dateSet := make(map[time.Time]bool, len(d.txs)+1)
	dateSet[asOf] = true
	if !txsSorted {
		txByDate = make(map[time.Time][]txRow, len(d.txs))
	}
	for _, tx := range d.txs {
		if !txsSorted {
			txByDate[tx.tradeDate] = append(txByDate[tx.tradeDate], tx)
		}
		dateSet[tx.tradeDate] = true
	}
	for _, h := range d.priceHistory {
		for _, dd := range h.dates {
			if !dd.Before(firstDate) && !dd.After(asOf) {
				dateSet[dd] = true
			}
		}
	}
	sortedDates := make([]time.Time, 0, len(dateSet))
	for dd := range dateSet {
		if !dd.Before(firstDate) && !dd.After(asOf) {
			sortedDates = append(sortedDates, dd)
		}
	}
	sort.Slice(sortedDates, func(i, j int) bool { return sortedDates[i].Before(sortedDates[j]) })

	points := make([]PerformancePoint, 0, len(sortedDates))
	cumulativeTWR := decOne
	priorValue := decZero
	txIdx := 0
	for _, curDate := range sortedDates {
		dailyCF := decZero
		applyDayTx := func(tx txRow) {
			extCF, acctFee := book.applyTransaction(tx)
			dailyCF = dailyCF.Add(extCF)
			if !extCF.IsZero() {
				xirrCashFlows = append(xirrCashFlows, CashFlow{Date: tx.tradeDate, Amount: extCF.Neg()})
			}
			unassignedFees = unassignedFees.Add(acctFee)
		}
		if txsSorted {
			for txIdx < len(d.txs) && !d.txs[txIdx].tradeDate.After(curDate) {
				applyDayTx(d.txs[txIdx])
				txIdx++
			}
		} else {
			for _, tx := range txByDate[curDate] {
				applyDayTx(tx)
			}
		}
		book.applySplitsUpToAll(curDate)

		totalValue := decZero
		totalCost := decZero
		for key, acc := range book.ledgers {
			if acc.openQty.LessThanOrEqual(decZero) {
				continue
			}
			totalCost = totalCost.Add(acc.openCost)
			if point := lookupHistoricalPrice(d.priceHistory, key.instrumentID, curDate); point != nil {
				unitValRep := d.fx.convert(point.price, point.currency, string(currency), curDate, nil)
				totalValue = totalValue.Add(acc.openQty.Mul(unitValRep))
			} else {
				totalValue = totalValue.Add(acc.openCost)
			}
		}

		cumulativeTWR, _ = chainTWRStep(cumulativeTWR, priorValue, totalValue, dailyCF)
		priorValue = totalValue
		twrPct := quantizePct(cumulativeTWR.Sub(decOne).Mul(decHundred))
		points = append(points, PerformancePoint{
			Date: curDate, Value: quantizeMoney(totalValue), CostBasis: quantizeMoney(totalCost), TwrPct: twrPct,
		})
	}
	return book, xirrCashFlows, unassignedFees, points
}
