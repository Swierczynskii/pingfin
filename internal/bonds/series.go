package bonds

import (
	"sort"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
	"pingfin/internal/timeutil"
)

func bondSeriesRange(lot BondLot, startDate, endDate time.Time) (purchase, matDate, seriesStart, seriesEnd time.Time, ok bool) {
	purchase = timeutil.DateOnly(lot.PurchaseDate)
	matDate = MaturityDateFor(lot.SeriesType, purchase)
	seriesStart = purchase
	if !startDate.IsZero() {
		seriesStart = timeutil.MaxTime(timeutil.DateOnly(startDate), purchase)
	}
	seriesEnd = matDate
	if !endDate.IsZero() {
		seriesEnd = timeutil.MinTime(timeutil.DateOnly(endDate), matDate)
	}
	return purchase, matDate, seriesStart, seriesEnd, !seriesEnd.Before(seriesStart)
}

type redemptionWalker struct {
	events   []redemptionEvent
	idx      int
	redeemed int64
}

type redemptionEvent struct {
	date time.Time
	cum  int64
}

func newRedemptionWalker(lot BondLot) redemptionWalker {
	if len(lot.Redemptions) == 0 {
		return redemptionWalker{}
	}
	events := make([]redemptionEvent, len(lot.Redemptions))
	for i, r := range lot.Redemptions {
		events[i] = redemptionEvent{date: timeutil.DateOnly(r.RedemptionDate), cum: r.Quantity}
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].date.Before(events[j].date) })
	var cum int64
	for i := range events {
		cum += events[i].cum
		events[i].cum = cum
	}
	return redemptionWalker{events: events}
}

func (w *redemptionWalker) remainingAt(lot BondLot, asOf time.Time) int64 {
	for w.idx < len(w.events) && !w.events[w.idx].date.After(asOf) {
		w.redeemed = w.events[w.idx].cum
		w.idx++
	}
	remaining := lot.Quantity - w.redeemed
	if remaining < 0 {
		return 0
	}
	return remaining
}

func GenerateBondSeries(lot BondLot, startDate, endDate time.Time, cpiMonthly map[string]int64, periodRateOverrides map[int64]int64) []BondSeriesPoint {
	_, _, seriesStart, seriesEnd, ok := bondSeriesRange(lot, startDate, endDate)
	if !ok {
		return []BondSeriesPoint{}
	}
	points := make([]BondSeriesPoint, 0, timeutil.DaysBetween(seriesStart, seriesEnd)+1)
	forEachBondSeriesPoint(lot, startDate, endDate, cpiMonthly, periodRateOverrides, func(pt BondSeriesPoint) {
		points = append(points, pt)
	})
	return points
}

