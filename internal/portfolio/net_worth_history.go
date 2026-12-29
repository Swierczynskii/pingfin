package portfolio

import (
	"sort"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/bonds"
	"pingfin/internal/money"
	"pingfin/internal/timeutil"
)

func sampleDatesForHistory(earliest, asOf time.Time, anchors map[time.Time]bool) []time.Time {
	set := map[time.Time]bool{}
	for d := range anchors {
		if !d.Before(earliest) && !d.After(asOf) {
			set[d] = true
		}
	}
	set[earliest] = true
	set[asOf] = true
	deltaRef := asOf.AddDate(0, 0, -30)
	if !deltaRef.Before(earliest) && !deltaRef.After(asOf) {
		set[deltaRef] = true
	}
	totalDays := timeutil.DaysBetween(earliest, asOf)
	step := 1
	if totalDays > 180 && totalDays <= 730 {
		step = 7
	} else if totalDays > 730 {
		step = 14
	}
	for cursor := earliest; !cursor.After(asOf); cursor = cursor.AddDate(0, 0, step) {
		set[cursor] = true
	}
	startYM := timeutil.YearMonth{Year: earliest.Year(), Month: int(earliest.Month())}
	endYM := timeutil.YearMonth{Year: asOf.Year(), Month: int(asOf.Month())}
	for _, ym := range timeutil.IterYearMonths(startYM, endYM) {
		me := timeutil.Date(ym.Year, time.Month(ym.Month), timeutil.DaysInMonth(ym.Year, time.Month(ym.Month)))
		if !me.Before(earliest) && !me.After(asOf) {
			set[me] = true
		}
	}
	out := make([]time.Time, 0, len(set))
	for d := range set {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out
}

type bondSeriesData struct {
	lot      bonds.BondLot
	purchase time.Time
	eval     *bonds.BondLotEvaluator
}

func (d *netWorthData) buildHistoryWith(invPoints []PerformancePoint) []NetWorthHistoryPoint {
	anchors := map[time.Time]bool{}
	for _, s := range d.cashHistory {
		for _, dt := range s.dates {
			anchors[dt] = true
		}
	}
	for _, pt := range invPoints {
		anchors[dateOnly(pt.Date)] = true
	}
	active := make([]bondSeriesData, 0, len(d.bondLots))
	for i, lot := range d.bondLots {
		purchase := dateOnly(lot.PurchaseDate)
		if !purchase.After(d.asOf) {
			active = append(active, bondSeriesData{lot: lot, purchase: purchase, eval: d.bondEvaluators[i]})
			anchors[purchase] = true
			for _, red := range lot.Redemptions {
				if rd := dateOnly(red.RedemptionDate); !rd.After(d.asOf) {
					anchors[rd] = true
				}
			}
		}
	}
	if len(anchors) == 0 {
		return []NetWorthHistoryPoint{}
	}
	var earliest time.Time
	for dt := range anchors {
		if earliest.IsZero() || dt.Before(earliest) {
			earliest = dt
		}
	}
	timeline := sampleDatesForHistory(earliest, d.asOf, anchors)

	invDates := make([]time.Time, len(invPoints))
	invValues := make([]decimal.Decimal, len(invPoints))
	invCosts := make([]decimal.Decimal, len(invPoints))
	for i, pt := range invPoints {
		invDates[i] = dateOnly(pt.Date)
		invValues[i] = pt.Value
		invCosts[i] = pt.CostBasis
	}

	result := make([]NetWorthHistoryPoint, 0, len(timeline))
	for _, cur := range timeline {
		cashVal := decZero
		for key, s := range d.cashHistory {
			if idx := timeutil.BisectRight(s.dates, cur); idx >= 0 {
				if d.currency == CurrencyPLN && key.currency == "PLN" {
					cashVal = cashVal.Add(s.balances[idx])
				} else {
					cashVal = cashVal.Add(quantizeMoney(d.fx.convert(s.balances[idx], key.currency, string(d.currency), cur, nil)))
				}
			}
		}
		cashVal = quantizeMoney(cashVal)

		invVal, invCost := decZero, decZero
		if idx := timeutil.BisectRight(invDates, cur); idx >= 0 {
			invVal = quantizeMoney(invValues[idx])
			invCost = quantizeMoney(invCosts[idx])
		}

		bondsVal, bondsCost := decZero, decZero
		var netMinorSum, costMinorSum int64
		plnReporting := d.currency == CurrencyPLN
		for _, sd := range active {
			if cur.Before(sd.purchase) {
				continue
			}
			val := sd.eval.Valuate(cur)
			if plnReporting {
				netMinorSum += val.EarlyRedemptionNetValueMinor
				costMinorSum += val.CostBasisMinor
				continue
			}
			if val.EarlyRedemptionNetValueMinor != 0 {
				lotPln := money.MinorToDecimal(val.EarlyRedemptionNetValueMinor)
				bondsVal = bondsVal.Add(quantizeMoney(d.fx.convert(lotPln, "PLN", string(d.currency), cur, nil)))
			}
			if val.CostBasisMinor != 0 {
				costPln := money.MinorToDecimal(val.CostBasisMinor)
				bondsCost = bondsCost.Add(quantizeMoney(d.fx.convert(costPln, "PLN", string(d.currency), cur, nil)))
			}
		}
		if plnReporting {
			bondsVal = money.MinorToDecimal(netMinorSum)
			bondsCost = money.MinorToDecimal(costMinorSum)
		}
		bondsVal = quantizeMoney(bondsVal)
		bondsCost = quantizeMoney(bondsCost)

		result = append(result, NetWorthHistoryPoint{
			Date:        cur,
			Total:       quantizeMoney(cashVal.Add(invVal).Add(bondsVal)),
			Cash:        cashVal,
			Investments: invVal,
			Bonds:       bondsVal,
			CostBasis:   quantizeMoney(cashVal.Add(invCost).Add(bondsCost)),
		})
	}
	return result
}
