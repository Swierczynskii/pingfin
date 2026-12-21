package bonds

import (
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
	"pingfin/internal/timeutil"
)

func ValuateBondLot(lot BondLot, valuationDate time.Time, cpiMonthly map[string]int64, periodRateOverrides map[int64]int64) BondValuation {
	return valuateBondLot(lot, valuationDate, ValuateOptions{
		CPIMonthly: cpiMonthly, PeriodRateOverrides: periodRateOverrides,
		IncludeMaturityProjection: true,
	})
}

func ValuateBondLotWithOptions(lot BondLot, valuationDate time.Time, opts ValuateOptions) BondValuation {
	return valuateBondLot(lot, valuationDate, opts)
}

func valuateBondLot(lot BondLot, valuationDate time.Time, opts ValuateOptions) BondValuation {
	cpiMap := opts.CPIMonthly
	if cpiMap == nil {
		cpiMap = map[string]int64{}
	}
	overrides := opts.PeriodRateOverrides
	if overrides == nil {
		overrides = map[int64]int64{}
	}
	purchase := timeutil.DateOnly(lot.PurchaseDate)
	valuationDate = timeutil.DateOnly(valuationDate)
	matDate := MaturityDateFor(lot.SeriesType, purchase)
	redeemedQty, remainingQty := remainingQuantityOn(lot, valuationDate, opts.QuantityOverride)
	cappedDate := timeutil.MinTime(timeutil.MaxTime(valuationDate, purchase), matDate)

	periodsOut := []PeriodBreakdown{}
	addPeriod := func(p PeriodBreakdown) {
		if !opts.OmitPeriodBreakdown {
			periodsOut = append(periodsOut, p)
		}
	}
	missingCPI := []MissingCPIPeriod{}
	var currentPeriodAccrued int64
	var unpaidPerBond int64
	effectiveValDate := cappedDate
	frozen := false

	if lot.SeriesType == SeriesOTS {
		periodDays := int64(timeutil.DaysBetween(purchase, matDate))
		rateBps, rateSource, reqYM, cpiYoy := resolvePeriodRate(lot, 1, purchase, cpiMap, overrides)
		rate := derefOr(rateBps, 0)
		elapsed := int64(timeutil.DaysBetween(purchase, cappedDate))
		yearFrac := otsYearFraction(purchase, cappedDate)
		accrued := RoundHalfUpMinor(decimal.NewFromInt(NominalMinor).Mul(bpsDecimal(rate)).Mul(yearFrac))
		currentPeriodAccrued = accrued
		unpaidPerBond = accrued
		status := StatusInProgress
		if valuationDate.Before(purchase) {
			status = StatusFuture
		} else if !cappedDate.Before(matDate) {
			status = StatusCompleted
		}
		addPeriod(PeriodBreakdown{
			PeriodNo: 1, StartDate: purchase, EndDate: matDate,
			PeriodDays: periodDays, ElapsedDays: elapsed,
			RateBps: rateBps, RateSource: rateSource, RequiredCPIYearMonth: reqYM, CPIYoyBps: cpiYoy,
			StartingBaseMinor: NominalMinor, AccruedInterestMinor: accrued,
			EndingBaseMinor: NominalMinor + accrued, Status: status,
		})
	} else {
		numPeriods := int64(10)
		if lot.SeriesType == SeriesTOS {
			numPeriods = 3
		}
		baseExact := decimal.NewFromInt(NominalMinor)
		var inProgressEndExact *decimal.Decimal

		for periodNo := int64(1); periodNo <= numPeriods; periodNo++ {
			pStart := AddYears(purchase, int(periodNo-1))
			pEnd := AddYears(purchase, int(periodNo))
			pDays := int64(timeutil.DaysBetween(pStart, pEnd))
			rateBps, rateSource, reqYM, cpiYoy := resolvePeriodRate(lot, periodNo, pStart, cpiMap, overrides)
			startBaseRounded := RoundHalfUpMinor(baseExact)

			if frozen {
				status := StatusFuture
				if rateBps == nil {
					status = StatusMissingCPI
				}
				addPeriod(PeriodBreakdown{
					PeriodNo: periodNo, StartDate: pStart, EndDate: pEnd,
					PeriodDays: pDays, ElapsedDays: 0,
					RateBps: rateBps, RateSource: rateSource, RequiredCPIYearMonth: reqYM, CPIYoyBps: cpiYoy,
					StartingBaseMinor: startBaseRounded, AccruedInterestMinor: 0,
					EndingBaseMinor: startBaseRounded, Status: status,
				})
				if cappedDate.After(pStart) && rateBps == nil && reqYM != nil {
					missingCPI = append(missingCPI, MissingCPIPeriod{PeriodNo: periodNo, PeriodStart: pStart, RequiredYearMonth: *reqYM})
				}
				continue
			}

			if !cappedDate.After(pStart) {
				addPeriod(PeriodBreakdown{
					PeriodNo: periodNo, StartDate: pStart, EndDate: pEnd,
					PeriodDays: pDays, ElapsedDays: 0,
					RateBps: rateBps, RateSource: rateSource, RequiredCPIYearMonth: reqYM, CPIYoyBps: cpiYoy,
					StartingBaseMinor: startBaseRounded, AccruedInterestMinor: 0,
					EndingBaseMinor: startBaseRounded, Status: StatusFuture,
				})
				continue
			}

			if rateBps == nil {
				frozen = true
				effectiveValDate = pStart
				if reqYM != nil {
					missingCPI = append(missingCPI, MissingCPIPeriod{PeriodNo: periodNo, PeriodStart: pStart, RequiredYearMonth: *reqYM})
				}
				addPeriod(PeriodBreakdown{
					PeriodNo: periodNo, StartDate: pStart, EndDate: pEnd,
					PeriodDays: pDays, ElapsedDays: 0,
					RateBps: nil, RateSource: RateMissing, RequiredCPIYearMonth: reqYM, CPIYoyBps: nil,
					StartingBaseMinor: startBaseRounded, AccruedInterestMinor: 0,
					EndingBaseMinor: startBaseRounded, Status: StatusMissingCPI,
				})
				continue
			}

			rateDec := bpsDecimal(*rateBps)
			if !cappedDate.Before(pEnd) {
				endBaseExact := baseExact.Mul(money.One.Add(rateDec))
				endBaseRounded := RoundHalfUpMinor(endBaseExact)
				interest := endBaseRounded - startBaseRounded
				addPeriod(PeriodBreakdown{
					PeriodNo: periodNo, StartDate: pStart, EndDate: pEnd,
					PeriodDays: pDays, ElapsedDays: pDays,
					RateBps: rateBps, RateSource: rateSource, RequiredCPIYearMonth: reqYM, CPIYoyBps: cpiYoy,
					StartingBaseMinor: startBaseRounded, AccruedInterestMinor: interest,
					EndingBaseMinor: endBaseRounded, Status: StatusCompleted,
				})
				baseExact = endBaseExact
				currentPeriodAccrued = interest
			} else {
				elapsed := int64(timeutil.DaysBetween(pStart, cappedDate))
				accruedExact := baseExact.Mul(rateDec).Mul(decimal.NewFromInt(elapsed)).Div(decimal.NewFromInt(pDays))
				endBaseExact := baseExact.Add(accruedExact)
				endBaseRounded := RoundHalfUpMinor(endBaseExact)
				interest := endBaseRounded - startBaseRounded
				addPeriod(PeriodBreakdown{
					PeriodNo: periodNo, StartDate: pStart, EndDate: pEnd,
					PeriodDays: pDays, ElapsedDays: elapsed,
					RateBps: rateBps, RateSource: rateSource, RequiredCPIYearMonth: reqYM, CPIYoyBps: cpiYoy,
					StartingBaseMinor: startBaseRounded, AccruedInterestMinor: interest,
					EndingBaseMinor: endBaseRounded, Status: StatusInProgress,
				})
				e := endBaseExact
				inProgressEndExact = &e
				currentPeriodAccrued = interest
			}
		}

		finalPerBond := baseExact
		if inProgressEndExact != nil {
			finalPerBond = *inProgressEndExact
		}
		unpaidPerBond = RoundHalfUpMinor(finalPerBond) - NominalMinor
	}

	isMatured := !frozen && !valuationDate.Before(matDate)
	figures := computeNetForQuantity(lot, remainingQty, unpaidPerBond, isMatured)
	belka, earlyNet := computeBelkaAndEarlyNet(lot.SeriesType, taxWrapper(lot), figures, isMatured)

	var projected *int64
	if opts.IncludeMaturityProjection {
		if remainingQty == 0 {
			z := int64(0)
			projected = &z
		} else if isMatured {
			v := earlyNet
			projected = &v
		} else {
			matVal := valuateBondLot(lot, matDate, ValuateOptions{
				CPIMonthly: cpiMap, PeriodRateOverrides: overrides,
				QuantityOverride: &remainingQty, IncludeMaturityProjection: false,
			})
			if !matVal.HasMissingCPI {
				v := matVal.EarlyRedemptionNetValueMinor
				projected = &v
			}
		}
	}

	return BondValuation{
		ValuationDate: valuationDate, EffectiveValuationDate: effectiveValDate,
		MaturityDate: matDate, IsMatured: isMatured,
		InitialQuantity: lot.Quantity, RedeemedQuantity: redeemedQty, RemainingQuantity: remainingQty,
		CostBasisMinor: figures.costBasis, NominalValueMinor: figures.nominal,
		CurrentPeriodAccruedPerBondMinor: currentPeriodAccrued,
		UnpaidInterestPerBondMinor:       unpaidPerBond,
		GrossAccruedInterestMinor:        figures.grossAccrued,
		GrossValueMinor:                  figures.grossValue,
		EffectiveFeePerBondMinor:         figures.feePerBond,
		EffectiveFeeMinor:                figures.effectiveFee,
		ForfeitedInterestMinor:           figures.forfeited,
		RolloverDiscountMinor:            figures.rollover,
		TaxBaseMinor:                     figures.taxBase,
		BelkaTaxMinor:                    belka,
		EarlyRedemptionNetValueMinor:     earlyNet,
		NetProfitMinor:                   earlyNet - figures.costBasis,
		GrossProfitMinor:                 figures.grossValue - figures.costBasis,
		ProjectedMaturityNetValueMinor:   projected,
		HasMissingCPI:                    len(missingCPI) > 0,
		MissingCPIPeriods:                missingCPI,
		Periods:                          periodsOut,
	}
}