func forEachBondSeriesPoint(lot BondLot, startDate, endDate time.Time, cpiMonthly map[string]int64, periodRateOverrides map[int64]int64, emit func(BondSeriesPoint)) {
	if cpiMonthly == nil {
		cpiMonthly = map[string]int64{}
	}
	if periodRateOverrides == nil {
		periodRateOverrides = map[int64]int64{}
	}
	purchase, matDate, seriesStart, seriesEnd, ok := bondSeriesRange(lot, startDate, endDate)
	if !ok {
		return
	}
	walker := newRedemptionWalker(lot)
	wrapper := taxWrapper(lot)

	if lot.SeriesType == SeriesOTS {
		rateBps, _, _, _ := resolvePeriodRate(lot, 1, purchase, cpiMonthly, periodRateOverrides)
		nominalTimesRate := decimal.NewFromInt(NominalMinor).Mul(bpsDecimal(derefOr(rateBps, 0)))
		for current := seriesStart; !current.After(seriesEnd); current = current.AddDate(0, 0, 1) {
			remQty := walker.remainingAt(lot, current)
			unpaid := RoundHalfUpMinor(nominalTimesRate.Mul(otsYearFraction(purchase, current)))
			isMat := !current.Before(matDate)
			f := computeNetForQuantity(lot, remQty, unpaid, isMat)
			_, netVal := computeBelkaAndEarlyNet(SeriesOTS, wrapper, f, isMat)
			emit(BondSeriesPoint{
				Date: current, RemainingQuantity: remQty, CostBasisMinor: f.costBasis,
				GrossValueMinor: f.grossValue, EarlyRedemptionNetValueMinor: netVal,
				NetProfitMinor: netVal - f.costBasis, GrossProfitMinor: f.grossValue - f.costBasis,
			})
		}
		return
	}

	numPeriods := 10
	if lot.SeriesType == SeriesTOS {
		numPeriods = 3
	}
	type sched struct {
		start, end       time.Time
		baseExact        decimal.Decimal
		baseRoundedMinor int64
		dailyRate        decimal.Decimal
		daysDec          decimal.Decimal
		nextRoundedMinor int64
		hasRate          bool
	}
	schedule := make([]sched, 0, numPeriods)
	baseExact := decimal.NewFromInt(NominalMinor)
	for periodNo := 1; periodNo <= numPeriods; periodNo++ {
		pStart := AddYears(purchase, periodNo-1)
		pEnd := AddYears(purchase, periodNo)
		pDays := int64(timeutil.DaysBetween(pStart, pEnd))
		rateBps, _, _, _ := resolvePeriodRate(lot, int64(periodNo), pStart, cpiMonthly, periodRateOverrides)
		if rateBps == nil {
			schedule = append(schedule, sched{
				start: pStart, end: pEnd, baseExact: baseExact,
				baseRoundedMinor: RoundHalfUpMinor(baseExact),
				daysDec:          decimal.NewFromInt(pDays),
			})
			break
		}
		rd := bpsDecimal(*rateBps)
		nextBase := baseExact.Mul(money.One.Add(rd))
		schedule = append(schedule, sched{
			start: pStart, end: pEnd, baseExact: baseExact,
			baseRoundedMinor: RoundHalfUpMinor(baseExact),
			dailyRate:        baseExact.Mul(rd),
			daysDec:          decimal.NewFromInt(pDays),
			nextRoundedMinor: RoundHalfUpMinor(nextBase),
			hasRate:          true,
		})
		baseExact = nextBase
	}
	allKnown := len(schedule) == numPeriods && schedule[len(schedule)-1].hasRate
	finalRoundedMinor := RoundHalfUpMinor(baseExact)

	periodIdx := 0
	for current := seriesStart; !current.After(seriesEnd); current = current.AddDate(0, 0, 1) {
		remQty := walker.remainingAt(lot, current)
		for periodIdx+1 < len(schedule) && !current.Before(schedule[periodIdx].end) {
			periodIdx++
		}
		p := schedule[periodIdx]
		var unpaid int64
		isMat := false
		if !p.hasRate {
			unpaid = p.baseRoundedMinor - NominalMinor
		} else if !current.Before(p.end) && allKnown && periodIdx == numPeriods-1 {
			unpaid = finalRoundedMinor - NominalMinor
			isMat = true
		} else if !current.Before(p.end) {
			unpaid = p.nextRoundedMinor - NominalMinor
		} else if elapsed := int64(timeutil.DaysBetween(p.start, current)); elapsed <= 0 {
			unpaid = p.baseRoundedMinor - NominalMinor
		} else {
			accruedExact := p.dailyRate.Mul(decimal.NewFromInt(elapsed)).Div(p.daysDec)
			unpaid = RoundHalfUpMinor(p.baseExact.Add(accruedExact)) - NominalMinor
		}
		f := computeNetForQuantity(lot, remQty, unpaid, isMat)
		netVal := f.nominal + (f.grossAccrued - f.effectiveFee) - ComputeBelkaTaxMinor(f.taxBase, wrapper)
		emit(BondSeriesPoint{
			Date: current, RemainingQuantity: remQty, CostBasisMinor: f.costBasis,
			GrossValueMinor: f.grossValue, EarlyRedemptionNetValueMinor: netVal,
			NetProfitMinor: netVal - f.costBasis, GrossProfitMinor: f.grossValue - f.costBasis,
		})
	}
}

