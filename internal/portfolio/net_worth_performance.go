package portfolio

import (
	"sort"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/bonds"
	"pingfin/internal/money"
)

func (d *netWorthData) convertFlowAt(amount decimal.Decimal, fromCurrency string, date time.Time) decimal.Decimal {
	if amount.IsZero() {
		return decZero
	}
	return quantizeMoney(d.fx.convert(amount, fromCurrency, string(d.currency), date, nil))
}

func (d *netWorthData) wholePortfolioExternalFlows() map[time.Time]decimal.Decimal {
	flows := map[time.Time]decimal.Decimal{}
	add := func(date time.Time, amount decimal.Decimal) {
		if amount.IsZero() {
			return
		}
		dt := dateOnly(date)
		flows[dt] = flows[dt].Add(amount)
	}

	for key, s := range d.cashHistory {
		if !d.manualCashKeys[key] {
			continue
		}
		prev := decZero
		for i, dt := range s.dates {
			delta := s.balances[i].Sub(prev)
			add(dt, d.convertFlowAt(delta, key.currency, dt))
			prev = s.balances[i]
		}
	}

	book := newLedgerBook(d.fx, d.currency, nil)
	for _, tx := range d.flowTxs {
		key := cashKey{tx.accountID, tx.currency}
		_, inHistory := d.cashHistory[key]
		if inHistory && !d.manualCashKeys[key] {
			if tx.txType != "DEPOSIT" && tx.txType != "WITHDRAWAL" {
				continue
			}
			deltaMinor := transactionCashDeltaMinor(tx.txType, minorOf(tx.grossAmount), minorOf(tx.fee), minorOf(tx.tax), minorOf(tx.netAmount))
			if deltaMinor == 0 {
				continue
			}
			add(tx.tradeDate, d.convertFlowAt(money.MinorToDecimal(deltaMinor), tx.currency, dateOnly(tx.tradeDate)))
			continue
		}
		extCF, _ := book.applyTransaction(tx)
		if !extCF.IsZero() {
			add(tx.tradeDate, quantizeMoney(extCF))
		}
	}

	for _, lot := range d.bondLots {
		purchase := dateOnly(lot.PurchaseDate)
		if purchase.After(d.asOf) {
			continue
		}
		costPln := money.MinorToDecimal(lot.Quantity * lot.PurchasePriceMinor)
		add(purchase, d.convertFlowAt(costPln, "PLN", purchase))
		for _, red := range lot.Redemptions {
			rd := dateOnly(red.RedemptionDate)
			if rd.After(d.asOf) {
				continue
			}
			var payoutPln decimal.Decimal
			if red.PayoutNetMinor != nil {
				payoutPln = money.MinorToDecimal(*red.PayoutNetMinor)
			} else {
				qty := red.Quantity
				v := bonds.ValuateBondLotWithOptions(lot, rd, bonds.ValuateOptions{
					CPIMonthly: d.bondCPIMap, PeriodRateOverrides: d.bondOverrides[lot.ID],
					QuantityOverride: &qty, IncludeMaturityProjection: false,
					OmitPeriodBreakdown: true,
				})
				if v.EarlyRedemptionNetValueMinor > 0 {
					payoutPln = money.MinorToDecimal(v.EarlyRedemptionNetValueMinor)
				}
			}
			add(rd, d.convertFlowAt(payoutPln.Neg(), "PLN", rd))
		}
	}
	return flows
}

func attachWholePortfolioTWRSeries(history []NetWorthHistoryPoint, periods []TwrPeriod) {
	cumulative := decOne
	priorValue := decZero
	hasActive := false
	for i, period := range periods {
		var stepped bool
		cumulative, stepped = chainTWRStep(cumulative, priorValue, period.EndingValue, period.NetCashFlow)
		if stepped {
			hasActive = true
		}
		priorValue = period.EndingValue
		if hasActive && i < len(history) {
			pct := quantizePct(cumulative.Sub(decOne).Mul(decHundred))
			history[i].TwrPct = &pct
		}
	}
}

func wholePortfolioPerformanceFromFlows(history []NetWorthHistoryPoint, flows map[time.Time]decimal.Decimal) (*decimal.Decimal, *decimal.Decimal) {
	if len(history) == 0 {
		return nil, nil
	}
	dates := make([]time.Time, 0, len(flows))
	for dt := range flows {
		dates = append(dates, dt)
	}
	sort.Slice(dates, func(i, j int) bool { return dates[i].Before(dates[j]) })

	periods := make([]TwrPeriod, 0, len(history))
	flowIdx := 0
	var prev time.Time
	for i, pt := range history {
		ptDate := dateOnly(pt.Date)
		cf := decZero
		for flowIdx < len(dates) && !dates[flowIdx].After(ptDate) {
			if i == 0 || dates[flowIdx].After(prev) {
				cf = cf.Add(flows[dates[flowIdx]])
			}
			flowIdx++
		}
		periods = append(periods, TwrPeriod{Date: ptDate, EndingValue: pt.Total, NetCashFlow: cf})
		prev = ptDate
	}
	attachWholePortfolioTWRSeries(history, periods)
	twr := CalculateTWR(periods)
	if twr == nil {
		return nil, nil
	}
	firstDate := dateOnly(history[0].Date)
	{
		priorValue := decZero
		var prevDate time.Time
		for _, p := range periods {
			activeFrom := time.Time{}
			if priorValue.GreaterThan(decZero) {
				if p.EndingValue.Sub(p.NetCashFlow).GreaterThanOrEqual(decZero) {
					activeFrom = prevDate
				}
			} else if p.NetCashFlow.GreaterThan(decZero) && p.EndingValue.GreaterThan(decZero) {
				activeFrom = p.Date
			}
			if !activeFrom.IsZero() {
				firstDate = activeFrom
				break
			}
			priorValue = p.EndingValue
			prevDate = p.Date
		}
	}
	cagr := cagrFromTWR(*twr, firstDate, dateOnly(history[len(history)-1].Date))
	return twr, cagr
}

func (d *netWorthData) wholePortfolioPerformance(history []NetWorthHistoryPoint) (*decimal.Decimal, *decimal.Decimal) {
	return wholePortfolioPerformanceFromFlows(history, d.wholePortfolioExternalFlows())
}
