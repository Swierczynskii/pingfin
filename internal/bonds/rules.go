package bonds

import (
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"pingfin/internal/money"
	"pingfin/internal/timeutil"
)

func Date(year int, month time.Month, day int) time.Time {
	return timeutil.Date(year, month, day)
}

func AddMonths(d time.Time, months int) time.Time {
	return timeutil.AddMonths(d, months)
}

func AddYears(d time.Time, years int) time.Time {
	return timeutil.AddYears(d, years)
}

func RoundHalfUpMinor(amountMinor decimal.Decimal) int64 {
	return money.RoundHalfUpMinor(amountMinor)
}

func MaturityDateFor(series SeriesType, purchaseDate time.Time) time.Time {
	switch series {
	case SeriesOTS:
		return AddMonths(purchaseDate, 3)
	case SeriesTOS:
		return AddYears(purchaseDate, 3)
	default:
		return AddYears(purchaseDate, 10)
	}
}

func DefaultEarlyRedemptionFeeMinor(series SeriesType, purchaseDate time.Time) int64 {
	if series == SeriesOTS {
		return 0
	}
	isNew := !timeutil.DateOnly(purchaseDate).Before(EarlyFeeCutoffDate)
	if series == SeriesTOS {
		if isNew {
			return 100
		}
		return 70
	}
	if isNew {
		return 300
	}
	return 200
}

func RequiredCPIYearMonth(periodStart time.Time) string {
	year := periodStart.Year()
	month := int(periodStart.Month()) - 2
	if month <= 0 {
		month += 12
		year--
	}
	if year < 0 || year > 9999 {
		return fmt.Sprintf("%04d-%02d", year, month)
	}
	var b [7]byte
	b[0] = byte('0' + (year/1000)%10)
	b[1] = byte('0' + (year/100)%10)
	b[2] = byte('0' + (year/10)%10)
	b[3] = byte('0' + year%10)
	b[4] = '-'
	b[5] = byte('0' + month/10)
	b[6] = byte('0' + month%10)
	return string(b[:])
}

func BuildBondCPIMap(rows []CPIMonthlyRow) map[string]int64 {
	result := make(map[string]int64, len(rows))
	for _, r := range rows {
		ym := strings.TrimSpace(r.YearMonth)
		isGUS := strings.HasPrefix(strings.ToUpper(strings.TrimSpace(r.Notes)), "GUS")
		if isGUS && strings.HasSuffix(ym, "-01") {
			if v, ok := MFPreliminaryJanCPIBps[ym]; ok {
				result[ym] = v
				continue
			}
		}
		result[ym] = r.YoyBps
	}
	return result
}

func ComputeBelkaTaxMinor(taxBaseMinor int64, wrapper TaxWrapper) int64 {
	if wrapper == TaxIKE || wrapper == TaxIKZE || taxBaseMinor <= 0 {
		return 0
	}
	return (taxBaseMinor*19 + 99) / 100
}

func purchasePriceMinor(lot BondLot) int64 {
	if lot.PurchasePriceMinor == 0 {
		return NominalMinor
	}
	return lot.PurchasePriceMinor
}

func taxWrapper(lot BondLot) TaxWrapper {
	if lot.TaxWrapper == "" {
		return TaxStandard
	}
	return lot.TaxWrapper
}

func bpsDecimal(bps int64) decimal.Decimal {
	return money.ScaledIntToDecimal(bps, money.ScaleBps)
}

func otsYearFraction(start, end time.Time) decimal.Decimal {
	if !end.After(start) {
		return money.Zero
	}
	var commonDays, leapDays int64
	for year := start.Year(); year <= end.Year(); year++ {
		segStart := timeutil.MaxTime(start, Date(year, 1, 1))
		segEnd := timeutil.MinTime(end, Date(year+1, 1, 1))
		days := int64(timeutil.DaysBetween(segStart, segEnd))
		if days < 0 {
			days = 0
		}
		if timeutil.IsLeapYear(year) {
			leapDays += days
		} else {
			commonDays += days
		}
	}
	return decimal.NewFromInt(commonDays).Div(decimal.NewFromInt(365)).
		Add(decimal.NewFromInt(leapDays).Div(decimal.NewFromInt(366)))
}