func GeneratePortfolioBondSeries(lots []BondLot, endDate time.Time, cpiMonthly map[string]int64, periodRateOverridesByLot map[int64]map[int64]int64) []BondSeriesPoint {
	endDate = timeutil.DateOnly(endDate)
	eligible := make([]BondLot, 0, len(lots))
	earliest := endDate
	for _, lot := range lots {
		purchase := timeutil.DateOnly(lot.PurchaseDate)
		if !purchase.After(endDate) {
			eligible = append(eligible, lot)
			if purchase.Before(earliest) {
				earliest = purchase
			}
		}
	}
	if len(eligible) == 0 {
		return []BondSeriesPoint{}
	}
	if cpiMonthly == nil {
		cpiMonthly = map[string]int64{}
	}
	if periodRateOverridesByLot == nil {
		periodRateOverridesByLot = map[int64]map[int64]int64{}
	}

	type acc struct{ qty, cost, gross, net int64 }
	nDays := timeutil.DaysBetween(earliest, endDate) + 1
	totals := make([]acc, nDays)
	present := make([]bool, nDays)
	add := func(d time.Time, qty, cost, gross, net int64) {
		off := timeutil.DaysBetween(earliest, d)
		if off < 0 || off >= nDays {
			return
		}
		if !present[off] {
			totals[off] = acc{qty, cost, gross, net}
			present[off] = true
			return
		}
		a := &totals[off]
		a.qty += qty
		a.cost += cost
		a.gross += gross
		a.net += net
	}

	for _, lot := range eligible {
		var lotOverrides map[int64]int64
		if lot.ID != 0 {
			lotOverrides = periodRateOverridesByLot[lot.ID]
		}
		var lastPt BondSeriesPoint
		hasLast := false
		forEachBondSeriesPoint(lot, lot.PurchaseDate, endDate, cpiMonthly, lotOverrides, func(pt BondSeriesPoint) {
			lastPt = pt
			hasLast = true
			add(pt.Date, pt.RemainingQuantity, pt.CostBasisMinor, pt.GrossValueMinor, pt.EarlyRedemptionNetValueMinor)
		})
		if hasLast && lastPt.Date.Before(endDate) {
			hasPost := false
			for _, r := range lot.Redemptions {
				if timeutil.DateOnly(r.RedemptionDate).After(lastPt.Date) {
					hasPost = true
					break
				}
			}
			cachedQty := lastPt.RemainingQuantity
			cached := acc{lastPt.RemainingQuantity, lastPt.CostBasisMinor, lastPt.GrossValueMinor, lastPt.EarlyRedemptionNetValueMinor}
			for current := lastPt.Date.AddDate(0, 0, 1); !current.After(endDate); current = current.AddDate(0, 0, 1) {
				if hasPost {
					_, curQty := remainingQuantityOn(lot, current, nil)
					if curQty != cachedQty {
						val := ValuateBondLotWithOptions(lot, current, ValuateOptions{
							CPIMonthly: cpiMonthly, PeriodRateOverrides: lotOverrides,
						})
						cachedQty = val.RemainingQuantity
						cached = acc{val.RemainingQuantity, val.CostBasisMinor, val.GrossValueMinor, val.EarlyRedemptionNetValueMinor}
					}
				}
				if cachedQty > 0 {
					add(current, cached.qty, cached.cost, cached.gross, cached.net)
				}
			}
		}
	}

	result := make([]BondSeriesPoint, 0, nDays)
	for off := 0; off < nDays; off++ {
		if !present[off] {
			continue
		}
		a := totals[off]
		result = append(result, BondSeriesPoint{
			Date: earliest.AddDate(0, 0, off), RemainingQuantity: a.qty, CostBasisMinor: a.cost,
			GrossValueMinor: a.gross, EarlyRedemptionNetValueMinor: a.net,
			NetProfitMinor: a.net - a.cost, GrossProfitMinor: a.gross - a.cost,
		})
	}
	return result
}
