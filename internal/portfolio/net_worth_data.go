package portfolio

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/bonds"
	"pingfin/internal/db/sqlcdb"
	"pingfin/internal/money"
)

type cashKey struct {
	accountID int64
	currency  string
}

type cashSeries struct {
	accountName string
	dates       []time.Time
	balances    []decimal.Decimal
}

type cashBucket struct {
	accountID   int64
	accountName string
	currency    string
	asOfDate    time.Time
	balance     decimal.Decimal
}

type netWorthData struct {
	fx             *fxConverter
	asOf           time.Time
	currency       ReportingCurrency
	cashHistory    map[cashKey]cashSeries
	manualCashKeys map[cashKey]bool
	flowTxs        []txRow
	bondLots       []bonds.BondLot
	bondEvaluators []*bonds.BondLotEvaluator
	bondCPIMap     map[string]int64
	bondOverrides  map[int64]map[int64]int64
}

var cashFundingTxTypes = map[string]bool{
	"DEPOSIT": true, "WITHDRAWAL": true, "FX_IN": true, "FX_OUT": true,
}

func minorOf(d decimal.Decimal) int64 {
	return money.DecimalToMinor(d)
}

func transactionCashDeltaMinor(txType string, grossMinor, feeMinor, taxMinor, netMinor int64) int64 {
	switch txType {
	case "BUY":
		if netMinor < 0 {
			return netMinor
		}
		if grossMinor != 0 {
			return -(abs64(grossMinor) + feeMinor + taxMinor)
		}
		return -abs64(netMinor)
	case "SELL":
		if netMinor != 0 {
			return abs64(netMinor)
		}
		if v := abs64(grossMinor) - feeMinor - taxMinor; v > 0 {
			return v
		}
		return 0
	case "DEPOSIT", "FX_IN", "INTEREST":
		if netMinor != 0 {
			return abs64(netMinor)
		}
		return abs64(grossMinor)
	case "WITHDRAWAL", "FX_OUT":
		if netMinor != 0 {
			return -abs64(netMinor)
		}
		return -abs64(grossMinor)
	case "DIVIDEND":
		if netMinor != 0 {
			return abs64(netMinor)
		}
		if v := abs64(grossMinor) - feeMinor - taxMinor; v > 0 {
			return v
		}
		return 0
	case "DIVIDEND_REVERSAL":
		if netMinor != 0 {
			return -abs64(netMinor)
		}
		if v := abs64(grossMinor) - feeMinor - taxMinor; v > 0 {
			return -v
		}
		return 0
	case "FEE":
		if netMinor != 0 {
			return -abs64(netMinor)
		}
		if feeMinor > 0 {
			return -feeMinor
		}
		return -abs64(grossMinor)
	case "TAX":
		if netMinor != 0 {
			return -abs64(netMinor)
		}
		if taxMinor > 0 {
			return -taxMinor
		}
		return -abs64(grossMinor)
	case "ADJUSTMENT":
		return netMinor
	}
	return 0
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func derivedBrokerageCashSeries(txs []txRow, activeTypes map[int64]string, excluded map[cashKey]bool) map[cashKey]cashSeries {
	names := map[cashKey]string{}
	hasFunding := map[cashKey]bool{}
	daily := map[cashKey]map[time.Time]int64{}
	for _, tx := range txs {
		if activeTypes[tx.accountID] != "BROKERAGE" {
			continue
		}
		key := cashKey{tx.accountID, tx.currency}
		if excluded[key] {
			continue
		}
		names[key] = tx.accountName
		if cashFundingTxTypes[tx.txType] {
			hasFunding[key] = true
		}
		delta := transactionCashDeltaMinor(tx.txType, minorOf(tx.grossAmount), minorOf(tx.fee), minorOf(tx.tax), minorOf(tx.netAmount))
		if delta != 0 {
			byDate, ok := daily[key]
			if !ok {
				byDate = map[time.Time]int64{}
				daily[key] = byDate
			}
			byDate[dateOnly(tx.tradeDate)] += delta
		}
	}
	out := make(map[cashKey]cashSeries, len(daily))
	for key, byDate := range daily {
		if len(byDate) == 0 {
			continue
		}
		dates := make([]time.Time, 0, len(byDate))
		for d := range byDate {
			dates = append(dates, d)
		}
		sort.Slice(dates, func(i, j int) bool { return dates[i].Before(dates[j]) })
		running := int64(0)
		balances := make([]decimal.Decimal, 0, len(dates))
		allNonNegative := true
		for _, d := range dates {
			running += byDate[d]
			if running < 0 {
				allNonNegative = false
			}
			balances = append(balances, money.MinorToDecimal(running))
		}
		if !hasFunding[key] && !allNonNegative {
			continue
		}
		out[key] = cashSeries{accountName: names[key], dates: dates, balances: balances}
	}
	return out
}

func loadNetWorthDataShared(ctx context.Context, q *sqlcdb.Queries, asOf time.Time, currency ReportingCurrency, shared *reportData) (*netWorthData, error) {
	var fx *fxConverter
	var allAccounts []sqlcdb.Account
	if shared != nil {
		fx = shared.fx
		allAccounts = shared.allAccounts
	} else {
		var err error
		fx, err = loadFXConverter(ctx, q, asOf)
		if err != nil {
			return nil, err
		}
		allAccounts, err = q.ListAccounts(ctx)
		if err != nil {
			return nil, fmt.Errorf("list accounts: %w", err)
		}
	}
	archived := map[int64]bool{}
	activeTypes := map[int64]string{}
	for _, a := range allAccounts {
		if a.IsArchived != 0 {
			archived[a.ID] = true
		} else {
			activeTypes[a.ID] = a.AccountType
		}
	}

	cashRows, err := q.ListCashBalances(ctx)
	if err != nil {
		return nil, fmt.Errorf("list cash balances: %w", err)
	}
	type manualRow struct {
		name    string
		date    time.Time
		balance decimal.Decimal
		id      int64
	}
	manual := map[cashKey][]manualRow{}
	manualNames := map[cashKey]string{}
	for _, r := range cashRows {
		if archived[r.AccountID] {
			continue
		}
		d, err := parseDate(r.AsOfDate)
		if err != nil {
			return nil, err
		}
		if d.After(asOf) {
			continue
		}
		key := cashKey{r.AccountID, r.Currency}
		manual[key] = append(manual[key], manualRow{name: r.AccountName, date: d, balance: money.MinorToDecimal(r.BalanceMinor), id: r.ID})
		manualNames[key] = r.AccountName
	}
	cashHistory := make(map[cashKey]cashSeries, len(manual))
	for key, rows := range manual {
		sort.SliceStable(rows, func(i, j int) bool {
			if !rows[i].date.Equal(rows[j].date) {
				return rows[i].date.Before(rows[j].date)
			}
			return rows[i].id < rows[j].id
		})
		s := cashSeries{accountName: manualNames[key]}
		for _, row := range rows {
			if len(s.dates) > 0 && s.dates[len(s.dates)-1].Equal(row.date) {
				s.balances[len(s.balances)-1] = row.balance
			} else {
				s.dates = append(s.dates, row.date)
				s.balances = append(s.balances, row.balance)
			}
		}
		cashHistory[key] = s
	}

	var txs []txRow
	if shared != nil {
		txs = shared.txs
	} else {
		var err error
		txs, err = loadTransactions(ctx, q, asOf, nil, "ALL", nil)
		if err != nil {
			return nil, err
		}
	}
	excluded := make(map[cashKey]bool, len(cashHistory))
	for k := range cashHistory {
		excluded[k] = true
	}
	for k, s := range derivedBrokerageCashSeries(txs, activeTypes, excluded) {
		cashHistory[k] = s
	}

	lots, err := bonds.ListBondLots(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list bond lots: %w", err)
	}
	filtered := make([]bonds.BondLot, 0, len(lots))
	for _, lot := range lots {
		if lot.AccountID != nil && archived[*lot.AccountID] {
			continue
		}
		filtered = append(filtered, lot)
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		if !filtered[i].PurchaseDate.Equal(filtered[j].PurchaseDate) {
			return filtered[i].PurchaseDate.Before(filtered[j].PurchaseDate)
		}
		return filtered[i].ID < filtered[j].ID
	})

	bondCPIMap, err := bonds.GetCPIMap(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list cpi monthly: %w", err)
	}

	overrides, err := bonds.ListBondPeriodRates(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list bond period rates: %w", err)
	}

	evaluators := make([]*bonds.BondLotEvaluator, len(filtered))
	for i, lot := range filtered {
		evaluators[i] = bonds.NewBondLotEvaluator(lot, bonds.ValuateOptions{
			CPIMonthly: bondCPIMap, PeriodRateOverrides: overrides[lot.ID],
			IncludeMaturityProjection: false,
		})
	}

	manualKeys := make(map[cashKey]bool, len(manual))
	for k := range manual {
		manualKeys[k] = true
	}
	return &netWorthData{
		fx:             fx,
		asOf:           asOf,
		currency:       currency,
		cashHistory:    cashHistory,
		manualCashKeys: manualKeys,
		flowTxs:        txs,
		bondLots:       filtered,
		bondEvaluators: evaluators,
		bondCPIMap:     bondCPIMap,
		bondOverrides:  overrides,
	}, nil
}

func (d *netWorthData) latestCashBuckets() []cashBucket {
	buckets := make([]cashBucket, 0, len(d.cashHistory))
	for key, s := range d.cashHistory {
		if len(s.dates) == 0 {
			continue
		}
		i := len(s.dates) - 1
		buckets = append(buckets, cashBucket{accountID: key.accountID, accountName: s.accountName, currency: key.currency, asOfDate: s.dates[i], balance: s.balances[i]})
	}
	sort.Slice(buckets, func(i, j int) bool {
		if li, lj := strings.ToLower(buckets[i].accountName), strings.ToLower(buckets[j].accountName); li != lj {
			return li < lj
		}
		return buckets[i].currency < buckets[j].currency
	})
	return buckets
}