func resolvePeriodRate(lot BondLot, periodNo int64, periodStart time.Time, cpiMonthly map[string]int64, overrides map[int64]int64) (*int64, RateSource, *string, *int64) {
	if v, ok := overrides[periodNo]; ok {
		var reqYM *string
		var cpiYoy *int64
		if lot.SeriesType == SeriesEDO && periodNo >= 2 {
			s := RequiredCPIYearMonth(periodStart)
			reqYM = &s
			if c, ok := cpiMonthly[s]; ok {
				cc := c
				cpiYoy = &cc
			}
		}
		vv := v
		return &vv, RateOverride, reqYM, cpiYoy
	}
	if lot.SeriesType == SeriesOTS || lot.SeriesType == SeriesTOS || periodNo == 1 {
		v := lot.FirstPeriodRateBps
		return &v, RateFixed, nil, nil
	}
	reqYM := RequiredCPIYearMonth(periodStart)
	cpiYoy, ok := cpiMonthly[reqYM]
	if !ok {
		y := reqYM
		return nil, RateMissing, &y, nil
	}
	floored := cpiYoy
	if floored < 0 {
		floored = 0
	}
	r := floored + lot.MarginBps
	c := cpiYoy
	y := reqYM
	return &r, RateCPI, &y, &c
}

func remainingQuantityOn(lot BondLot, asOf time.Time, quantityOverride *int64) (redeemed, remaining int64) {
	if quantityOverride != nil {
		if *quantityOverride < 0 {
			return 0, 0
		}
		return 0, *quantityOverride
	}
	if asOf.Before(timeutil.DateOnly(lot.PurchaseDate)) {
		return 0, 0
	}
	for _, r := range lot.Redemptions {
		if !timeutil.DateOnly(r.RedemptionDate).After(asOf) {
			redeemed += r.Quantity
		}
	}
	remaining = lot.Quantity - redeemed
	if remaining < 0 {
		remaining = 0
	}
	return redeemed, remaining
}

type netFigures struct {
	costBasis    int64
	nominal      int64
	grossAccrued int64
	grossValue   int64
	feePerBond   int64
	effectiveFee int64
	forfeited    int64
	rollover     int64
	taxBase      int64
}

func computeNetForQuantity(lot BondLot, quantity, unpaidPerBond int64, isMatured bool) netFigures {
	price := purchasePriceMinor(lot)
	costBasis := quantity * price
	nominal := quantity * NominalMinor
	grossAccrued := quantity * unpaidPerBond
	grossValue := nominal + grossAccrued
	discountPerBond := NominalMinor - price
	rollover := quantity * discountPerBond

	if lot.SeriesType == SeriesOTS && !isMatured {
		return netFigures{
			costBasis: costBasis, nominal: nominal, grossAccrued: grossAccrued,
			grossValue: grossValue, forfeited: grossAccrued,
		}
	}
	var feePerBond int64
	if !isMatured {
		feePerBond = min(lot.EarlyRedemptionFeeMinor, unpaidPerBond)
	}
	effFee := quantity * feePerBond
	taxBase := quantity * (unpaidPerBond - feePerBond + discountPerBond)
	return netFigures{
		costBasis: costBasis, nominal: nominal, grossAccrued: grossAccrued,
		grossValue: grossValue, feePerBond: feePerBond, effectiveFee: effFee,
		rollover: rollover, taxBase: taxBase,
	}
}

func computeBelkaAndEarlyNet(series SeriesType, wrapper TaxWrapper, figures netFigures, isMatured bool) (int64, int64) {
	if series == SeriesOTS && !isMatured {
		return 0, figures.nominal
	}
	belka := ComputeBelkaTaxMinor(figures.taxBase, wrapper)
	earlyNet := figures.nominal + (figures.grossAccrued - figures.effectiveFee) - belka
	return belka, earlyNet
}

func derefOr(p *int64, def int64) int64 {
	if p == nil {
		return def
	}
	return *p
}
