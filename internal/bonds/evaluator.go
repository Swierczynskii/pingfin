package bonds

import (
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
	"pingfin/internal/timeutil"
)

type lightPeriod struct {
	start     time.Time
	end       time.Time
	rateDec   decimal.Decimal
	startBase decimal.Decimal
	dailyRate decimal.Decimal
	daysDec   decimal.Decimal
}

type BondLotEvaluator struct {
	lot             BondLot
	purchase        time.Time
	matDate         time.Time
	quantityOver    *int64
	redemptionDates []time.Time
	redemptionQtys  []int64
	wrapper         TaxWrapper

	periods         []lightPeriod
	hasMissingFrom  bool
	frozenStart     time.Time
	frozenBase      decimal.Decimal
	finalBase       decimal.Decimal
	otsNominalTimes decimal.Decimal
}

func NewBondLotEvaluator(lot BondLot, opts ValuateOptions) *BondLotEvaluator {
	cpiMap := opts.CPIMonthly
	if cpiMap == nil {
		cpiMap = map[string]int64{}
	}
	overrides := opts.PeriodRateOverrides
	if overrides == nil {
		overrides = map[int64]int64{}
	}
	e := &BondLotEvaluator{
		lot:      lot,
		purchase: timeutil.DateOnly(lot.PurchaseDate),
		wrapper:  taxWrapper(lot),
	}
	e.matDate = MaturityDateFor(lot.SeriesType, e.purchase)
	if opts.QuantityOverride != nil {
		v := *opts.QuantityOverride
		e.quantityOver = &v
	}
	if len(lot.Redemptions) > 0 {
		e.redemptionDates = make([]time.Time, 0, len(lot.Redemptions))
		e.redemptionQtys = make([]int64, 0, len(lot.Redemptions))
	}
	for _, r := range lot.Redemptions {
		e.redemptionDates = append(e.redemptionDates, timeutil.DateOnly(r.RedemptionDate))
		e.redemptionQtys = append(e.redemptionQtys, r.Quantity)
	}
	if lot.SeriesType == SeriesOTS {
		rateBps, _, _, _ := resolvePeriodRate(lot, 1, e.purchase, cpiMap, overrides)
		e.otsNominalTimes = decimal.NewFromInt(NominalMinor).Mul(bpsDecimal(derefOr(rateBps, 0)))
		return e
	}
	numPeriods := int64(10)
	if lot.SeriesType == SeriesTOS {
		numPeriods = 3
	}
	e.periods = make([]lightPeriod, 0, numPeriods)
	baseExact := decimal.NewFromInt(NominalMinor)
	for periodNo := int64(1); periodNo <= numPeriods; periodNo++ {
		pStart := AddYears(e.purchase, int(periodNo-1))
		pEnd := AddYears(e.purchase, int(periodNo))
		rateBps, _, _, _ := resolvePeriodRate(lot, periodNo, pStart, cpiMap, overrides)
		if rateBps == nil {
			e.hasMissingFrom = true
			e.frozenStart = pStart
			e.frozenBase = baseExact
			break
		}
		rateDec := bpsDecimal(*rateBps)
		pDays := int64(timeutil.DaysBetween(pStart, pEnd))
		e.periods = append(e.periods, lightPeriod{
			start: pStart, end: pEnd,
			rateDec: rateDec, startBase: baseExact,
			dailyRate: baseExact.Mul(rateDec),
			daysDec:   decimal.NewFromInt(pDays),
		})
		baseExact = baseExact.Mul(money.One.Add(rateDec))
	}
	if e.hasMissingFrom {
		e.finalBase = e.frozenBase
	} else {
		e.finalBase = baseExact
	}
	return e
}

func (e *BondLotEvaluator) remainingOn(asOf time.Time) int64 {
	if e.quantityOver != nil {
		if *e.quantityOver < 0 {
			return 0
		}
		return *e.quantityOver
	}
	if asOf.Before(e.purchase) {
		return 0
	}
	var redeemed int64
	for i, d := range e.redemptionDates {
		if !d.After(asOf) {
			redeemed += e.redemptionQtys[i]
		}
	}
	remaining := e.lot.Quantity - redeemed
	if remaining < 0 {
		return 0
	}
	return remaining
}

func (e *BondLotEvaluator) Valuate(valuationDate time.Time) BondLightValuation {
	valuationDate = timeutil.DateOnly(valuationDate)
	remaining := e.remainingOn(valuationDate)
	cappedDate := timeutil.MinTime(timeutil.MaxTime(valuationDate, e.purchase), e.matDate)

	var unpaidPerBond int64
	hasMissing := false
	frozen := false
	if e.lot.SeriesType == SeriesOTS {
		unpaidPerBond = RoundHalfUpMinor(e.otsNominalTimes.Mul(otsYearFraction(e.purchase, cappedDate)))
	} else if e.hasMissingFrom && cappedDate.After(e.frozenStart) {
		frozen = true
		hasMissing = true
		unpaidPerBond = RoundHalfUpMinor(e.frozenBase) - NominalMinor
	} else {
		finalPerBond := e.finalBase
		for _, p := range e.periods {
			if !cappedDate.Before(p.end) {
				continue
			}
			if !cappedDate.After(p.start) {
				finalPerBond = p.startBase
			} else {
				elapsed := int64(timeutil.DaysBetween(p.start, cappedDate))
				accruedExact := p.dailyRate.Mul(decimal.NewFromInt(elapsed)).Div(p.daysDec)
				finalPerBond = p.startBase.Add(accruedExact)
			}
			break
		}
		unpaidPerBond = RoundHalfUpMinor(finalPerBond) - NominalMinor
	}
	isMatured := !frozen && !valuationDate.Before(e.matDate)
	figures := computeNetForQuantity(e.lot, remaining, unpaidPerBond, isMatured)
	_, earlyNet := computeBelkaAndEarlyNet(e.lot.SeriesType, e.wrapper, figures, isMatured)
	return BondLightValuation{
		RemainingQuantity:            remaining,
		CostBasisMinor:               figures.costBasis,
		EarlyRedemptionNetValueMinor: earlyNet,
		HasMissingCPI:                hasMissing,
		IsMatured:                    isMatured,
	}
}
